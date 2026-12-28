package relay

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"sync"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// Reasons a control channel closes, sent to the server as the close
// reason.
var (
	errReplaced      = errors.New(edgeproto.CloseReplaced)
	errUnclaimed     = fmt.Errorf("unclaimed for %s: an unclaimed server is relayed only claim connections, for this long", edgeproto.UnclaimedTTL)
	errDraining      = errors.New("edge is shutting down")
	errUnenrolled    = errors.New(edgeproto.CloseUnenrolled)
	errClaimRecorded = errors.New("claim recorded after this connection enrolled; reconnect to learn it")
)

// errNotCarried ends a carried connection the edge stopped holding
// without the server reporting its end: the server stayed away for
// carriedGrace, or enrolled again below edgeproto.VersionRegionalRelay.
var errNotCarried = errors.New("the server no longer holds this connection at a regional relay")

// registration is one authenticated control channel.
type registration struct {
	id   string
	name string
	// origin is the relay origin the server enrolled at.
	origin string
	policy edgeproto.AccessPolicy
	addr   netip.Prefix
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelCauseFunc
	// version is the protocol version negotiated with the server, and
	// agentVersion the release its hello named.
	version      int
	agentVersion string
	// key is the edge key Ready names. With signs set, every message from
	// Ready on goes in a SignFrame envelope signed with key for the
	// server's nonce, numbered seq. writing holds the one write in
	// progress, so seq order is wire order; after a failed write, failed
	// refuses the rest, since the server may have read that number.
	key     ed25519.PrivateKey
	signs   bool
	nonce   [edgeproto.NonceSize]byte
	writing chan struct{}
	seq     uint64
	failed  error
	// turn holds the one throttled read this server's connections may
	// have waiting.
	turn chan struct{}
	// ready is closed once Ready is sent: the server takes no other
	// message before it, and reg is in Relay.servers sooner, so send
	// waits for it.
	ready chan struct{}
	// unenrolled is set once the edge removes the server, before it
	// tells the server.
	unenrolled bool
	// claimed, unenrolled, directory and hasDirectory are guarded by
	// Relay.mu.
	// directory is the latest directory an unclaimed server pushed: it
	// pushes one as it accepts a claim, which may arrive before the edge
	// recorded the claim.
	claimed      bool
	directory    []edgeproto.DirectoryEntry
	hasDirectory bool
	// One deletion drain per enrollment, guarded by Relay.mu. A wake
	// during an empty read must cause another read before it can exit.
	drainingDeletions bool
	deletionsQueued   bool
	awaiting          edgeproto.AccountDeleted
	applied           chan struct{}
	// home is the regional relay the server last chose, empty for none
	// and for a server below edgeproto.VersionRegionalRelay, which is
	// handed no connection. It is guarded by Relay.mu.
	home string
	// confirming is set while a claim report with Confirm set runs, and
	// nextConfirm is the latest report that arrived meanwhile. Both are
	// guarded by Relay.mu.
	confirming  bool
	nextConfirm *edgeproto.Claimed
	// claimsClosed is set when the server leaves or its owner removes it:
	// it takes no more claim connections. Guarded by Relay.mu.
	claimsClosed bool
	// frames reads the server's messages. signing is set while a signed
	// Signing that arrived on this connection waits to be recorded,
	// guarded by Relay.mu.
	frames  *serverFrames
	signing bool
	// firstBy is the end of the enrollment, by when the server's first
	// message is due. first is closed once that message was read, and
	// signedConn then tells, guarded by Relay.mu, whether it came signed:
	// only then does the edge take a claim on this connection. dsa is set
	// for a DSA host key, which signs none.
	firstBy    time.Time
	first      chan struct{}
	signedConn bool
	dsa        bool
}

// send writes m once Ready is sent, or fails when g ends first.
func (g *registration) send(m edgeproto.Message) error {
	return g.sendWithin(context.Background(), m)
}

func (g *registration) sendWithin(ctx context.Context, m edgeproto.Message) error {
	select {
	case <-g.ready:
	case <-g.ctx.Done():
		return fmt.Errorf("relay: send to server %s: %w", g.id, context.Cause(g.ctx))
	case <-ctx.Done():
		return fmt.Errorf("relay: send to server %s: %w", g.id, context.Cause(ctx))
	}
	_, err := g.writeWithin(ctx, m)
	return err
}

// write writes m and returns the bytes it wrote. The write is not bound
// to g.ctx: cancelling the context of a write in progress drops the
// socket without the close frame that gives the server the cause.
func (g *registration) write(m edgeproto.Message) ([]byte, error) {
	return g.writeWithin(context.Background(), m)
}

func (g *registration) writeWithin(ctx context.Context, m edgeproto.Message) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	select {
	case g.writing <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("relay: send to server %s: %w", g.id, context.Cause(ctx))
	}
	defer func() { <-g.writing }()
	if g.failed != nil {
		return nil, fmt.Errorf("relay: send to server %s: an earlier signed message failed: %w", g.id, g.failed)
	}
	data, err := edgeproto.EncodeControl(m)
	if err != nil {
		return nil, err
	}
	if g.signs {
		if data, err = edgeproto.SignFrame(g.key, g.id, g.origin, g.nonce[:], g.version, g.seq, data); err != nil {
			return nil, err
		}
	}
	if err := g.ws.Write(ctx, websocket.MessageText, data); err != nil {
		if g.signs {
			g.failed = err
		}
		return nil, fmt.Errorf("relay: send to server %s: %w", g.id, err)
	}
	g.seq++
	return data, nil
}

// writeControl writes m and returns the bytes it wrote.
func writeControl(ctx context.Context, ws *websocket.Conn, m edgeproto.Message) ([]byte, error) {
	data, err := edgeproto.EncodeControl(m)
	if err != nil {
		return nil, err
	}
	return data, ws.Write(ctx, websocket.MessageText, data)
}

// readControl reads one message and returns it with the bytes it came in.
func readControl(ctx context.Context, ws *websocket.Conn) (edgeproto.Message, []byte, error) {
	_, data, err := ws.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	m, err := edgeproto.DecodeControl(data)
	return m, data, err
}

// closeReason fits err into a WebSocket close frame.
func closeReason(err error) string {
	const maxCloseReason = 123
	s := err.Error()
	var w signingWriteError
	if errors.As(err, &w) {
		s = w.reason()
	}
	if len(s) > maxCloseReason {
		s = s[:maxCloseReason]
	}
	return s
}

func (r *Relay) serveControl(w http.ResponseWriter, req *http.Request) {
	remote, err := netip.ParseAddrPort(req.RemoteAddr)
	if err != nil {
		http.Error(w, fmt.Sprintf("relay: client address %q: %v", req.RemoteAddr, err), http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	closing := r.closing
	r.mu.Unlock()
	if closing {
		writeError(w, http.StatusServiceUnavailable, errDraining.Error())
		return
	}
	ws, err := websocket.Accept(w, req, acceptOptions)
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(edgeproto.MaxControlMessageSize)
	reg, err := r.enroll(ws, edgeproto.RateLimitKey(remote.Addr()), r.originOf(req))
	if err != nil {
		var refusal unsignedRefusal
		switch {
		case errors.Is(err, edgeproto.RefusalBusy):
			r.countRefusal("edge busy")
			r.busy.add()
		case errors.As(err, &refusal):
			r.countRefusal("enrollment refused")
			refusedUnsigned(r.command, refusal)
		default:
			r.countRefusal("enrollment refused")
			slog.Info("relay: enrollment refused", "client", remote, "error", err)
		}
		_ = ws.Close(websocket.StatusPolicyViolation, closeReason(err))
		return
	}
	r.serveRegistration(reg)
}

// busyLog logs enrollments refused with edgeproto.RefusalBusy at most once
// a second, with their count: a restart storm refuses thousands.
type busyLog struct {
	mu    sync.Mutex
	n     int
	timer *time.Timer
}

func (b *busyLog) add() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	if b.timer == nil {
		b.timer = time.AfterFunc(time.Second, b.flush)
	}
}

func (b *busyLog) flush() {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := b.n
	if b.timer != nil {
		b.timer.Stop()
	}
	b.n, b.timer = 0, nil
	if n == 0 {
		return
	}
	slog.Warn("relay: enrollments refused in the last second: the edge's database could not start their writes in time; the servers retry on their backoff",
		"refused", n, "reason", string(edgeproto.RefusalBusy))
}

// enroll runs the challenge and hello exchange and registers the server,
// which dialed origin.
func (r *Relay) enroll(ws *websocket.Conn, addr netip.Prefix, origin string) (*registration, error) {
	ctx, cancel := context.WithTimeoutCause(r.ctx, r.handshakeTimeout, fmt.Errorf("enrollment not completed within %s", r.handshakeTimeout))
	defer cancel()
	// The handshake's I/O is not bound to ctx, which would drop the socket
	// without the close frame that gives the server the cause.
	stop := context.AfterFunc(ctx, func() {
		_ = ws.Close(websocket.StatusPolicyViolation, closeReason(context.Cause(ctx)))
	})
	defer stop()
	nonce := make([]byte, edgeproto.NonceSize)
	_, _ = rand.Read(nonce) // crypto/rand.Read never returns an error.
	challengeData, err := writeControl(context.Background(), ws, edgeproto.Challenge{Version: edgeproto.Version, Nonce: nonce, Origin: origin})
	if err != nil {
		return nil, fmt.Errorf("relay: send challenge: %w", cmp.Or(context.Cause(ctx), err))
	}
	m, helloData, err := readControl(context.Background(), ws)
	if err != nil {
		return nil, fmt.Errorf("relay: read hello: %w", cmp.Or(context.Cause(ctx), err))
	}
	hello, ok := m.(edgeproto.Hello)
	if !ok {
		return nil, fmt.Errorf("relay: expected hello, got %T", m)
	}
	// A newer server speaks the challenge's version; one that names a
	// higher version still gets this edge's.
	version := min(hello.Version, edgeproto.Version)
	if err = edgeproto.CheckVersion(version); err != nil {
		return nil, err
	}
	hostKey, err := hello.PublicKey()
	if err != nil {
		return nil, err
	}
	id, err := edgeproto.VerifyEnrollment(hostKey, origin, nonce, hello.Signature)
	if err != nil {
		return nil, err
	}
	policy, err := edgeproto.ParseAccessPolicy(string(hello.AccessPolicy))
	if err != nil {
		return nil, err
	}
	release, err := r.turn(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("relay: wait for the running enrollment, leave or removal of %s: %w", id, err)
	}
	defer release()
	claimed, signsSince, err := r.dir.Enroll(ctx, id, hello.Name, policy, origin, hello.AgentVersion, false)
	if err != nil {
		return nil, enrollError(id, err)
	}

	reg := &registration{id: id, name: hello.Name, origin: origin, policy: policy, version: version, agentVersion: hello.AgentVersion, addr: addr, ws: ws,
		claimed: claimed, turn: make(chan struct{}, 1), ready: make(chan struct{}), writing: make(chan struct{}, 1),
		key: r.key, signs: hello.SignFrames && len(hello.NoticeNonce) == edgeproto.NonceSize,
		first: make(chan struct{}), dsa: hostKey.Type() == ssh.InsecureKeyAlgoDSA} //nolint:staticcheck // named to refuse a claim it cannot sign
	reg.firstBy, _ = ctx.Deadline()
	if reg.signs {
		reg.nonce = [edgeproto.NonceSize]byte(hello.NoticeNonce)
	}
	reg.ctx, reg.cancel = context.WithCancelCause(r.ctx)
	// The registration of a server the edge records as signing is pending
	// until its first message verifies: the Hello is covered only by that
	// message's signature.
	pending := !signsSince.IsZero()
	var carried []*relayConn
	if !pending {
		if carried, err = r.install(reg); err != nil {
			reg.cancel(err)
			return nil, err
		}
	}
	release()

	state := edgeproto.StateUnclaimed
	if claimed {
		state = edgeproto.StateClaimed
	}
	var owner *edgeproto.Account
	if claimed && hello.ProvisionedOwner {
		if owner, err = r.dir.ProvisionedOwner(ctx, id); err != nil {
			err = fmt.Errorf("relay: read the provisioned owner of %s: %w", id, err)
			r.unregister(reg, err)
			return nil, err
		}
	}
	notices, noticesSig := r.signNotices(id, origin, hello.NoticeNonce)
	readyData, err := reg.write(edgeproto.Ready{ServerID: id, State: state, EdgeKey: reg.key.Public().(ed25519.PublicKey), RelayOrigins: r.announced,
		Notices: edgeproto.Notices{Sent: notices}, NoticesSignature: noticesSig, RegionalRelays: r.regionalRelays, ConfirmsClaims: true,
		SignFrames: true, Owner: owner})
	if err != nil {
		r.unregister(reg, err)
		return nil, err
	}
	reg.frames = &serverFrames{ws: ws, serverID: id, hostKey: hostKey, origin: origin, nonce: nonce, protocol: version,
		transcript: edgeproto.ServerFrameTranscript(challengeData, helloData, readyData), signsSince: signsSince}
	if pending {
		if carried, err = r.admitVerified(ctx, reg); err != nil {
			reg.cancel(err)
			return nil, err
		}
	}
	// Written before reg.ready is released, so the server reads it before
	// any open or close on reg. A server below the version holds no such
	// connection any more.
	if version >= edgeproto.VersionRegionalRelay {
		held := edgeproto.Carried{Conns: make([]edgeproto.CarriedConn, 0, len(carried))}
		for _, c := range carried {
			held.Conns = append(held.Conns, edgeproto.CarriedConn{ConnID: c.id})
		}
		if _, err := reg.write(held); err != nil {
			r.unregister(reg, err)
			return nil, err
		}
	} else {
		for _, c := range carried {
			c.cancel(errNotCarried)
		}
	}
	close(reg.ready)
	slog.Info("relay: server enrolled", "server", id, "state", state, "protocol", version, "signed", reg.signs, "agent_version", hello.AgentVersion, "origin", origin)
	return reg, nil
}

// enrollError is what an enrollment of serverID refused or failed by
// Directory.Enroll's err closes with.
func enrollError(serverID string, err error) error {
	var refusal edgeproto.Refusal
	if errors.As(err, &refusal) {
		return refusal
	}
	return fmt.Errorf("relay: claim state of %s: %w", serverID, err)
}

// install makes reg its server's current registration, in the server's
// turn, and returns the connections a regional relay carries for the
// server.
func (r *Relay) install(reg *registration) ([]*relayConn, error) {
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return nil, errDraining
	}
	if !reg.claimed {
		if err := r.admitUnclaimedLocked(reg.addr, reg.id); err != nil {
			r.mu.Unlock()
			return nil, err
		}
	}
	old := r.servers[reg.id]
	r.servers[reg.id] = reg
	if a := r.away[reg.id]; a != nil {
		close(a.back)
		delete(r.away, reg.id)
	}
	if reg.claimed {
		r.wokenLocked(reg.id)
	}
	if t := r.carriedDrops[reg.id]; t != nil {
		t.Stop()
		delete(r.carriedDrops, reg.id)
	}
	// Read in the hold that installs reg: a carried connection that ends
	// later reads reg in endCarried, and so tells the server on reg.
	var carried []*relayConn
	for c := range r.byServer[reg.id] {
		if c.carrier != "" {
			carried = append(carried, c)
		}
	}
	r.mu.Unlock()
	if old != nil {
		old.cancel(errReplaced)
	}
	if !reg.claimed {
		// `cloudfield-edge servers remove` forgets a server without telling
		// the relay, which learns it here.
		r.revokeSoon(reg.id)
	}
	return carried, nil
}

// admitUnclaimedLocked refuses one more unclaimed registration from the
// client block addr when a block it lies in (edgeproto.RateLimitKeys), or
// the edge, holds its limit. A registration for serverID does not count:
// the new one would replace it.
func (r *Relay) admitUnclaimedLocked(addr netip.Prefix, serverID string) error {
	blocks := edgeproto.RateLimitKeys(addr.Addr())
	inBlock := make([]int, len(blocks))
	total := 0
	for id, reg := range r.servers {
		if id == serverID || reg.claimed {
			continue
		}
		total++
		for i, b := range blocks {
			if b.Contains(reg.addr.Addr()) {
				inBlock[i]++
			}
		}
	}
	for i, b := range blocks {
		if limit := edgeproto.MaxUnclaimedPerAddress * edgeproto.RateLimitScale(b); inBlock[i] >= limit {
			return fmt.Errorf("relay: %d unclaimed servers are already connected from %s; claim one first", limit, b)
		}
	}
	if total >= r.maxUnclaimed {
		return fmt.Errorf("relay: this edge already holds its limit of %d unclaimed servers", r.maxUnclaimed)
	}
	return nil
}

func (r *Relay) unregister(reg *registration, cause error) {
	reg.cancel(cause)
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.servers[reg.id] != reg {
		return
	}
	delete(r.servers, reg.id)
	carries := false
	for c := range r.byServer[reg.id] {
		carries = carries || c.carrier != ""
	}
	if carries {
		var t *time.Timer
		t = time.AfterFunc(r.carriedGrace, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			// An enrollment since replaced or removed t.
			if r.carriedDrops[reg.id] != t {
				return
			}
			delete(r.carriedDrops, reg.id)
			for c := range r.byServer[reg.id] {
				if c.carrier != "" {
					c.cancel(errNotCarried)
				}
			}
		})
		r.carriedDrops[reg.id] = t
	}
	if !returns(reg) {
		return
	}
	for id, a := range r.away {
		if now.Sub(a.since) >= r.returnWait {
			delete(r.away, id)
		}
	}
	if r.away[reg.id] == nil {
		r.away[reg.id] = &absence{since: now, back: make(chan struct{})}
	}
}

// returns reports whether requests wait for the server of reg, which
// ended, to enroll again: it was claimed and did not leave the edge.
// Relay.mu guards claimed and unenrolled.
func returns(reg *registration) bool {
	return reg.claimed && !reg.unenrolled && !errors.Is(context.Cause(reg.ctx), errUnenrolled)
}

// awayLocked returns serverID's absence within returnWait of its start,
// or nil. A claimed registration that ended but is not unregistered yet
// starts one, which unregister keeps.
func (r *Relay) awayLocked(serverID string, now time.Time) *absence {
	a := r.away[serverID]
	if a == nil {
		reg := r.servers[serverID]
		if reg == nil || reg.ctx.Err() == nil || !returns(reg) {
			return nil
		}
		a = &absence{since: now, back: make(chan struct{})}
		r.away[serverID] = a
	}
	if now.Sub(a.since) >= r.returnWait {
		return nil
	}
	return a
}

// absence is a claimed server's time away from the edge, from when its
// control channel ended; back is closed when it enrolls again.
type absence struct {
	since time.Time
	back  chan struct{}
}

// serveRegistration reads the server's messages until the control channel
// closes. Cancelling reg.ctx closes it with the cause as the reason.
func (r *Relay) serveRegistration(reg *registration) {
	context.AfterFunc(reg.ctx, func() {
		cause := context.Cause(reg.ctx)
		_ = reg.ws.Close(closeStatus(cause), closeReason(cause))
	})
	ttl := time.AfterFunc(r.unclaimedTTL, func() {
		r.mu.Lock()
		claimed := reg.claimed
		r.mu.Unlock()
		if !claimed {
			reg.cancel(errUnclaimed)
		}
	})
	defer ttl.Stop()
	// Silence is timed apart from the read: a read whose context ends drops
	// the socket without the close frame that gives the cause.
	silent := fmt.Errorf("server silent for %s", r.idleTimeout)
	idle := time.AfterFunc(r.idleTimeout, func() {
		slog.Info("relay: control channel closed", "server", reg.id, "error", silent)
		r.unregister(reg, silent)
	})
	defer idle.Stop()
	go r.keepAlive(reg)
	r.mu.Lock()
	r.queueDeletionsLocked(reg)
	r.mu.Unlock()

	for {
		m, err := reg.frames.read()
		idle.Reset(r.idleTimeout)
		r.firstRead(reg)
		if errors.Is(err, edgeproto.ErrUnknownMessage) {
			continue
		}
		if err == nil {
			err = r.handle(reg, m)
		}
		if err != nil {
			if reg.ctx.Err() == nil {
				slog.Info("relay: control channel closed", "server", reg.id, "error", err)
			}
			r.unregister(reg, err)
			// Close here too: serveControl drops the connection once this
			// returns, which would cut short the close that carries the
			// reason, such as why an ownership report was refused.
			cause := context.Cause(reg.ctx)
			_ = reg.ws.Close(closeStatus(cause), closeReason(cause))
			return
		}
	}
}

func (r *Relay) keepAlive(reg *registration) {
	t := time.NewTicker(r.pingInterval)
	defer t.Stop()
	for {
		select {
		case <-reg.ctx.Done():
			return
		case <-t.C:
			if err := reg.send(edgeproto.Ping{}); err != nil {
				reg.cancel(err)
				return
			}
		}
	}
}

func (r *Relay) handle(reg *registration, m edgeproto.Message) error {
	switch m := m.(type) {
	case edgeproto.Ping:
		return reg.send(edgeproto.Pong{})
	case edgeproto.Pong:
		return nil
	case edgeproto.OpenResult:
		r.mu.Lock()
		c := r.conns[m.ConnID]
		r.mu.Unlock()
		if c != nil && c.serverID == reg.id {
			select {
			case c.result <- m.Error:
			default:
			}
		}
		return nil
	case edgeproto.Directory:
		r.replaceDirectory(reg, m)
		return nil
	case edgeproto.Claimed:
		return r.claimReported(reg, m)
	case edgeproto.OwnerTransferred:
		return r.transferReported(reg, m)
	case edgeproto.Ownerless:
		if !r.claimed(reg) {
			return nil
		}
		if refusal := r.unsigned(reg); refusal != "" {
			// An older server sends it at every enrollment: closing would
			// cut its members off each time.
			slog.Warn("relay: kept the owner of a server that reported itself ownerless: the edge records an ownership change only from signed control messages",
				"server", reg.id, "reason", string(refusal))
			return nil
		}
		return r.ownerChanged(reg, r.recordOwner(reg, func(ctx context.Context) error { return r.dir.DropOwner(ctx, reg.id) }))
	case edgeproto.AccountDeletionApplied:
		r.mu.Lock()
		if reg.applied != nil && reg.awaiting == edgeproto.AccountDeleted(m) {
			close(reg.applied)
			reg.applied = nil
			reg.awaiting = edgeproto.AccountDeleted{}
		}
		r.mu.Unlock()
		return nil
	case edgeproto.Home:
		home := m.RegionalRelay
		if r.regionals[home] == nil || reg.version < edgeproto.VersionRegionalRelay {
			home = ""
		}
		r.mu.Lock()
		reg.home = home
		r.mu.Unlock()
		return nil
	case edgeproto.ConnClosed:
		r.mu.Lock()
		c := r.conns[m.ConnID]
		r.mu.Unlock()
		if c != nil && c.serverID == reg.id && c.carrier != "" {
			if m.Error != "" {
				r.countRefusal("server did not attach at the regional relay")
				slog.Info("relay: server did not attach at the regional relay", "server", reg.id, "conn", c.id, "regional", c.carrier, "error", m.Error)
			}
			c.cancel(errConnClosed)
		}
		return nil
	case edgeproto.Unenroll:
		return r.leave(reg)
	case edgeproto.Signing:
		if !reg.frames.signed {
			return nil
		}
		r.mu.Lock()
		reg.signing = true
		r.mu.Unlock()
		return r.recordSigning(reg)
	}
	return fmt.Errorf("relay: unexpected %T from server", m)
}

// reportRefused is an ownership report the edge did not record. A
// transfer is answered with it. Any other report closes the control
// channel with it as the reason; the server, reconnecting, learns from
// ready whether the edge holds it as claimed.
func reportRefused(format string, args ...any) error {
	return fmt.Errorf("ownership report refused: "+format, args...)
}

// claimReported records the owner a server reported after a claim
// connection presented its claim code. Only a claim connection the relay
// opened to this server within claimReportWindow counts, and only for the
// account that connection was opened for: a server cannot name an owner
// of its choosing, or report a claim of another server. Only a report on a
// connection whose messages are signed counts. A report with Confirm set
// is answered by confirmSoon.
func (r *Relay) claimReported(reg *registration, m edgeproto.Claimed) error {
	if m.Confirm {
		r.confirmSoon(reg, m)
		return nil
	}
	// The refusal's full text does not fit a close reason.
	switch r.unsigned(reg) {
	case edgeproto.RefusalClaimDSA:
		return reportRefused("DSA host key signs no control messages (sign_frames); use another key type")
	case edgeproto.RefusalClaimUnsigned:
		return reportRefused("control messages not signed (sign_frames); update the server")
	}
	r.mu.Lock()
	g, ok := r.claims[m.ConnID]
	if ok && g.serverID == reg.id {
		delete(r.claims, m.ConnID)
	}
	r.mu.Unlock()
	switch {
	case !ok || time.Now().After(g.expires):
		return reportRefused("connection %s is not a claim connection this edge opened in the last %s", m.ConnID, claimReportWindow)
	case g.serverID != reg.id:
		return reportRefused("connection %s is not to this server", m.ConnID)
	case m.Owner != edgeproto.AccountPrincipal(g.account):
		return reportRefused("the owner is not the account connection %s was opened for", m.ConnID)
	}
	r.mu.Lock()
	signs := reg.signing
	r.mu.Unlock()
	if signs {
		// The claim records the signing too, so it takes the server's turn
		// as recordSigning does.
		ctx, cancel := context.WithTimeout(reg.ctx, directoryTimeout)
		defer cancel()
		release, err := r.turn(ctx, reg.id)
		if err != nil {
			return fmt.Errorf("relay: wait for the running enrollment, leave or removal of %s: %w", reg.id, err)
		}
		defer release()
		r.mu.Lock()
		signs = reg.signing && r.servers[reg.id] == reg
		r.mu.Unlock()
	}
	return r.recordOwner(reg, func(ctx context.Context) error {
		err := r.dir.RecordClaim(ctx, reg.id, reg.name, reg.policy, g.account, reg.origin, reg.agentVersion, signs)
		switch {
		case err == nil && signs:
			r.signingRecorded(reg)
		case err != nil && !errors.As(err, new(edgeproto.Refusal)):
			return claimWriteFailed(reg.id, err, signs)
		}
		return err
	})
}

// claimWriteError is a failure to write a claim a server reported, which
// closes its control channel with the cause.
type claimWriteError struct{ err error }

func (e claimWriteError) Error() string { return "ownership report refused: " + e.err.Error() }

func (e claimWriteError) Unwrap() error { return e.err }

// claimWriteFailed is the error a claim of server serverID that failed to
// write with err closes the control channel with; signs is whether the
// claim carried the server's Signing.
func claimWriteFailed(serverID string, err error, signs bool) error {
	if signs {
		return signingWriteError{serverID, err}
	}
	return claimWriteError{err}
}

// ownerChanged runs after a transfer or an ownerless report was recorded,
// err being nil. A directory no longer ends the owner's connections, so a
// former owner's end here unless the directory names them. The pass asks
// the store about every connection, so it runs beside the control
// channel's reader.
func (r *Relay) ownerChanged(reg *registration, err error) error {
	if err == nil {
		r.revokeSoon(reg.id)
	}
	return err
}

// transferReported records the owner a server reported after an admin
// transferred it, and answers with the outcome: the server made the
// transfer only on the condition that the edge records it, which it does
// only from a connection whose messages are signed.
func (r *Relay) transferReported(reg *registration, m edgeproto.OwnerTransferred) error {
	err := reportRefused("this server was never claimed at this edge; claim it first")
	switch refusal := r.unsigned(reg); {
	case !r.claimed(reg):
	case refusal != "":
		err = reportRefused("%s", refusal)
	default:
		err = r.recordOwner(reg, func(ctx context.Context) error { return r.dir.TransferOwner(ctx, reg.id, m.Owner) })
	}
	res := edgeproto.OwnerTransferResult{ID: m.ID, Owner: m.Owner}
	if err != nil {
		res.Error = err.Error()
	}
	_ = r.ownerChanged(reg, err)
	return reg.send(res)
}

// recordOwner runs record and, once it succeeded, treats reg as claimed.
// A refusal's text becomes the report's refusal reason, and a failure to
// write the signing record with the claim is returned as it is; any other
// failure is logged and reported as internal.
func (r *Relay) recordOwner(reg *registration, record func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(reg.ctx, directoryTimeout)
	err := record(ctx)
	cancel()
	var refusal edgeproto.Refusal
	switch {
	case errors.As(err, &refusal):
		return reportRefused("%s", refusal)
	case errors.As(err, new(signingWriteError)), errors.As(err, new(claimWriteError)):
		return err
	case err != nil:
		slog.Error("relay: ownership report not recorded", "server", reg.id, "error", err)
		return reportRefused("internal error")
	}
	r.markClaimed(reg)
	return nil
}

// markClaimed treats reg as claimed once its owner is recorded.
func (r *Relay) markClaimed(reg *registration) {
	r.mu.Lock()
	if !reg.claimed {
		reg.claimed = true
		// A server removed and claimed again within the hour is a new
		// row that its earlier marks would keep unrecorded.
		maps.DeleteFunc(r.connectorUsed, func(u connectorUse, _ time.Time) bool { return u.serverID == reg.id })
		if reg.hasDirectory {
			r.queueDirectoryLocked(reg, reg.directory)
			reg.directory, reg.hasDirectory = nil, false
		}
	}
	cur := r.servers[reg.id]
	stale := cur != nil && cur != reg && !cur.claimed
	r.mu.Unlock()
	if stale {
		// The server enrolled again before this report was recorded and
		// was told it is unclaimed.
		cur.cancel(errClaimRecorded)
	}
}

func (r *Relay) claimed(reg *registration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return reg.claimed
}

func (r *Relay) queueDeletionsLocked(reg *registration) {
	if reg.drainingDeletions {
		reg.deletionsQueued = true
		return
	}
	reg.drainingDeletions = true
	go r.deliverDeletions(reg)
}

// Only one notice may be in flight. Never resend after an answer just
// because saving it failed, or when a new deletion wakes this drain.
func (r *Relay) deliverDeletions(reg *registration) {
	for reg.ctx.Err() == nil {
		var owed []edgeproto.AccountDeleted
		if !r.retryDeletionStore(reg, func(ctx context.Context) error {
			var err error
			owed, err = r.dir.PendingDeletions(ctx, reg.id)
			return err
		}) {
			return
		}
		r.mu.Lock()
		done := len(owed) == 0 && !reg.deletionsQueued
		reg.deletionsQueued = false
		reg.drainingDeletions = !done
		r.mu.Unlock()
		if done {
			return
		}
		for _, d := range owed {
			if reg.ctx.Err() != nil {
				return
			}
			applied := make(chan struct{})
			r.mu.Lock()
			reg.awaiting, reg.applied = d, applied
			r.mu.Unlock()
			if err := reg.send(d); err != nil {
				reg.cancel(err)
				return
			}
			select {
			case <-reg.ctx.Done():
				return
			case <-time.After(r.idleTimeout):
				reg.cancel(errors.New("account deletion not acknowledged"))
				return
			case <-applied:
			}
			if !r.retryDeletionStore(reg, func(ctx context.Context) error {
				// A replacement, even at another origin, must not read a
				// notice that this registration can still acknowledge.
				release, err := r.turn(ctx, reg.id)
				if err != nil {
					return err
				}
				defer release()
				if err := reg.ctx.Err(); err != nil {
					return err
				}
				return r.dir.DeletionApplied(ctx, reg.id, d)
			}) {
				return
			}
		}
	}
}

func (r *Relay) retryDeletionStore(reg *registration, store func(context.Context) error) bool {
	for retry := r.directoryInterval; reg.ctx.Err() == nil; retry = min(retry*2, maxDirectoryRetry) {
		ctx, cancel := context.WithTimeout(reg.ctx, directoryTimeout)
		err := store(ctx)
		cancel()
		if err == nil {
			return true
		}
		if reg.ctx.Err() != nil {
			break
		}
		slog.Warn("relay: retrying account deletion store", "server", reg.id, "error", err)
		if !r.waitDirectory(retry, reg.ctx.Done()) {
			break
		}
	}
	return false
}

// directoryPush is a directory reg pushed at queued, waiting to be
// stored, and how long to wait before storing it again should its store
// fail. retried marks a push whose store failed.
type directoryPush struct {
	reg     *registration
	entries []edgeproto.DirectoryEntry
	queued  time.Time
	retry   time.Duration
	retried bool
}

// directoryWrite holds a claimed server's latest directory push waiting
// to be stored.
type directoryWrite struct {
	pending *directoryPush
}

func (r *Relay) replaceDirectory(reg *registration, m edgeproto.Directory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg.claimed {
		r.queueDirectoryLocked(reg, m.Entries)
		return
	}
	reg.directory, reg.hasDirectory = m.Entries, true
}

// queueDirectoryLocked ignores a push from a control channel the server
// replaced: its frame can be read after the replacement, and would stand
// in for the current channel's push.
func (r *Relay) queueDirectoryLocked(reg *registration, entries []edgeproto.DirectoryEntry) {
	if r.servers[reg.id] != reg {
		return
	}
	w := r.directories[reg.id]
	if w == nil {
		w = &directoryWrite{}
		r.directories[reg.id] = w
		go r.storeDirectories(reg.id, w)
	}
	retry := r.directoryInterval
	if p := w.pending; p != nil && p.reg == reg {
		retry = p.retry
	}
	w.pending = &directoryPush{reg: reg, entries: entries, queued: time.Now(), retry: retry}
}

// maxDirectoryRetry bounds the wait before storing again a directory whose
// store failed.
const maxDirectoryRetry = time.Minute

// storeDirectories stores serverID's latest pushed directory at most once
// per directoryInterval, and ends after an interval with no push. It is
// keyed by server id, not by control channel, so reconnecting does not
// skip the wait. A store that fails other than by a refusal is retried
// while its control channel lasts, at a doubling interval: the server
// pushes a directory only when it changes, so it would not send this one
// again. A push whose control channel has ended is dropped unstored. A
// retry an account deletion owed to the server overtook is dropped too,
// and its control channel closed: the server learns of the deletion when
// it enrolls again, and then pushes its whole directory.
func (r *Relay) storeDirectories(serverID string, w *directoryWrite) {
	for {
		r.mu.Lock()
		p := w.pending
		w.pending = nil
		if p == nil {
			delete(r.directories, serverID)
			r.mu.Unlock()
			return
		}
		live := r.servers[serverID] == p.reg && p.reg.ctx.Err() == nil
		r.mu.Unlock()
		if !live {
			continue
		}
		var backoff time.Duration
		err := r.storeDirectory(p)
		var refusal edgeproto.Refusal
		switch {
		case err == nil || p.reg.ctx.Err() != nil:
		case errors.As(err, &refusal), errors.Is(err, ErrDeletionOwed):
			slog.Warn("relay: directory not stored; closing the control channel", "server", serverID, "error", err)
			p.reg.cancel(err)
		default:
			slog.Warn("relay: directory not stored; retrying", "server", serverID, "delay", p.retry, "error", err)
			next := min(2*p.retry, maxDirectoryRetry)
			r.mu.Lock()
			switch {
			case w.pending == nil:
				w.pending = &directoryPush{reg: p.reg, entries: p.entries, queued: p.queued, retry: next, retried: true}
			case w.pending.reg == p.reg:
				w.pending.retry = next
			}
			r.mu.Unlock()
			backoff = p.retry - r.directoryInterval
		}
		if !r.waitDirectory(r.directoryInterval, nil) {
			return
		}
		if backoff > 0 && !r.waitDirectory(backoff, p.reg.ctx.Done()) {
			return
		}
	}
}

// waitDirectory waits d, or until done closes, and reports false once the
// relay stops.
func (r *Relay) waitDirectory(d time.Duration, done <-chan struct{}) bool {
	select {
	case <-r.directoryAfter(d):
	case <-done:
	case <-r.ctx.Done():
		return false
	}
	return true
}

func (r *Relay) storeDirectory(p *directoryPush) error {
	ctx, cancel := context.WithTimeout(p.reg.ctx, directoryTimeout)
	defer cancel()
	var err error
	if p.retried {
		err = r.dir.ReplaceRetriedDirectory(ctx, p.reg.id, p.entries, p.queued)
	} else {
		err = r.dir.ReplaceDirectory(ctx, p.reg.id, p.entries)
	}
	if err != nil {
		return fmt.Errorf("relay: store directory of %s: %w", p.reg.id, err)
	}
	r.revoke(p.reg.id)
	return nil
}

// errUnchecked ends a connection whose access the edge could not check.
var errUnchecked = errors.New("the edge could not check this connection's access; connect again")

// revoke ends the ssh connections to serverID of accounts the edge would
// not admit now, by the test that admits a new one: a directory that does
// not name the owner does not end the owner's, and a connection admitted
// under an earlier claim of the server ends once its account is neither
// named nor the owner. A connection the edge cannot get an answer for ends
// too. A claim connection is admitted by the server's claim code and an
// http connection by nothing the edge holds. The pass outlives the control
// channel that caused it, as the connections do, and has directoryTimeout
// for all of them: past it the rest end unchecked.
func (r *Relay) revoke(serverID string) {
	r.mu.Lock()
	var conns []*relayConn
	for c := range r.byServer[serverID] {
		if c.kind == edgeproto.KindSSH {
			conns = append(conns, c)
		}
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.ctx, directoryTimeout)
	defer cancel()
	var unchecked int
	var first error
	for _, c := range conns {
		refusal, err := r.admitted(ctx, c)
		switch {
		case err != nil:
			c.cancel(errUnchecked)
			if unchecked++; first == nil {
				first = err
			}
		case refusal != nil:
			c.cancel(refusal)
		}
	}
	// A relay that is stopping ends its connections itself.
	if unchecked > 0 && r.ctx.Err() == nil {
		slog.Warn("relay: access of relayed connections not checked; closed them", "server", serverID, "connections", unchecked, "error", first)
	}
}

// revokeSoon runs revoke beside its caller. A server has one such pass at
// a time: asked for again while it runs, it runs once more when it ends,
// so reports cannot pile passes up.
func (r *Relay) revokeSoon(serverID string) {
	r.mu.Lock()
	if _, running := r.revoking[serverID]; running {
		r.revoking[serverID] = true
		r.mu.Unlock()
		return
	}
	r.revoking[serverID] = false
	r.mu.Unlock()
	go func() {
		for {
			r.revoke(serverID)
			r.mu.Lock()
			if !r.revoking[serverID] {
				delete(r.revoking, serverID)
				r.mu.Unlock()
				return
			}
			r.revoking[serverID] = false
			r.mu.Unlock()
		}
	}()
}

// admitted asks whether the edge would admit c's account to c's server
// now: refusal is why not, and err is set when it could not tell.
func (r *Relay) admitted(ctx context.Context, c *relayConn) (refusal, err error) {
	err = r.dir.Admitted(ctx, c.serverID, c.account)
	var ref edgeproto.Refusal
	if errors.As(err, &ref) {
		return ref, nil
	}
	return nil, err
}

// serverTurn puts one server's enrollments, leaves and owner removals in
// sequence: each decides the server's claim, from the claim it reads or
// removes to the registration it installs or ends, while it holds the
// turn. held has room for the one holder; users counts the holder and
// those waiting, so the last one out forgets the turn.
type serverTurn struct {
	held  chan struct{}
	users int
}

// turn waits until serverID's turn is free or ctx ends, takes the turn
// and returns its release, which may be called more than once.
func (r *Relay) turn(ctx context.Context, serverID string) (release func(), err error) {
	r.turnsMu.Lock()
	t := r.turns[serverID]
	if t == nil {
		t = &serverTurn{held: make(chan struct{}, 1)}
		r.turns[serverID] = t
	}
	t.users++
	r.turnsMu.Unlock()
	select {
	case t.held <- struct{}{}:
	default:
		if r.turnWait != nil {
			r.turnWait(serverID)
		}
		select {
		case t.held <- struct{}{}:
		case <-ctx.Done():
			r.leaveTurn(serverID, t)
			return nil, context.Cause(ctx)
		}
	}
	return sync.OnceFunc(func() {
		<-t.held
		r.leaveTurn(serverID, t)
	}), nil
}

func (r *Relay) leaveTurn(serverID string, t *serverTurn) {
	r.turnsMu.Lock()
	if t.users--; t.users == 0 {
		delete(r.turns, serverID)
	}
	r.turnsMu.Unlock()
}

// leave removes reg's server at the server's request. A registration that
// another enrollment replaced removes nothing: that enrollment already
// told the server its claim. A claimed server is removed only from a
// connection whose messages are signed.
func (r *Relay) leave(reg *registration) error {
	ctx, cancel := context.WithTimeout(r.ctx, directoryTimeout)
	defer cancel()
	release, err := r.turn(ctx, reg.id)
	if err != nil {
		return fmt.Errorf(edgeproto.CloseForgetFailed+"%s: %w", reg.id, err)
	}
	defer release()
	r.mu.Lock()
	current, claimed := r.servers[reg.id] == reg, reg.claimed
	refusal := unsignedLocked(reg)
	kept := claimed && refusal != ""
	if current && !kept {
		r.dropClaimsLocked(reg.id)
	}
	r.mu.Unlock()
	if !current {
		return errReplaced
	}
	if kept {
		return leaveRefused(reg.id, refusal)
	}
	r.CloseServer(reg.id)
	if !claimed {
		return errUnenrolled
	}
	if err := r.dir.Unenroll(ctx, reg.id); err != nil {
		return fmt.Errorf(edgeproto.CloseForgetFailed+"%s: %w", reg.id, err)
	}
	return errUnenrolled
}
