package edgeagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// errNoHTTP refuses an http open when Config.HTTP is nil.
var errNoHTTP = errors.New("this server does not serve MCP connectors")

// open answers one open: it verifies the grant, takes a connection slot,
// and attaches the data socket in the background. The grant must be of
// the open's kind, so a claim grant never opens a member connection and
// an ssh grant never presents a claim code. An http open carries no
// grant, and takes a slot of its own. Every open gets an open_result.
//
// An open that names a regional relay attaches there instead, and only
// when its pass verifies under the pinned edge key for that relay, this
// connection and the server side: the open itself is not signed. The
// connection is in a.relayed from here, before the answer, until it ends.
func (a *Agent) open(s *session, m edgeproto.Open) {
	var grant edgeproto.Grant
	var err error
	slots := a.slots
	if m.Kind == edgeproto.KindHTTP {
		slots = a.httpSlots
		if a.cfg.HTTP == nil {
			err = errNoHTTP
		}
	} else {
		now := time.Now()
		grant, err = edgeproto.VerifyGrant(s.edgeKey, m.Grant,
			edgeproto.GrantScope{Issuer: a.origin, ServerID: a.serverID, ConnID: m.ConnID, Kind: m.Kind}, now)
		if err == nil {
			err = a.firstUse(m.ConnID, now)
		}
		switch {
		case err != nil || m.RegionalRelay == "":
		case s.protocol < edgeproto.VersionRegionalRelay:
			err = fmt.Errorf("the open names a regional relay on a control connection at protocol %d", s.protocol)
		case strings.HasPrefix(m.RegionalRelay, "http://") && !strings.HasPrefix(a.origin, "http://"):
			err = fmt.Errorf("regional relay %s is not an https origin", m.RegionalRelay)
		default:
			_, err = edgeproto.VerifyRegionalPass(s.edgeKey, m.RegionalPass,
				edgeproto.RegionalPassScope{Relay: m.RegionalRelay, ConnID: m.ConnID, Side: edgeproto.SideServer}, now)
		}
	}
	if err != nil {
		slog.Warn("edge: refused relayed connection", "conn", m.ConnID, "kind", m.Kind, "client", m.ClientAddr, "error", err)
		a.reply(s, edgeproto.OpenResult{ConnID: m.ConnID, Error: replyText(err)})
		return
	}
	select {
	case slots <- struct{}{}:
	default:
		a.reply(s, edgeproto.OpenResult{ConnID: m.ConnID, Error: string(edgeproto.RefusalConnLimit)})
		return
	}
	a.mu.Lock()
	ctx := a.runCtx
	if m.RegionalRelay != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		a.relayed[m.ConnID] = cancel
	}
	a.mu.Unlock()
	opened := func() {}
	if a.cfg.SSH != nil {
		opened = a.cfg.SSH.EdgeConnOpening()
	}
	a.reply(s, edgeproto.OpenResult{ConnID: m.ConnID})
	go a.attach(ctx, s, m, grant, slots, opened)
}

func (a *Agent) reply(s *session, m edgeproto.Message) {
	if err := s.send(m); err != nil {
		slog.Warn("edge: reply", "error", err)
	}
}

// attach dials the data socket of one open, at the edge or at the
// regional relay the open names, and hands the connection to sshd, or for
// an http open to Config.HTTP. It holds the slot open took from slots
// until the connection closes; ending ctx closes it. A regional relay
// that cannot be attached at is left out of s's choice until its next
// measurement, and the edge told at once that this server has no relay.
// opened runs once the connection has failed, or SSH counts it
// (EdgeConnCounted) or returns without it, or an http one is handed on.
func (a *Agent) attach(ctx context.Context, s *session, m edgeproto.Open, grant edgeproto.Grant, slots chan struct{}, opened func()) {
	url, bearer := a.origin+edgeproto.DataPath(m.ConnID), m.Ticket
	if m.RegionalRelay != "" {
		url, bearer = m.RegionalRelay+edgeproto.RegionalConnPath(m.ConnID), m.RegionalPass
	}
	c, cancel, err := dial(ctx, url, http.Header{"Authorization": {"Bearer " + bearer}}, a.attachDeadline)
	if err != nil {
		opened()
		<-slots
		slog.Warn("edge: attach data socket", "conn", m.ConnID, "error", err)
		if m.RegionalRelay != "" && ctx.Err() == nil {
			if herr := s.excludeRegional(m.RegionalRelay, err); herr != nil {
				slog.Warn("edge: report no regional relay", "error", herr)
			}
		}
		a.relayedEnded(m, err)
		return
	}
	rc := &relayConn{
		Conn:     websocket.NetConn(ctx, c, websocket.MessageBinary),
		id:       m.ConnID,
		deviceID: grant.DeviceID,
		opened:   opened,
	}
	rc.release = func() {
		cancel()
		a.mu.Lock()
		delete(a.conns, rc)
		a.mu.Unlock()
		<-slots
		a.relayedEnded(m, nil)
	}
	a.mu.Lock()
	a.conns[rc] = struct{}{}
	a.mu.Unlock()
	if ctx.Err() != nil {
		// Run returned between the dial and the registration above, so
		// stop never saw this connection.
		opened()
		_ = rc.Close()
		return
	}
	slog.Debug("edge: relayed connection", "conn", m.ConnID, "kind", m.Kind, "client", m.ClientAddr,
		"provider", grant.Account.Provider, "subject", grant.Account.Subject, "device", grant.DeviceID)
	switch m.Kind {
	case edgeproto.KindHTTP:
		opened()
		a.serveHTTP(ctx, s, rc)
	case edgeproto.KindClaim:
		a.cfg.SSH.ServeEdgeClaim(ctx, rc, grant, a.claimAttempt(grant))
	default:
		a.cfg.SSH.ServeEdgeConn(ctx, rc, grant)
	}
	opened()
	_ = rc.Close()
}

// relayedEnded forgets the connection of m once it ended, when m named a
// regional relay, and reports the end to the edge, with err when the
// server could not attach it. A report that finds no control connection
// is not sent: the edge lists the connection in its next Carried, which
// the server answers.
func (a *Agent) relayedEnded(m edgeproto.Open, err error) {
	if m.RegionalRelay == "" {
		return
	}
	a.mu.Lock()
	a.relayed[m.ConnID]()
	delete(a.relayed, m.ConnID)
	live := a.live
	a.mu.Unlock()
	if live == nil || live.protocol < edgeproto.VersionRegionalRelay {
		return
	}
	closed := edgeproto.ConnClosed{ConnID: m.ConnID}
	if err != nil {
		closed.Error = replyText(err)
	}
	a.reply(live, closed)
}

// closeRelayed closes every connection attached at a regional relay.
func (a *Agent) closeRelayed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, cancel := range a.relayed {
		cancel()
	}
}

// carried applies the edge's list of the connections it holds for this
// server at regional relays: the server closes those it attached that the
// list lacks, reports as closed those listed that it does not hold, and
// keeps the rest past the end of the control connection before s.
func (a *Agent) carried(s *session, m edgeproto.Carried) error {
	a.mu.Lock()
	if a.grace != nil {
		a.grace.Stop()
		a.grace = nil
	}
	listed := map[string]bool{}
	var gone []string
	for _, c := range m.Conns {
		listed[c.ConnID] = true
		if a.relayed[c.ConnID] == nil {
			gone = append(gone, c.ConnID)
		}
	}
	for id, cancel := range a.relayed {
		if !listed[id] {
			cancel()
		}
	}
	a.mu.Unlock()
	for _, id := range gone {
		if err := s.send(edgeproto.ConnClosed{ConnID: id}); err != nil {
			return err
		}
	}
	return nil
}

// sessionEnded starts the grace of the connections attached at regional
// relays when a control connection ends: they close after carriedGrace
// unless a Carried from the edge arrives first. A grace already running
// is kept, so control connections that never bring a Carried do not
// extend it.
func (a *Agent) sessionEnded() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.grace != nil || len(a.relayed) == 0 {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(a.carriedGrace, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.graceEndedLocked(t)
	})
	a.grace = t
}

// graceEndedLocked closes the connections at regional relays when the
// grace timer t fires. The caller holds a.mu.
func (a *Agent) graceEndedLocked(t *time.Timer) {
	// A Carried that arrived as t fired ended this grace.
	if a.grace != t {
		return
	}
	a.grace = nil
	if len(a.relayed) == 0 {
		return
	}
	slog.Warn("edge: no list of carried connections from the edge; closing the connections at regional relays", "edge", a.origin, "after", a.carriedGrace)
	for _, cancel := range a.relayed {
		cancel()
	}
}

// revokeDevice closes the relayed connections of a device whose token the
// edge revoked. The device keeps its status on this server, so its direct
// connections are unaffected; `cloudfield device revoke` ends those.
func (a *Agent) revokeDevice(deviceID string) {
	a.mu.Lock()
	var hit []*relayConn
	for rc := range a.conns {
		if rc.deviceID == deviceID {
			hit = append(hit, rc)
		}
	}
	a.mu.Unlock()
	for _, rc := range hit {
		_ = rc.Close()
	}
	slog.Info("edge: device token revoked", "device", deviceID, "closed", len(hit))
}

// relayConn is one relayed connection. Its RemoteAddr is never the
// edge-asserted client address.
type relayConn struct {
	net.Conn
	id       string
	deviceID string
	release  func()
	opened   func()
	once     sync.Once
	logged   sync.Once
}

// Read logs the reason the edge gave for closing the connection, such as
// the device's token being revoked: sshd sees only a failed read.
func (rc *relayConn) Read(p []byte) (int, error) {
	n, err := rc.Conn.Read(p)
	if websocket.CloseStatus(err) != -1 {
		rc.logged.Do(func() { slog.Info("edge: the edge closed a relayed connection", "conn", rc.id, "error", err) })
	}
	return n, err
}

// EdgeConnCounted is for SSH to say it counts the connection as open.
func (rc *relayConn) EdgeConnCounted() { rc.opened() }

func (rc *relayConn) Close() error {
	err := rc.Conn.Close()
	rc.once.Do(rc.release)
	return err
}

// replyText turns err into text the wire accepts in an error field:
// printable and at most 1024 bytes.
func replyText(err error) string {
	var b []rune
	n := 0
	for _, r := range err.Error() {
		if unicode.IsControl(r) {
			r = ' '
		}
		if n += len(string(r)); n > 1024 {
			break
		}
		b = append(b, r)
	}
	return string(b)
}
