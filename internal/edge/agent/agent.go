// Package edgeagent keeps a Cloudfield server's control connection to an edge:
// it enrolls with the host key, pins the edge's grant key, relays the SSH,
// claim and MCP connector connections the edge opens, pushes the server's
// directory and reports its owner. docs/edge.md describes the edge.
package edgeagent

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/version"
	"golang.org/x/crypto/ssh"
)

// DefaultURL is the edge the project runs, as new setups name it.
const DefaultURL = edgeclient.DefaultURL

// SSH is the part of the SSH server the agent hands relayed connections
// and the edge's notices to. *sshd.Server implements it.
type SSH interface {
	// ServeEdgeConn serves one relayed connection whose ssh grant the
	// agent verified, and returns when the connection ends.
	ServeEdgeConn(ctx context.Context, nc net.Conn, grant edgeproto.Grant)
	// ServeEdgeClaim serves one relayed connection whose claim grant the
	// agent verified. attempt checks the claim code the client presents
	// inside SSH and, when it matches, runs claim with the admin member
	// the code names, empty for none, and admit, which claim must call
	// and see succeed right before it binds or admits the account: admit
	// refuses without a live control connection, and destroys a code that
	// names an admin.
	ServeEdgeClaim(ctx context.Context, nc net.Conn, grant edgeproto.Grant, attempt func(code string, claim func(admin, device string, admit func() error) error) error)
	// EdgeConnOpening counts one relayed connection the agent agreed to
	// as open until done runs, so the server does not stop before the
	// connection reaches it. The connection handed to ServeEdgeConn or
	// ServeEdgeClaim has an EdgeConnCounted method that runs done: SSH
	// calls it as it starts to count the connection itself.
	EdgeConnOpening() (done func())
	// EdgeAccountDeleted removes the identity of an account the edge
	// deleted, and the devices registered through it.
	EdgeAccountDeleted(ctx context.Context, provider, subject string) error
	EdgeDirectory(ctx context.Context) ([]edgeproto.DirectoryEntry, error)
	EdgeDirectoryChanged() <-chan struct{}
}

// Config configures an Agent.
type Config struct {
	// EdgeURL is the edge to enroll with, https://host[:port].
	EdgeURL string
	// DataDir is the server data directory; the agent keeps its state in
	// OpenState(DataDir).
	DataDir string
	// HostKey is the server's SSH host key. It derives the server id,
	// signs enrollment, and signs the control messages to an edge that
	// asks, unless it is a DSA key.
	HostKey ssh.Signer
	// Committed reports whether this start is committed: an update's
	// trial start is not until it commits, and may still roll back. Once
	// it is, the agent sends Signing on every connection whose messages
	// it signs, and the edge refuses unsigned ones from then on. Nil is a
	// start that is not a trial.
	Committed func() bool
	// SSH receives relayed connections and the edge's notices. Leave
	// needs none.
	SSH SSH
	// HTTP serves the MCP connector requests the edge relays over
	// edgeproto.KindHTTP connections, with their path and query as the
	// client sent them. The edge authenticates none of them. A request's
	// RemoteAddr is not the client's: edgeproto.HeaderClientAddr carries
	// the address the edge saw. Nil refuses those connections.
	HTTP http.Handler
	// FirstOwner is set on a server a program made. It checks the server's
	// owner statement against edgeOwner, the account a signed order made
	// this server's owner at the edge, calls begin with the statement and
	// then makes that account the server's first super admin and returns
	// it. begun is the use an earlier call recorded with begin and the
	// agent did not finish: when that call made its member, FirstOwner
	// reads no statement and returns the account again only if it is
	// still edgeOwner. An error means this call made nobody a member.
	// With FirstOwner set the server takes its owner no other way: it
	// issues no claim code and refuses every claim.
	FirstOwner func(ctx context.Context, edgeOwner edgeproto.Account, begun *FirstOwnerUse, begin func(FirstOwnerUse) error) (edgeproto.Account, error)
}

const (
	handshakeTimeout = 10 * time.Second
	writeTimeout     = 10 * time.Second
	// maxSeenGrants bounds the replay cache: an edge cannot grow the
	// server's memory without limit by opening connections.
	maxSeenGrants = 4096
	// directoryRefresh is how often the agent re-reads the directory for
	// changes made on the machine by another process.
	directoryRefresh = time.Minute
)

// Agent keeps one server's control connection to an edge.
type Agent struct {
	cfg      Config
	name     string
	origin   string
	serverID string
	state    *State

	// Timings are fields so tests can shorten them.
	minBackoff, maxBackoff    time.Duration
	pingInterval, idleTimeout time.Duration
	attachDeadline            time.Duration
	directoryRefresh          time.Duration
	homeInterval              time.Duration
	carriedGrace              time.Duration

	// slots holds one entry per relayed SSH or claim connection, and
	// httpSlots one per http connection.
	slots     chan struct{}
	httpSlots chan struct{}

	mu     sync.Mutex
	runCtx context.Context
	conns  map[*relayConn]struct{}
	seen   map[string]time.Time
	// relayed holds, by connection id, what closes each connection an
	// open had the server attach at a regional relay, from that open
	// until the connection ended. grace, when set, closes them all.
	relayed map[string]context.CancelFunc
	grace   *time.Timer
	// live is the enrolled control connection, nil between connections.
	live *session
	// edgeState is the edge's last reported state for this server,
	// edgeproto.StateClaimed or StateUnclaimed, empty until it answers.
	// It is read from the state at New and recorded there on change.
	edgeState string
	// edgeReports counts the states recorded, so a claim records its own
	// only when none followed the session it reported on.
	edgeReports uint64
	// firstOwnerRefusal is why the last enrollment took no owner from
	// the owner statement, empty when it did or had none to take.
	firstOwnerRefusal string
	// edgeStateMu orders the records of edgeState in the state directory.
	// It is taken before mu and the state lock, never under either.
	edgeStateMu sync.Mutex
}

// New checks cfg and returns an agent that has not dialed yet.
func New(cfg Config) (*Agent, error) {
	origin, err := edgeproto.Origin(cfg.EdgeURL)
	if err != nil {
		return nil, fmt.Errorf("edgeagent: %w", err)
	}
	if cfg.HostKey == nil || cfg.DataDir == "" {
		return nil, errors.New("edgeagent: config requires HostKey and DataDir")
	}
	state := OpenState(cfg.DataDir)
	serverID := edgeproto.ServerID(cfg.HostKey.PublicKey())
	edgeState, err := state.EdgeState(serverID)
	if err != nil {
		return nil, err
	}
	// The hostname only labels the server for its owner at the edge.
	name, _ := os.Hostname()
	// Encoding a hello now turns a hostname the edge would refuse into a
	// startup error instead of a retry loop.
	probe := edgeproto.Hello{Version: edgeproto.Version, HostKey: cfg.HostKey.PublicKey().Marshal(),
		AgentVersion: version.Version, Name: name, AccessPolicy: edgeproto.PolicyAccount}
	if _, err := edgeproto.EncodeControl(probe); err != nil {
		return nil, fmt.Errorf("edgeagent: hostname %q or version %q: %w", name, version.Version, err)
	}
	return &Agent{
		cfg:              cfg,
		name:             name,
		origin:           origin,
		serverID:         serverID,
		state:            state,
		minBackoff:       edgeproto.ReconnectMinBackoff,
		maxBackoff:       edgeproto.ReconnectMaxBackoff,
		pingInterval:     edgeproto.PingInterval,
		idleTimeout:      edgeproto.ControlIdleTimeout,
		attachDeadline:   edgeproto.AttachDeadline,
		directoryRefresh: directoryRefresh,
		homeInterval:     edgeproto.RegionalMeasureInterval,
		carriedGrace:     edgeproto.CarriedGrace,
		slots:            make(chan struct{}, edgeproto.MaxSSHConnsPerServer),
		httpSlots:        make(chan struct{}, edgeproto.MaxHTTPConnsPerServer),
		conns:            make(map[*relayConn]struct{}),
		seen:             make(map[string]time.Time),
		relayed:          make(map[string]context.CancelFunc),
		edgeState:        edgeState,
	}, nil
}

func (a *Agent) committed() bool {
	return a.cfg.Committed == nil || a.cfg.Committed()
}

// Run keeps the control connection until ctx is done, reconnecting with
// jittered exponential backoff. It never gives up: an unreachable or
// misbehaving edge is logged and retried, and leaves the rest of the server
// untouched. Run closes the relayed connections when it returns.
func (a *Agent) Run(ctx context.Context) {
	a.mu.Lock()
	a.runCtx = ctx
	a.mu.Unlock()
	defer a.stop()

	backoff := a.minBackoff
	var down time.Time
	for {
		connected, err := a.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected >= a.maxBackoff {
			backoff = a.minBackoff
		}
		if connected > 0 || down.IsZero() {
			down = time.Now()
		}
		a.state.writeStatus(Status{Edge: a.origin, Error: err.Error(), Since: down, FirstOwnerRefusal: a.firstOwnerRefused()})
		window := backoff
		a.mu.Lock()
		if a.grace != nil {
			// Half the grace is left for the enrollment that brings the
			// Carried, so the backoff alone never closes the connections
			// at regional relays.
			window = min(window, a.carriedGrace/2-a.minBackoff)
		}
		a.mu.Unlock()
		// The window is never empty, so servers an edge restart dropped
		// together do not redial together.
		wait := a.minBackoff + rand.N(window)
		var drain drained
		if errors.As(err, &drain) {
			// The hint only lengthens the wait: an edge that drains on
			// every exit of a restart loop still meets a growing backoff.
			wait = max(wait, drain.wait(a.maxBackoff))
			slog.Warn("edge: edge is restarting (drain); reconnecting in "+wait.Round(time.Millisecond).String(), "edge", a.origin)
		} else {
			slog.Warn("edge: control connection ended; reconnecting", "edge", a.origin, "error", err, "retry_in", wait.Round(time.Millisecond))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(backoff*2, a.maxBackoff-a.minBackoff)
	}
}

func (a *Agent) stop() {
	a.mu.Lock()
	conns := make([]*relayConn, 0, len(a.conns))
	for rc := range a.conns {
		conns = append(conns, rc)
	}
	if a.grace != nil {
		a.grace.Stop()
	}
	a.mu.Unlock()
	for _, rc := range conns {
		_ = rc.Close()
	}
	a.state.writeStatus(Status{Edge: a.origin, Error: "server stopped", Since: time.Now(), FirstOwnerRefusal: a.firstOwnerRefused()})
}

// firstUse records a grant's connection id and refuses one already
// recorded. An id stays recorded for as long as any grant naming it could
// still verify, and for as long as its connection is in a.relayed.
func (a *Agent) firstUse(id string, now time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, until := range a.seen {
		if now.After(until) {
			delete(a.seen, k)
		}
	}
	if _, ok := a.seen[id]; ok || a.relayed[id] != nil {
		return fmt.Errorf("grant for %s was already used", id)
	}
	if len(a.seen) >= maxSeenGrants {
		return edgeproto.RefusalConnLimit
	}
	a.seen[id] = now.Add(edgeproto.GrantTTL + 2*edgeproto.ClockSkew)
	return nil
}

func pinMismatch(pinned, offered ed25519.PublicKey) error {
	return fmt.Errorf("edge key changed: pinned %s, edge presents %s; if the edge's operator rotated its key, or edge-url now names another edge, run `%s edge trust`",
		edgeproto.EdgeKeyFingerprint(pinned), edgeproto.EdgeKeyFingerprint(offered), selfupdate.ServerCommand())
}
