package edgeagent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/edge/regional"
	"github.com/coder/websocket"
)

// newRegional starts a regional relay of edge and returns it with its
// origin. While down, when set, reports true, the relay answers every
// request 503, as while it restarts.
func newRegional(t *testing.T, edge *fakeEdge, down func() bool) (*regional.Relay, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	r := regional.New(regional.Config{Origin: origin, EdgeKeys: []ed25519.PublicKey{edge.pub}})
	relayed := r.Handler()
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if down != nil && down() {
			http.Error(w, `{"error":"the relay is restarting"}`, http.StatusServiceUnavailable)
			return
		}
		relayed.ServeHTTP(w, req)
	})
	srv.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.Shutdown(ctx)
		srv.Close()
	})
	return r, origin
}

// pass signs a pass of side for connID at relay with key.
func pass(t *testing.T, key ed25519.PrivateKey, relay, connID, side string) string {
	t.Helper()
	now := time.Now()
	signed, err := edgeproto.SignRegionalPass(key, edgeproto.RegionalPass{Relay: relay, ConnID: connID, Side: side,
		IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// openAt sends an ssh open for a new connection that names relay, with
// the server side's pass, and returns the connection id.
func (e *fakeEdge) openAt(t *testing.T, ec *edgeControl, a *Agent, relay string) string {
	t.Helper()
	connID := edgeproto.NewConnID()
	ec.send(edgeproto.Open{ConnID: connID, Ticket: edgeproto.NewToken(), Kind: edgeproto.KindSSH, Grant: e.grant(t, sshGrant(t, a, connID)),
		RegionalRelay: relay, RegionalPass: pass(t, e.priv, relay, connID, edgeproto.SideServer)})
	return connID
}

// relayed has the server attach a new connection at relay, attaches the
// client side there and returns the connection id and the client's
// socket, which the server's sshd echoes.
func (e *fakeEdge) relayed(t *testing.T, ec *edgeControl, a *Agent, relay string) (string, *websocket.Conn) {
	t.Helper()
	connID := e.openAt(t, ec, a, relay)
	if r := expect[edgeproto.OpenResult](t, ec); r.ConnID != connID || r.Error != "" {
		t.Fatalf("open result %+v, want success", r)
	}
	c, _, err := websocket.Dial(t.Context(), relay+edgeproto.RegionalConnPath(connID), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + pass(t, e.priv, relay, connID, edgeproto.SideClient)}}})
	if err != nil {
		t.Fatalf("client side at the relay: %v", err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	echo(t, c)
	return connID, c
}

// wantClosed waits for the relay to close the client side c, as it does
// when the server closes its side.
func wantClosed(t *testing.T, what string, c *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitFor)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("%s: connection still open: %v", what, err)
	}
}

// closedConns reads ConnClosed messages until it has one for each of ids.
func closedConns(t *testing.T, ec *edgeControl, ids ...string) {
	t.Helper()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for len(want) > 0 {
		m := expect[edgeproto.ConnClosed](t, ec)
		if !want[m.ConnID] || m.Error != "" {
			t.Fatalf("server reported %+v closed, want one of %v", m, want)
		}
		delete(want, m.ConnID)
	}
}

// TestOpenNamingARelayAttachesThere sends an open that names a regional
// relay: the server attaches there with its pass, not at the edge, the
// client reaches sshd through the relay, and the server reports the end.
func TestOpenNamingARelayAttachesThere(t *testing.T) {
	edge, sshd, a, ec := enrolled(t)
	r, origin := newRegional(t, edge, nil)
	connID, c := edge.relayed(t, ec, a, origin)
	if got := <-sshd.served; got.ConnID != connID {
		t.Fatalf("sshd got grant %+v", got)
	}
	select {
	case <-edge.data:
		t.Fatal("the server attached at the edge too")
	default:
	}
	for deadline := time.Now().Add(waitFor); ; time.Sleep(10 * time.Millisecond) {
		m := r.Metrics()
		if m.Splices != 1 {
			t.Fatalf("relay metrics %+v", m)
		}
		if m.BytesRelayed > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay metrics %+v after %s", m, waitFor)
		}
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	closedConns(t, ec, connID)
}

// TestOpenNamingARelayNeedsItsPass refuses an open whose pass does not
// verify under the pinned edge key for the relay it names, its
// connection and the server side, or that arrives on a control connection
// below VersionRegionalRelay: the server dials nothing.
func TestOpenNamingARelayNeedsItsPass(t *testing.T) {
	_, forger, _ := ed25519.GenerateKey(rand.Reader)
	type signer func(t *testing.T, e *fakeEdge, a *Agent, relay, connID string) string
	for name, tc := range map[string]struct {
		version int
		pass    signer
		want    error
	}{
		"another key": {pass: func(t *testing.T, _ *fakeEdge, _ *Agent, relay, connID string) string {
			return pass(t, forger, relay, connID, edgeproto.SideServer)
		}, want: edgeproto.ErrGrantSignature},
		"another relay": {pass: func(t *testing.T, e *fakeEdge, _ *Agent, _, connID string) string {
			return pass(t, e.priv, "https://relay.example.test", connID, edgeproto.SideServer)
		}, want: edgeproto.ErrPassScope},
		"another connection": {pass: func(t *testing.T, e *fakeEdge, _ *Agent, relay, _ string) string {
			return pass(t, e.priv, relay, edgeproto.NewConnID(), edgeproto.SideServer)
		}, want: edgeproto.ErrPassScope},
		"the client side": {pass: func(t *testing.T, e *fakeEdge, _ *Agent, relay, connID string) string {
			return pass(t, e.priv, relay, connID, edgeproto.SideClient)
		}, want: edgeproto.ErrPassScope},
		"a grant": {pass: func(t *testing.T, e *fakeEdge, a *Agent, _, connID string) string {
			return e.grant(t, sshGrant(t, a, connID))
		}, want: edgeproto.ErrGrantSignature},
		"a control connection below the version": {version: edgeproto.VersionRegionalRelay - 1, pass: func(t *testing.T, e *fakeEdge, _ *Agent, relay, connID string) string {
			return pass(t, e.priv, relay, connID, edgeproto.SideServer)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			edge := newFakeEdge(t)
			edge.version = tc.version
			sshd := newFakeSSH()
			a := newAgent(t, edge.srv.URL, t.TempDir(), sshd)
			run(t, a)
			ec := edge.nextControl(t)
			r, origin := newRegional(t, edge, nil)
			connID := edgeproto.NewConnID()
			ec.send(edgeproto.Open{ConnID: connID, Ticket: edgeproto.NewToken(), Kind: edgeproto.KindSSH, Grant: edge.grant(t, sshGrant(t, a, connID)),
				RegionalRelay: origin, RegionalPass: tc.pass(t, edge, a, origin, connID)})
			res := expect[edgeproto.OpenResult](t, ec)
			want := "names a regional relay on a control connection at protocol"
			if tc.want != nil {
				want = tc.want.Error()
			}
			if res.ConnID != connID || !strings.Contains(res.Error, want) {
				t.Fatalf("open result %+v, want a refusal with %q", res, want)
			}
			time.Sleep(100 * time.Millisecond)
			if m := r.Metrics(); m.Waiting != 0 || len(m.Refusals) != 0 || len(sshd.served) != 0 {
				t.Fatalf("the server dialed the relay after refusing: %+v", m)
			}
		})
	}
}

// TestHTTPRelayRefusedUnderAnHTTPSEdge sends a server of an https edge an
// open that names an http regional relay with a valid pass: refused, so
// an https edge never has the server send a pass in plain HTTP.
func TestHTTPRelayRefusedUnderAnHTTPSEdge(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	answers := make(chan edgeproto.Message, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow() //nolint:errcheck // test edge
		_, data, err := c.Read(r.Context())
		if err != nil {
			return
		}
		m, _ := edgeproto.DecodeControl(data)
		answers <- m
	}))
	defer srv.Close()
	c, _, err := websocket.Dial(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow() //nolint:errcheck // test server

	a := newAgent(t, "https://edge.example.test", t.TempDir(), newFakeSSH())
	connID := edgeproto.NewConnID()
	grant, err := edgeproto.SignGrant(key, sshGrant(t, a, connID))
	if err != nil {
		t.Fatal(err)
	}
	const relay = "http://127.0.0.1:1"
	a.open(&session{c: c, edgeKey: key.Public().(ed25519.PublicKey), protocol: edgeproto.Version},
		edgeproto.Open{ConnID: connID, Ticket: edgeproto.NewToken(), Kind: edgeproto.KindSSH, Grant: grant,
			RegionalRelay: relay, RegionalPass: pass(t, key, relay, connID, edgeproto.SideServer)})
	if res, ok := (<-answers).(edgeproto.OpenResult); !ok || !strings.Contains(res.Error, "is not an https origin") {
		t.Fatalf("open result %+v", res)
	}
}

// TestCarriedReconciles drops the control connection of a server that
// holds two connections at a regional relay: both stay open, and the grace
// starts. The edge's Carried on the next control connection lists one of
// them and one the server does not hold: the server ends the grace, closes
// the one not listed, reports both that one and the unknown one closed,
// and keeps the listed one.
func TestCarriedReconciles(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	run(t, a)
	ec := edge.nextControl(t)
	_, origin := newRegional(t, edge, nil)
	kept, keptConn := edge.relayed(t, ec, a, origin)
	dropped, droppedConn := edge.relayed(t, ec, a, origin)
	grace := func() *time.Timer {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.grace
	}

	_ = ec.c.CloseNow()
	ec = edge.nextControl(t)
	if grace() == nil {
		t.Fatal("no grace started when the control connection ended")
	}
	echo(t, keptConn)
	echo(t, droppedConn)
	unknown := edgeproto.NewConnID()
	ec.send(edgeproto.Carried{Conns: []edgeproto.CarriedConn{{ConnID: kept}, {ConnID: unknown}}})
	wantClosed(t, "a connection the edge does not list", droppedConn)
	closedConns(t, ec, dropped, unknown)
	if grace() != nil {
		t.Fatal("the grace still runs after the edge's Carried")
	}
	echo(t, keptConn)
}

// TestCarriedEndsAGraceThatFired has the edge's Carried arrive when the
// grace timer has fired and its callback has not run yet: the test runs
// the callback itself after the Carried, on a timer that does not fire.
// The connection Carried lists stays open.
func TestCarriedEndsAGraceThatFired(t *testing.T) {
	a := newAgent(t, "https://edge.example.test", t.TempDir(), newFakeSSH())
	a.carriedGrace = time.Hour
	connID := edgeproto.NewConnID()
	ctx, cancel := context.WithCancel(t.Context())
	a.mu.Lock()
	a.relayed[connID] = cancel
	a.mu.Unlock()
	a.sessionEnded()
	a.mu.Lock()
	fired := a.grace
	fired.Stop()
	a.mu.Unlock()

	if err := a.carried(nil, edgeproto.Carried{Conns: []edgeproto.CarriedConn{{ConnID: connID}}}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.graceEndedLocked(fired)
	a.mu.Unlock()
	if ctx.Err() != nil {
		t.Fatal("the grace closed a connection the edge listed")
	}
}

// TestRelayedConnectionsCloseWithoutCarried drops the control connection
// of a server that holds a connection at a regional relay, and enrolls it
// again at an edge that sends no Carried: the server closes the
// connection once the grace is over, counted from the first drop, and
// answers a later Carried that lists it with its end.
func TestRelayedConnectionsCloseWithoutCarried(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.carriedGrace = 600 * time.Millisecond
	run(t, a)
	ec := edge.nextControl(t)
	_, origin := newRegional(t, edge, nil)
	connID, c := edge.relayed(t, ec, a, origin)

	start := time.Now()
	_ = ec.c.CloseNow()
	ec = edge.nextControl(t)
	// With the drops half a grace apart at least, a grace counted from the
	// second ends well after one counted from the first.
	time.Sleep(a.carriedGrace / 2)
	second := time.Now()
	_ = ec.c.CloseNow()
	wantClosed(t, "a connection no Carried kept", c)
	if first, last := time.Since(start), time.Since(second); first < a.carriedGrace || last >= a.carriedGrace {
		t.Fatalf("closed %s after the first control connection ended and %s after the second, want %s after the first",
			first, last, a.carriedGrace)
	}
	ec = edge.nextControl(t)
	ec.send(edgeproto.Carried{Conns: []edgeproto.CarriedConn{{ConnID: connID}}})
	closedConns(t, ec, connID)
}

// TestRelayedConnectionsEndWithTheirCause closes connections at a
// regional relay by each message that does: CloseConn closes the one it
// names and leaves the other, Unenroll closes all, and so does enrolling
// at an edge below VersionRegionalRelay, at once.
func TestRelayedConnectionsEndWithTheirCause(t *testing.T) {
	edge := newFakeEdge(t)
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	run(t, a)
	ec := edge.nextControl(t)
	_, origin := newRegional(t, edge, nil)

	first, firstConn := edge.relayed(t, ec, a, origin)
	_, secondConn := edge.relayed(t, ec, a, origin)
	ec.send(edgeproto.CloseConn{ConnID: edgeproto.NewConnID()})
	ec.send(edgeproto.CloseConn{ConnID: first})
	wantClosed(t, "the connection CloseConn names", firstConn)
	closedConns(t, ec, first)
	echo(t, secondConn)

	edge.mu.Lock()
	edge.version = edgeproto.VersionRegionalRelay - 1
	edge.mu.Unlock()
	_ = ec.c.CloseNow()
	ec = edge.nextControl(t)
	wantClosed(t, "a connection under an edge below the version", secondConn)

	edge.mu.Lock()
	edge.version = 0
	edge.mu.Unlock()
	_ = ec.c.CloseNow()
	ec = edge.nextControl(t)
	_, thirdConn := edge.relayed(t, ec, a, origin)
	ec.send(edgeproto.Unenroll{})
	wantClosed(t, "a connection of a server the owner removed", thirdConn)
}

// awaitHome reads the server's Home messages until one names relay.
func awaitHome(t *testing.T, ec *edgeControl, relay string) {
	t.Helper()
	for deadline := time.Now().Add(waitFor); ; {
		if expect[edgeproto.Home](t, ec).RegionalRelay == relay {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server reported no regional relay %s within %s", relay, waitFor)
		}
	}
}

// TestServerReturnsToARestartedRelay has the regional relay a server chose
// answer every request 503, as while it restarts, when the edge sends the
// server a connection there: the attach fails. Once the relay answers
// again, the server's next measurement chooses it and reports it, and the
// next connection attaches there, on the same control connection.
func TestServerReturnsToARestartedRelay(t *testing.T) {
	edge := newFakeEdge(t)
	edge.infoDelay = 300 * time.Millisecond
	var restarting atomic.Bool
	_, origin := newRegional(t, edge, restarting.Load)
	edge.regionalRelays = []string{origin}
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.homeInterval = 100 * time.Millisecond
	run(t, a)
	ec := edge.nextControl(t)
	awaitHome(t, ec, origin)

	restarting.Store(true)
	connID := edge.openAt(t, ec, a, origin)
	if closed := expect[edgeproto.ConnClosed](t, ec); closed.ConnID != connID || !strings.Contains(closed.Error, "the relay is restarting") {
		t.Fatalf("server reported %+v", closed)
	}
	restarting.Store(false)
	awaitHome(t, ec, origin)
	waitStatus(t, a.state, func(st Status) bool {
		return st.Regional != nil && st.Regional.Relay == origin && st.Regional.Times[1].Error == ""
	})
	edge.relayed(t, ec, a, origin)
	if n := len(edge.controls); n != 0 {
		t.Fatalf("the server enrolled %d more times", n)
	}
}

// TestFailedAttachLeavesTheRelayOutUntilTheNextMeasurement names, in
// opens, the regional relay a server chose, which answers its info and
// refuses connections, as behind a network that passes plain requests
// only. The server reports each connection closed with the error and no
// regional relay at once, and shows the failure in its status. Its next
// measurement measures the relay again, which answers fastest, so the
// server reports it until the next failed attach leaves it out again.
func TestFailedAttachLeavesTheRelayOutUntilTheNextMeasurement(t *testing.T) {
	edge := newFakeEdge(t)
	edge.infoDelay = 300 * time.Millisecond
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != edgeproto.PathRegionalInfo {
			http.Error(w, `{"error":"no connections here"}`, http.StatusServiceUnavailable)
			return
		}
		regionalInfo(w, r, edge.pub, nil)
	}))
	defer relay.Close()
	edge.regionalRelays = []string{relay.URL}
	a := newAgent(t, edge.srv.URL, t.TempDir(), newFakeSSH())
	a.homeInterval = 100 * time.Millisecond
	run(t, a)
	ec := edge.nextControl(t)
	awaitHome(t, ec, relay.URL)

	attachFails := func() {
		t.Helper()
		connID := edge.openAt(t, ec, a, relay.URL)
		if r := expect[edgeproto.OpenResult](t, ec); r.Error != "" {
			t.Fatalf("open result %+v", r)
		}
		var home *edgeproto.Home
		for {
			m := expect[edgeproto.Message](t, ec)
			if h, ok := m.(edgeproto.Home); ok {
				home = &h
			}
			if closed, ok := m.(edgeproto.ConnClosed); ok {
				if closed.ConnID != connID || !strings.Contains(closed.Error, "503 Service Unavailable: no connections here") {
					t.Fatalf("server reported %+v", closed)
				}
				break
			}
		}
		if home == nil || home.RegionalRelay != "" {
			t.Fatalf("before the report, the server's last choice was %+v, want none", home)
		}
		st := waitStatus(t, a.state, func(st Status) bool {
			return st.Regional != nil && len(st.Regional.Times) == 2 && strings.HasPrefix(st.Regional.Times[1].Error, "no connection could be attached there: dial ")
		})
		if st.Regional.Relay != "" || st.Regional.Times[0].Origin != edge.origin || st.Regional.Times[1].Origin != relay.URL {
			t.Fatalf("status after the failed attach: %+v", st.Regional)
		}
	}
	attachFails()
	// An open the edge sent before it learned of the failure fails too.
	edge.openAt(t, ec, a, relay.URL)
	expect[edgeproto.ConnClosed](t, ec)

	awaitHome(t, ec, relay.URL)
	if st := waitStatus(t, a.state, func(st Status) bool { return st.Regional != nil && st.Regional.Relay == relay.URL }); st.Regional.Times[1].Error != "" {
		t.Fatalf("status after the next measurement: %+v", st.Regional)
	}
	attachFails()
	if len(a.slots) != 0 {
		t.Fatalf("%d connection slots held after the failed attaches", len(a.slots))
	}
}
