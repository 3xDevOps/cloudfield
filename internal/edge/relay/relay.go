// Package relay is the edge's relay. It enrolls servers over their control
// channel and splices client SSH connections to them without decrypting
// them, and forwards MCP connector requests to them over pooled http
// connections. docs/edge.md describes the edge; internal/edge/proto holds
// the wire contract.
package relay

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/edge/addrlimit"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// Directory is what the relay needs from the edge's account service.
// Every error it returns for a refusal is an edgeproto.Refusal; any other
// error is logged and answered as an internal error, except a claim or
// signing record that failed to write, which closes the server's control
// channel with its cause.
type Directory interface {
	// Authenticate returns the account and device a device token belongs
	// to, or edgeproto.RefusalTokenRevoked for a token it does not hold.
	Authenticate(ctx context.Context, token string) (edgeproto.Account, edgeproto.Device, error)
	// Admit returns nil when account may open an ssh connection to
	// serverID, edgeproto.RefusalUnknownServer when serverID is not
	// claimed, and edgeproto.RefusalNotMember otherwise.
	Admit(ctx context.Context, serverID string, account edgeproto.Account) error
	// Admitted answers as Admit does and records nothing: the relay asks
	// it about connections that are already open.
	Admitted(ctx context.Context, serverID string, account edgeproto.Account) error
	// Known returns nil when serverID is claimed at this edge, and
	// edgeproto.RefusalUnknownServer otherwise.
	Known(ctx context.Context, serverID string) error
	// AdmitClaim returns nil when account, connecting from addr, may open
	// a claim connection to serverID: edgeproto.RefusalTooMany past a
	// limit per account, per address or per server, and
	// edgeproto.RefusalClaimed when serverID has an owner or a record a
	// signed order made.
	AdmitClaim(ctx context.Context, serverID string, account edgeproto.Account, addr netip.Addr) error
	// Enroll reports whether serverID is claimed and, for a server that
	// is, since when it signs its control messages to this edge (zero
	// when not recorded), and records name, policy and agentVersion, from
	// its hello, and origin, the relay origin it enrolled at. It records
	// nothing for a server recorded as signing unless verified is set,
	// the connection's first message having verified. It returns
	// edgeproto.RefusalServerBlocked for a server id the operator
	// blocked.
	Enroll(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, origin, agentVersion string, verified bool) (claimed bool, signsSince time.Time, err error)
	// ProvisionedOwner returns the account a signed order made the owner
	// of serverID, nil when serverID has no record made from an order,
	// that record has no owner or the owner's account is blocked. A
	// claim's record never names one.
	ProvisionedOwner(ctx context.Context, serverID string) (*edgeproto.Account, error)
	// RecordSigning records that the claimed server serverID signs its
	// control messages to this edge, and reports whether serverID is
	// claimed and whether it wrote that: it writes nothing for a server
	// that is not claimed or is recorded already.
	RecordSigning(ctx context.Context, serverID string) (claimed, written bool, err error)
	// ReplaceDirectory stores the directory a claimed server pushed.
	ReplaceDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry) error
	// Unenroll forgets serverID after its operator ran
	// `aether-server edge leave`.
	Unenroll(ctx context.Context, serverID string) error
	// Remove forgets serverID, as owner asked. It forgets nothing, and
	// fails, when serverID is not claimed or owner does not own it.
	Remove(ctx context.Context, serverID string, owner edgeproto.Account) error
	// RecordClaim records owner as the owner of serverID, which has none,
	// after serverID reported that a claim connection the relay opened
	// for owner presented its claim code. name, policy and agentVersion
	// are from its hello, and origin the relay origin it enrolled at.
	// With signs set, it records in the same write that serverID signs
	// its control messages, as RecordSigning does.
	RecordClaim(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, owner edgeproto.Account, origin, agentVersion string, signs bool) error
	// ClaimedBy reports whether owner owns serverID.
	ClaimedBy(ctx context.Context, serverID string, owner edgeproto.Principal) (bool, error)
	// TransferOwner records owner as the owner of the claimed server
	// serverID, which reported the transfer.
	TransferOwner(ctx context.Context, serverID string, owner edgeproto.Principal) error
	// DropOwner records that the claimed server serverID reported it has
	// no owner.
	DropOwner(ctx context.Context, serverID string) error
	// PendingDeletions returns the account deletions owed to serverID,
	// and DeletionApplied forgets one once serverID applied it.
	PendingDeletions(ctx context.Context, serverID string) ([]edgeproto.AccountDeleted, error)
	DeletionApplied(ctx context.Context, serverID string, d edgeproto.AccountDeleted) error
	// ReplaceRetriedDirectory is ReplaceDirectory for a directory
	// serverID pushed at pushed whose store failed before. It stores
	// nothing and returns ErrDeletionOwed when an account deletion owed
	// to serverID was recorded at or after pushed; the check and the
	// store are one transaction.
	ReplaceRetriedDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry, pushed time.Time) error
}

// ErrDeletionOwed reports a retried directory that an account deletion
// owed to its server overtook: storing it would bring back the deleted
// account's memberships.
var ErrDeletionOwed = errors.New("relay: an account deletion owed to the server came after this push")

// ConnectorRecorder records that the claimed server serverID got a
// connector request through the relay origin origin.
type ConnectorRecorder interface {
	ConnectorUsed(ctx context.Context, serverID, origin string) error
}

// EgressStore persists the monthly egress counter so the budget survives
// a restart. A month is "2006-01" in UTC.
type EgressStore interface {
	Egress(ctx context.Context, month string) (int64, error)
	AddEgress(ctx context.Context, month string, n int64) error
}

// Config configures a Relay.
type Config struct {
	// Origin is the edge's relay origin. Servers sign it to enroll, and
	// grants name it as their issuer. MoreOrigins are further relay
	// origins of the same edge, each on its own host name: a server
	// enrolls at the origin whose host it dialed, and every grant for it
	// names that origin, whichever origin the client came in on.
	Origin      string
	MoreOrigins []string
	// Notices go into every Ready to a server that sent a notice nonce,
	// signed for it. Each names two of the relay origins.
	Notices []edgeproto.Notice
	// EdgeKey signs grants. Servers pin its public half.
	EdgeKey   ed25519.PrivateKey
	Directory Directory
	Egress    EgressStore
	// Connectors, when set, records connector requests at most once a
	// connectorUseInterval per server and relay origin.
	Connectors ConnectorRecorder
	// EgressBudget is how many bytes the relay sends in a calendar month
	// (UTC) before it throttles every splice. Zero means no budget.
	EgressBudget int64
	// DirectoryInterval overrides the least time between two stores of
	// one server's directory. Zero keeps the default.
	DirectoryInterval time.Duration
	// ReturnWait overrides edgeproto.HTTPReturnWait. Zero keeps it.
	ReturnWait time.Duration
	// RegionalRelays are the regional relays servers choose from, each
	// written as edgeproto.CanonicalOrigin writes it. Every Ready lists
	// them, and the relay probes each every edgeproto.PingInterval.
	RegionalRelays []string
	// RegionalProbeInterval overrides edgeproto.PingInterval between two
	// probes of the regional relays. Zero keeps it.
	RegionalProbeInterval time.Duration
	// Command is the name the edge was started as, which the relay's log
	// tells the operator to run.
	Command string
	// Wake, when set, starts a claimed server that holds no control
	// channel when a connection admitted to it arrives, and the connection
	// waits for the server to enroll. Nil refuses such a connection at once.
	Wake Waker
}

const (
	handshakeTimeout = 10 * time.Second
	writeTimeout     = 10 * time.Second
	directoryTimeout = 10 * time.Second
	// directoryInterval is the least time between two stores of one
	// server's directory. A store holds the edge database's write lock,
	// which sign-ins and connections of every account also take, so no
	// server may take it at will; a push in between waits, and only the
	// latest waiting push is stored.
	directoryInterval = 5 * time.Second
	egressFlushEvery  = time.Minute
	// throttledRate is the bytes per second every splice together may
	// carry once the egress budget is spent: dozens of terminals, no bulk
	// transfer, and at most about 650 GiB over a 31-day month.
	throttledRate = 256 << 10
	// throttledChunk bounds one throttled read, and so how long a read of
	// one server holds back another server's.
	throttledChunk = 4 << 10
	// maxUnclaimed bounds unclaimed registrations edge-wide. Each holds a
	// control socket for up to UnclaimedTTL, and the limits per address
	// block do not bound a sender holding many blocks.
	maxUnclaimed = 10000
	// drainRetryAfter and drainJitter are the reconnect hint drain gives
	// servers: long enough for a restarted edge to listen again, and
	// spread so its servers do not enroll at once.
	drainRetryAfter = 3 * time.Second
	drainJitter     = 5 * time.Second
	// spliceGrace is how long Shutdown lets relayed connections finish
	// before it closes them.
	spliceGrace = 2 * time.Second
)

// Relay is the edge relay. Register its HTTP endpoints on the edge's mux
// and serve the edge's HTTPS on Listener.
type Relay struct {
	origin string
	// origins holds each relay origin by host name. announced lists them
	// for Ready, nil while the edge has one.
	origins   map[string]string
	announced []string
	notices   []edgeproto.Notice
	key       ed25519.PrivateKey
	pub       ed25519.PublicKey
	dir       Directory
	store     EgressStore
	budget    int64
	command   string
	ctx       context.Context
	stop      context.CancelCauseFunc
	flushed   chan struct{}

	// Durations, rates and limits that tests shorten.
	handshakeTimeout  time.Duration
	attachDeadline    time.Duration
	httpConnWait      time.Duration
	returnWait        time.Duration
	wakeHold          time.Duration
	unclaimedTTL      time.Duration
	pingInterval      time.Duration
	idleTimeout       time.Duration
	directoryInterval time.Duration
	throttleRate      int64
	maxUnclaimed      int
	// directoryAfter is time.After; tests drive the directory store's
	// waits through it.
	directoryAfter func(time.Duration) <-chan time.Time

	mu      sync.Mutex
	closing bool
	servers map[string]*registration
	// conns holds every connection by id, and byServer and byDevice the
	// same connections by server id and by device id: addConnLocked and
	// removeConnLocked change all three.
	conns    map[string]*relayConn
	byServer connIndex
	byDevice connIndex
	// httpWaiting counts, per server id, the requests waiting for one of
	// its http connections or for it to enroll again.
	httpWaiting map[string]int
	// httpLimited holds, per server id, when a request to it was last
	// refused with errHTTPLimit, for httpLimitQuiet.
	httpLimited map[string]time.Time
	// away holds, per claimed server whose control channel ended within
	// returnWait, when it ended and a channel closed when the server
	// enrolls again.
	away map[string]*absence
	// waker is Config.Wake, and wakes holds, per server id, the start
	// under way.
	waker Waker
	wakes map[string]*wake
	// claims holds, by connection id, the claim connections a server may
	// still report as claimed.
	claims map[string]claimGrant
	// directories holds, per server id, the directory waiting to be
	// stored.
	directories map[string]*directoryWrite
	// revoking holds the servers with a pass over their connections
	// running; true when another was asked for meanwhile.
	revoking map[string]bool
	// turnsMu guards turns, which holds, per server id, the serverTurn
	// its enrollments, leaves and removals share while any of them runs
	// or waits.
	turnsMu sync.Mutex
	turns   map[string]*serverTurn
	// turnWait, when set, runs when one of them starts waiting for its
	// turn. Tests set it.
	turnWait func(serverID string)
	// connectors records connector requests, and connectorUsed holds,
	// for each server and relay origin, when one was last recorded, is
	// being recorded, or may next be tried after a failure, less
	// connectorUseInterval. connectorPruneAt is the size at which expired
	// entries are next dropped.
	connectors       ConnectorRecorder
	connectorUsed    map[connectorUse]time.Time
	connectorPruneAt int
	// recording holds the connector writes under way, which Shutdown
	// waits for before the store behind connectors closes.
	recording sync.WaitGroup

	addrs *addrlimit.Limiter

	// regionalRelays are Config.RegionalRelays, regionals the state of
	// each by origin, and probe the client that probes them every
	// probeInterval.
	regionalRelays []string
	regionals      map[string]*regionalState
	probe          *http.Client
	probeInterval  time.Duration
	// carriedDrops holds, per server without a control channel, the timer
	// that ends its carried connections once it stayed away carriedGrace.
	carriedDrops map[string]*time.Timer
	carriedGrace time.Duration

	// http pools the http connections of every server, keyed by server
	// id as the host of the request URL.
	http *http.Transport

	pace pacer

	flushMu sync.Mutex // serializes saves and month changes
	// ended and endedBytes are the month that ended and what it is still
	// owed, guarded by flushMu.
	ended      string
	endedBytes int64
	egress     egressMeter
	bytes      atomic.Uint64
	// refusalsMu guards refusalsMap and connectorMap.
	refusalsMu   sync.Mutex
	refusalsMap  map[string]uint64
	connectorMap map[ConnectorKey]uint64
	busy         busyLog
}

// New returns a relay and starts its egress accounting.
func New(ctx context.Context, cfg Config) (*Relay, error) {
	origins := map[string]string{}
	var announced []string
	for _, o := range append([]string{cfg.Origin}, cfg.MoreOrigins...) {
		c, err := edgeproto.Origin(o)
		if err != nil {
			return nil, fmt.Errorf("relay: %w", err)
		}
		host := edgeproto.OriginHost(c)
		if origins[host] != "" {
			return nil, fmt.Errorf("relay: relay origins %s and %s share the host name %s", origins[host], c, host)
		}
		origins[host] = c
		announced = append(announced, c)
	}
	if len(announced) > edgeproto.MaxRelayOrigins {
		return nil, fmt.Errorf("relay: %d relay origins, limit %d", len(announced), edgeproto.MaxRelayOrigins)
	}
	if len(cfg.Notices) > edgeproto.MaxRelayOrigins {
		return nil, fmt.Errorf("relay: %d notices, limit %d", len(cfg.Notices), edgeproto.MaxRelayOrigins)
	}
	if len(cfg.RegionalRelays) > edgeproto.MaxRegionalRelays {
		return nil, fmt.Errorf("relay: %d regional relays, limit %d", len(cfg.RegionalRelays), edgeproto.MaxRegionalRelays)
	}
	regionals := map[string]*regionalState{}
	for _, o := range cfg.RegionalRelays {
		if _, err := edgeproto.Origin(o); err != nil || edgeproto.CanonicalOrigin(o) != o || regionals[o] != nil {
			return nil, fmt.Errorf("relay: regional relay %q is not a canonical origin, or is listed twice", o)
		}
		regionals[o] = &regionalState{reason: "not probed yet"}
	}
	for _, n := range cfg.Notices {
		if !edgeproto.NoticeOrigin(n.Origin) || !edgeproto.NoticeOrigin(n.Replacement) {
			return nil, fmt.Errorf("relay: the notice for %s names %s; a notice names origins of at most 267 bytes without a leading zero in the port", n.Origin, n.Replacement)
		}
		if n.State == edgeproto.NoticeRetired && (slices.Contains(announced, n.Origin) || !slices.Contains(announced, n.Replacement)) {
			return nil, fmt.Errorf("relay: the retired notice for %s names %s: %s must not be a relay origin of this edge, and %s must be one", n.Origin, n.Replacement, n.Origin, n.Replacement)
		}
		if n.State != edgeproto.NoticeRetired && (!slices.Contains(announced, n.Origin) || !slices.Contains(announced, n.Replacement)) {
			return nil, fmt.Errorf("relay: the notice for %s names %s, and both must be relay origins of this edge", n.Origin, n.Replacement)
		}
	}
	origin := announced[0]
	if len(announced) == 1 {
		announced = nil
	}
	switch {
	case len(cfg.EdgeKey) != ed25519.PrivateKeySize:
		return nil, fmt.Errorf("relay: edge key is %d bytes, want %d", len(cfg.EdgeKey), ed25519.PrivateKeySize)
	case cfg.Directory == nil || cfg.Egress == nil:
		return nil, errors.New("relay: directory and egress store are required")
	case cfg.EgressBudget < 0:
		return nil, fmt.Errorf("relay: egress budget %d is negative", cfg.EgressBudget)
	}
	month := monthOf(time.Now())
	used, err := cfg.Egress.Egress(ctx, month)
	if err != nil {
		return nil, fmt.Errorf("relay: load egress for %s: %w", month, err)
	}
	r := &Relay{
		origin:            origin,
		origins:           origins,
		announced:         announced,
		notices:           cfg.Notices,
		key:               cfg.EdgeKey,
		pub:               cfg.EdgeKey.Public().(ed25519.PublicKey),
		dir:               cfg.Directory,
		store:             cfg.Egress,
		budget:            cfg.EgressBudget,
		command:           cfg.Command,
		flushed:           make(chan struct{}),
		handshakeTimeout:  handshakeTimeout,
		attachDeadline:    edgeproto.AttachDeadline,
		httpConnWait:      edgeproto.HTTPConnWait,
		returnWait:        cmp.Or(cfg.ReturnWait, edgeproto.HTTPReturnWait),
		wakeHold:          wakeHold,
		waker:             cfg.Wake,
		wakes:             map[string]*wake{},
		unclaimedTTL:      edgeproto.UnclaimedTTL,
		pingInterval:      edgeproto.PingInterval,
		idleTimeout:       edgeproto.ControlIdleTimeout,
		directoryInterval: directoryInterval,
		directoryAfter:    time.After,
		throttleRate:      throttledRate,
		maxUnclaimed:      maxUnclaimed,
		servers:           map[string]*registration{},
		conns:             map[string]*relayConn{},
		byServer:          connIndex{},
		byDevice:          connIndex{},
		httpWaiting:       map[string]int{},
		httpLimited:       map[string]time.Time{},
		away:              map[string]*absence{},
		claims:            map[string]claimGrant{},
		directories:       map[string]*directoryWrite{},
		revoking:          map[string]bool{},
		turns:             map[string]*serverTurn{},
		connectors:        cfg.Connectors,
		connectorUsed:     map[connectorUse]time.Time{},
		connectorPruneAt:  connectorPruneMin,
		addrs:             addrlimit.New(addrlimit.MaxOpen),
		regionalRelays:    cfg.RegionalRelays,
		regionals:         regionals,
		probeInterval:     cmp.Or(cfg.RegionalProbeInterval, edgeproto.PingInterval),
		carriedDrops:      map[string]*time.Timer{},
		carriedGrace:      edgeproto.CarriedGrace,
		refusalsMap:       map[string]uint64{},
		connectorMap:      map[ConnectorKey]uint64{},
	}
	if cfg.DirectoryInterval > 0 {
		r.directoryInterval = cfg.DirectoryInterval
	}
	r.http = &http.Transport{
		DialContext:         r.dialHTTP,
		MaxConnsPerHost:     edgeproto.MaxHTTPConnsPerServer,
		MaxIdleConnsPerHost: edgeproto.MaxHTTPConnsPerServer,
		IdleConnTimeout:     edgeproto.HTTPIdleTimeout,
		DisableCompression:  true,
	}
	// HTTP/1.1 only: an HTTP/2 stream buffers up to 4 MiB of body however
	// little the probe reads.
	var h1 http.Protocols
	h1.SetHTTP1(true)
	r.probe = &http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10, Protocols: &h1},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	r.egress.month, r.egress.used = month, used
	r.ctx, r.stop = context.WithCancelCause(context.Background())
	go r.flushLoop()
	if len(r.regionalRelays) > 0 {
		go r.watchRegionals()
	}
	return r, nil
}

// signNotices returns the relay's notices and their signature for the
// server serverID, which dialed origin and sent nonce in its hello;
// nothing when the nonce is not NonceSize bytes, as from a server that
// does not know notices.
func (r *Relay) signNotices(serverID, origin string, nonce []byte) ([]edgeproto.Notice, []byte) {
	if len(nonce) != edgeproto.NonceSize {
		return nil, nil
	}
	return r.notices, edgeproto.SignNotices(r.key, serverID, origin, nonce, r.notices)
}

// Register adds the control, data, connect, claim and MCP endpoints to
// mux, which serves the relay origin.
func (r *Relay) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+edgeproto.PathServerControl, r.serveControl)
	mux.HandleFunc("GET "+edgeproto.PathServerData, r.serveData)
	mux.HandleFunc("GET "+edgeproto.PathConnect, func(w http.ResponseWriter, req *http.Request) {
		r.serveConnect(w, req, edgeproto.KindSSH)
	})
	mux.HandleFunc("GET "+edgeproto.PathClaimConnect, func(w http.ResponseWriter, req *http.Request) {
		r.serveConnect(w, req, edgeproto.KindClaim)
	})
	for _, p := range []string{edgeproto.PathMCP, edgeproto.PathMCP + "/", edgeproto.PathMCPResourceMetadata, edgeproto.PathMCPAuthServerMetadata} {
		mux.HandleFunc(p, r.serveHTTP)
	}
}

// Compression is off: the streams are already encrypted end to end, and
// compressing attacker-influenced data beside secrets is how CRIME works.
var acceptOptions = &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled}

// originOf is the relay origin req came in on. A host that names none of
// them gets Origin: the edge's handler refuses such a host before it
// reaches the relay.
func (r *Relay) originOf(req *http.Request) string {
	if o, ok := r.origins[edgeproto.RequestHost(req)]; ok {
		return o
	}
	return r.origin
}

// Origin is the relay origin the claimed server serverID enrolled at,
// which its grants and connector assertions must name, "" when it holds
// no control channel.
func (r *Relay) Origin(serverID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.servers[serverID]
	if reg == nil || !reg.claimed || reg.ctx.Err() != nil {
		return ""
	}
	return reg.origin
}

// Online reports whether serverID is claimed and holds a control channel.
func (r *Relay) Online(serverID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.servers[serverID]
	return reg != nil && reg.claimed && reg.ctx.Err() == nil
}

// Metrics is a snapshot of the relay's counters.
type Metrics struct {
	// Servers counts claimed servers holding a control channel;
	// UnclaimedServers the unclaimed ones; ServersByProtocol all of them
	// by the protocol version negotiated with each.
	Servers           int
	UnclaimedServers  int
	ServersByProtocol map[int]int
	// Draining is set once Shutdown started.
	Draining bool
	// MCPWaiting counts connector requests waiting for a connection of
	// their server or for it to enroll again.
	MCPWaiting int
	// Splices counts attached connections the edge carries itself.
	Splices int
	// BytesRelayed counts bytes the edge sent to either side since it
	// started; EgressThisMonth the calendar month's total, persisted,
	// with what the edge's probes found its regional relays carried.
	BytesRelayed    uint64
	EgressThisMonth int64
	Throttled       bool
	// Refusals counts refused connections and enrollments by reason.
	Refusals map[string]uint64
	// ServersByOrigin counts servers holding a control channel by the
	// relay origin they enrolled at, every relay origin included.
	// ConnectorRequests counts connector requests since the relay
	// started by the relay origin they came in on and the protocol
	// version of the server they were for, 0 when it was not connected.
	ServersByOrigin   map[string]int
	ConnectorRequests map[ConnectorKey]uint64
	// Regionals is the state of each regional relay, as Config listed
	// them.
	Regionals []Regional
}

// ConnectorKey is a ConnectorRequests counter.
type ConnectorKey struct {
	Origin   string
	Protocol int
}

// Metrics returns the relay's counters.
func (r *Relay) Metrics() Metrics {
	m := Metrics{ServersByProtocol: map[int]int{}, ServersByOrigin: map[string]int{}}
	for _, o := range r.origins {
		m.ServersByOrigin[o] = 0
	}
	homes, carried := map[string]int{}, map[string]int{}
	r.mu.Lock()
	m.Draining = r.closing
	for _, reg := range r.servers {
		m.ServersByProtocol[reg.version]++
		m.ServersByOrigin[reg.origin]++
		homes[reg.home]++
		if reg.claimed {
			m.Servers++
		} else {
			m.UnclaimedServers++
		}
	}
	for _, c := range r.conns {
		if c.spliced {
			m.Splices++
		}
		carried[c.carrier]++
	}
	for _, o := range r.regionalRelays {
		g := Regional{Origin: o, State: RegionalDown, Reason: r.regionals[o].reason, Servers: homes[o],
			Connections: carried[o], Handoffs: r.regionals[o].handoffs}
		if r.regionals[o].up {
			g.State = RegionalUp
		}
		m.Regionals = append(m.Regionals, g)
	}
	for _, n := range r.httpWaiting {
		m.MCPWaiting += n
	}
	r.mu.Unlock()
	m.BytesRelayed = r.bytes.Load()
	m.EgressThisMonth = r.egress.usage()
	m.Throttled = r.throttled()
	r.refusalsMu.Lock()
	m.Refusals = maps.Clone(r.refusalsMap)
	m.ConnectorRequests = maps.Clone(r.connectorMap)
	r.refusalsMu.Unlock()
	return m
}

func (r *Relay) countRefusal(reason string) {
	r.refusalsMu.Lock()
	r.refusalsMap[reason]++
	r.refusalsMu.Unlock()
}

// RevokeDevice closes every live connection of a device whose token was
// revoked and tells each server it reached.
func (r *Relay) RevokeDevice(deviceID string) {
	servers := r.closeConns(r.byDevice.conns(deviceID), edgeproto.RefusalTokenRevoked)
	for _, reg := range servers {
		if err := reg.send(edgeproto.DeviceRevoked{DeviceID: deviceID}); err != nil {
			slog.Warn("relay: device revocation not delivered", "server", reg.id, "error", err)
		}
	}
}

// AccountDeleted closes every live connection of the deleted account a and
// sends each connected server among servers the deletions it is owed.
func (r *Relay) AccountDeleted(a edgeproto.Account, servers []string) {
	r.closeConns(func(yield func(*relayConn) bool) {
		for _, c := range r.conns {
			if sameAccount(c.account, a) && !yield(c) {
				return
			}
		}
	}, edgeproto.RefusalTokenRevoked)
	r.mu.Lock()
	var regs []*registration
	for _, id := range servers {
		if reg := r.servers[id]; reg != nil {
			regs = append(regs, reg)
		}
	}
	r.mu.Unlock()
	for _, reg := range regs {
		go r.deliverDeletions(reg)
	}
}

func sameAccount(a, b edgeproto.Account) bool {
	return a.Provider == b.Provider && a.Subject == b.Subject
}

// CloseServer closes every live connection to serverID.
func (r *Relay) CloseServer(serverID string) {
	r.closeConns(r.byServer.conns(serverID), edgeproto.RefusalNotConnected)
}

// Remove forgets serverID at the edge, as owner asked, then tells the
// server, closes its control channel and closes its connections. When
// owner no longer owns serverID it forgets and tells nothing. It runs in
// serverID's turn, so an enrollment of the server either installs its
// registration before the removal, which then ends it, or reads the
// server unclaimed after it, and an owner change committed while it waits
// is seen.
func (r *Relay) Remove(ctx context.Context, serverID string, owner edgeproto.Account) error {
	ctx, cancel := context.WithTimeout(ctx, directoryTimeout)
	defer cancel()
	release, err := r.turn(ctx, serverID)
	if err != nil {
		return fmt.Errorf("relay: remove server %s: %w", serverID, err)
	}
	defer release()
	if err := r.dir.Remove(ctx, serverID, owner); err != nil {
		return fmt.Errorf("relay: remove server %s: %w", serverID, err)
	}
	r.mu.Lock()
	r.dropClaimsLocked(serverID)
	r.mu.Unlock()
	r.unenroll(ctx, serverID)
	return nil
}

// unenroll tells serverID that its owner removed it at the edge, within
// ctx, closes its control channel and closes its connections, told or
// not. The server closes those a regional relay carries when it reads the
// message.
func (r *Relay) unenroll(ctx context.Context, serverID string) {
	r.mu.Lock()
	reg := r.servers[serverID]
	if reg != nil {
		reg.unenrolled = true
	}
	if a := r.away[serverID]; a != nil {
		close(a.back)
		delete(r.away, serverID)
	}
	r.mu.Unlock()
	if reg != nil {
		if err := reg.sendWithin(ctx, edgeproto.Unenroll{}); err != nil {
			slog.Warn("relay: unenroll not delivered", "server", serverID, "error", err)
		}
		reg.cancel(errUnenrolled)
	}
	r.CloseServer(serverID)
}

// closeConns cancels the connections conns yields with cause and returns
// the registrations of the servers they were for. It ranges over conns
// holding Relay.mu.
func (r *Relay) closeConns(conns iter.Seq[*relayConn], cause error) []*registration {
	r.mu.Lock()
	defer r.mu.Unlock()
	var regs []*registration
	seen := map[string]bool{}
	for c := range conns {
		c.cancel(cause)
		if reg := r.servers[c.serverID]; reg != nil && !seen[c.serverID] {
			seen[c.serverID] = true
			regs = append(regs, reg)
		}
	}
	return regs
}

// Shutdown refuses new control channels and connections, closes idle http
// connections, sends drain to every server while relayed connections get
// spliceGrace to finish, closes every control channel and connection, and
// saves the egress counter. A drain still unsent when ctx ends is
// abandoned. A connection a regional relay carries is neither waited for
// nor closed: its server closes it when it next enrolls, at an edge that
// no longer holds it.
func (r *Relay) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	r.closing = true
	regs := make([]*registration, 0, len(r.servers))
	for _, reg := range r.servers {
		regs = append(regs, reg)
	}
	r.mu.Unlock()

	r.http.CloseIdleConnections()
	drain := edgeproto.Drain{RetryAfterMS: drainRetryAfter.Milliseconds(), JitterMS: drainJitter.Milliseconds()}
	var wg sync.WaitGroup
	wg.Go(func() { r.closeSplices(ctx) })
	wg.Go(r.recording.Wait)
	for _, reg := range regs {
		wg.Go(func() {
			if err := reg.sendWithin(ctx, drain); err != nil {
				slog.Warn("relay: drain not delivered", "server", reg.id, "error", err)
			}
			reg.cancel(errDraining)
		})
	}
	wg.Wait()
	r.stop(errDraining)
	r.busy.flush()
	<-r.flushed
	return r.flushEgress(ctx, time.Now())
}

// closeSplices waits up to spliceGrace, or until ctx ends, for the
// connections the edge carries itself to end on their own, then closes the
// rest.
func (r *Relay) closeSplices(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, spliceGrace)
	defer cancel()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		r.mu.Lock()
		var own []*relayConn
		for _, c := range r.conns {
			if c.carrier == "" {
				own = append(own, c)
			}
		}
		if len(own) == 0 || ctx.Err() != nil {
			for _, c := range own {
				c.cancel(edgeproto.RefusalNotConnected)
			}
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}
