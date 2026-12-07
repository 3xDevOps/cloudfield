package edgetest

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/3xDevOps/cloudfield/internal/cli"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// evilRelay is a regional relay the edge lists and an attacker runs. It
// answers its info as a relay of the edge does and takes either side of
// any connection, whatever pass it brings, keeping the pass. It pairs the
// two sides of a connection as an honest relay would until a test sets
// intercept: from then on it hands every side to the test, which wires
// them as it likes. While holding is set, a pair whose server side ended
// keeps its client side open.
type evilRelay struct {
	origin    string
	intercept atomic.Bool
	holding   atomic.Bool
	sides     chan evilSide
	// seen holds the intercepted sides find read and did not return.
	seen []evilSide

	mu      sync.Mutex
	waiting map[string]evilSide
}

// evilSide is one side of a connection at an evilRelay, with the pass it
// presented.
type evilSide struct {
	connID, side, pass string
	conn               net.Conn
}

func (h *harness) newEvilRelay() *evilRelay {
	h.t.Helper()
	e := &evilRelay{sides: make(chan evilSide, 16), waiting: map[string]evilSide{}}
	fingerprint := edgeproto.EdgeKeyFingerprint(h.edgeKey().Public().(ed25519.PublicKey))
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == edgeproto.PathRegionalInfo {
			_ = json.NewEncoder(w).Encode(edgeproto.RegionalInfo{Origin: e.origin, Fingerprint: fingerprint, Time: time.Now()})
			return
		}
		var side evilSide
		side.pass, _ = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		payload, _, _ := strings.Cut(side.pass, ".")
		raw, _ := base64.RawURLEncoding.DecodeString(payload)
		var p edgeproto.RegionalPass
		_ = json.Unmarshal(raw, &p)
		side.connID, side.side = p.ConnID, p.Side
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		side.conn = closeConn{Conn: websocket.NetConn(ctx, ws, websocket.MessageBinary), cancel: cancel}
		e.take(side)
		<-ctx.Done()
	}))
	e.origin = "http://" + srv.Listener.Addr().String()
	srv.Start()
	h.t.Cleanup(srv.Close)
	return e
}

// take hands side to the test when it intercepts, and otherwise pairs it
// with the other side of its connection.
func (e *evilRelay) take(side evilSide) {
	if e.intercept.Load() {
		e.sides <- side
		return
	}
	e.mu.Lock()
	other, ok := e.waiting[side.connID]
	if ok {
		delete(e.waiting, side.connID)
	} else {
		e.waiting[side.connID] = side
	}
	e.mu.Unlock()
	if !ok {
		return
	}
	client, server := side, other
	if side.side == edgeproto.SideServer {
		client, server = other, side
	}
	go e.wire(client.conn, server.conn)
}

// wire copies between a client side and a server side. When the server
// side ends it closes the client side, unless the relay is holding.
func (e *evilRelay) wire(client, server net.Conn) {
	go func() {
		_, _ = io.Copy(server, client)
		_ = server.Close()
	}()
	_, _ = io.Copy(client, server)
	if !e.holding.Load() {
		_ = client.Close()
	}
}

// find is the side of side the relay intercepted for connID, or for any
// connection when connID is empty.
func (e *evilRelay) find(t *testing.T, connID, side string) evilSide {
	t.Helper()
	timeout := time.After(waitTimeout)
	for {
		for i, s := range e.seen {
			if s.side == side && (connID == "" || s.connID == connID) {
				e.seen = append(e.seen[:i], e.seen[i+1:]...)
				return s
			}
		}
		select {
		case s := <-e.sides:
			t.Cleanup(func() { _ = s.conn.Close() })
			e.seen = append(e.seen, s)
		case <-timeout:
			t.Fatalf("no %s side of connection %q reached the relay", side, connID)
		}
	}
}

// evil is a harness whose edge lists an evilRelay, which servers choose,
// and an honest relay on a path too slow to be chosen.
func evil(t *testing.T) (*harness, *evilRelay, *regionalRelay) {
	t.Helper()
	h := newHarness(t)
	e := h.newEvilRelay()
	h.regionals = []string{e.origin}
	good := h.listRegionals(1)[0]
	good.delay.Store(int64(700 * time.Millisecond))
	return h, e, good
}

// TestMaliciousRelayCrossWires has the relay connect a client to the
// server side of another connection: one the edge opened for another
// member's device on the same server, then one to another server. The
// client's SSH ends at the device key the grant names or at the host key
// it pins, and neither server gains a member, an identity or a device.
func TestMaliciousRelayCrossWires(t *testing.T) {
	t.Parallel()
	h, e, _ := evil(t)
	s1, s2 := h.serverAt(e.origin, edgeproto.PolicyAccount, 1), h.serverAt(e.origin, edgeproto.PolicyAccount, 2)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	h.claimServer(al, s1)
	h.claimServer(al, s2)
	h.join(h.control(al, s1), bo, s1, "collaborator")
	before1, before2 := s1.snapshot(t), s2.snapshot(t)
	e.intercept.Store(true)

	for _, tt := range []struct {
		name   string
		client *client
		server *serverNode
	}{
		{"another member's connection to the same server", bo, s1},
		{"a connection to another server", al, s2},
	} {
		status, _, pass := h.route(tt.client, tt.server)
		connID, ok := edgeproto.RegionalPassConn(pass)
		if status != http.StatusOK || !ok {
			t.Fatalf("%s: the edge answered %d", tt.name, status)
		}
		other := e.find(t, connID, edgeproto.SideServer)
		dialed := make(chan error, 1)
		go func() {
			sc, err := h.dial(al, h.link(s1))
			if err == nil {
				_ = sc.Close()
			}
			dialed <- err
		}()
		client := e.find(t, "", edgeproto.SideClient)
		// The server side of alice's own connection gets no client.
		e.find(t, client.connID, edgeproto.SideServer)
		go e.wire(client.conn, other.conn)
		if err := <-dialed; err == nil {
			t.Fatalf("%s: alice's SSH connected over it", tt.name)
		} else {
			t.Logf("%s: %v", tt.name, err)
		}
	}
	if after := s1.snapshot(t); !reflect.DeepEqual(after, before1) {
		t.Fatalf("server 1 changed: %+v, was %+v", after, before1)
	}
	if after := s2.snapshot(t); !reflect.DeepEqual(after, before2) {
		t.Fatalf("server 2 changed: %+v, was %+v", after, before2)
	}
}

// TestMaliciousRelayHoldsSockets signs a device out at the edge while a
// relay that keeps client sockets open carries its connection. The edge
// has the server close its side and forgets the connection; the client's
// socket stays open at the relay and reaches nothing.
func TestMaliciousRelayHoldsSockets(t *testing.T) {
	t.Parallel()
	h, e, _ := evil(t)
	e.holding.Store(true)
	s := h.serverAt(e.origin, edgeproto.PolicyAccount, 1)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	h.claimServer(al, s)
	h.join(h.control(al, s), bo, s, "collaborator")
	sc := h.mustDial(bo, s)
	alive(t, "bob through the relay", sc)
	if n := h.regional(e.origin).Connections; n == 0 {
		t.Fatal("the edge holds no connection at the relay")
	}

	from := h.proxy.mark()
	if _, err := bo.edge.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.proxy.await(t, "the edge closing the connection at the server", from, func(e logEntry) bool {
		_, ok := e.msg.(edgeproto.CloseConn)
		return ok && e.fromEdge && e.serverID == s.id
	})
	// Alice's control channel is all the edge still holds there.
	h.carriedBy(e.origin, 1)
	eventually(t, "the server leaving the revoked device's connection", func() error {
		answered := make(chan error, 1)
		go func() {
			_, _, err := sc.SendRequest("keepalive@openssh.com", true, nil)
			answered <- err
		}()
		select {
		case err := <-answered:
			if err == nil {
				return errors.New("the server still answers on it")
			}
		case <-time.After(500 * time.Millisecond):
		}
		return nil
	})
	if _, err := h.dial(bo, h.link(s)); err == nil {
		t.Fatal("the signed-out device connected again")
	}
}

// TestRegionalPassesAreRefusedElsewhere has a relay offer the two passes
// of a connection it was handed, the client side's and the server side's,
// everywhere else: the edge's other relay refuses them as naming another
// relay, and the edge takes them neither as a device token nor as the
// ticket of a data socket.
func TestRegionalPassesAreRefusedElsewhere(t *testing.T) {
	t.Parallel()
	h, e, good := evil(t)
	s := h.serverAt(e.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	e.intercept.Store(true)
	status, origin, clientPass := h.route(al, s)
	if status != http.StatusOK || origin != e.origin || clientPass == "" {
		t.Fatalf("the edge answered %d naming %q", status, origin)
	}
	server := e.find(t, "", edgeproto.SideServer)

	for side, pass := range map[string]string{edgeproto.SideClient: clientPass, edgeproto.SideServer: server.pass} {
		for _, tt := range []struct {
			url    string
			status int
			want   string
		}{
			{good.origin + edgeproto.RegionalConnPath(server.connID), http.StatusForbidden, "it names the relay " + e.origin},
			{h.relayURL + edgeproto.ConnectPath(s.id), http.StatusUnauthorized, string(edgeproto.RefusalTokenRevoked)},
			{h.relayURL + edgeproto.DataPath(server.connID), http.StatusUnauthorized, "data socket needs its ticket"},
		} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tt.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+pass)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tt.status || !strings.Contains(string(body), tt.want) {
				t.Errorf("the %s pass at %s: %d %s, want %d %q", side, tt.url, resp.StatusCode, body, tt.status, tt.want)
			}
		}
	}
	if m := good.relay.Metrics(); m.Splices != 0 || m.Waiting != 0 || m.Refusals["pass refused"] != 2 {
		t.Fatalf("the other relay: %+v", m)
	}
}

// TestReplayedPassFindsNoServer uses a client side's pass at its relay,
// ends the connection, and presents the pass again while it is still
// valid: the relay waits for a server side that never comes, because the
// server attaches only for an open from the edge, and answers 504.
func TestReplayedPassFindsNoServer(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	res, err := h.claim(al, s.claimCode(t, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Conn.Close()
	status, origin, pass := h.route(al, s)
	connID, ok := edgeproto.RegionalPassConn(pass)
	if status != http.StatusOK || origin != g.origin || !ok {
		t.Fatalf("the edge answered %d naming %q", status, origin)
	}
	dial := func() (*websocket.Conn, *http.Response, error) {
		ctx, cancel := context.WithTimeout(t.Context(), waitTimeout)
		defer cancel()
		return websocket.Dial(ctx, origin+edgeproto.RegionalConnPath(connID), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + pass}}})
	}
	ws, _, err := dial()
	if err != nil {
		t.Fatalf("the pass at its relay: %v", err)
	}
	h.carriedBy(g.origin, 1)
	_ = ws.Close(websocket.StatusNormalClosure, "")
	h.carriedBy(g.origin, 0)

	_, resp, err := dial()
	if err == nil || resp == nil || resp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("the pass again: %v %+v, want 504", err, resp)
	}
	if n := h.regional(g.origin).Connections; n != 0 {
		t.Fatalf("the edge holds %d connections after the replay", n)
	}
}

// TestRegionalRelayWithOriginPairs runs an edge with two address pairs
// and a regional relay. A server enrolled at the second pair's relay
// origin is reached through the regional relay by a client signed in at
// either pair: the passes name the regional relay, whichever origin the
// client and the server use for the edge.
func TestRegionalRelayWithOriginPairs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	relayA := h.relayURL
	alA := h.login(alice)[0]
	h.pairB = true
	g := h.listRegionals(1)[0]
	h.signinURL, h.relayURL = h.signinB, h.relayB
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	alB := h.login(alice)[0]
	h.claimServer(alB, s)
	alive(t, "through the pair the server enrolled at", h.dialThrough(alB, s, g))

	before := g.relay.Metrics().Splices
	sc, err := h.dial(alA, cli.Config{ServerID: s.id, EdgeURL: relayA})
	if err != nil {
		t.Fatalf("through the other pair: %v", err)
	}
	t.Cleanup(func() { _ = sc.Close() })
	alive(t, "through the other pair", sc)
	if got := g.relay.Metrics().Splices; got != before+1 {
		t.Fatalf("the relay carries %d connections, %d before the dial through the other pair", got, before)
	}
}

// TestMCPWithRegionalRelays sends a connector request to a server that
// chose a regional relay: the edge forwards it over an http connection of
// its own, and the relay sees nothing of it.
func TestMCPWithRegionalRelays(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.newMCPServer(edgeproto.PolicyAccount, newStubConnector())
	h.chosen(s, g.origin, 1)
	h.claimServer(h.login(alice)[0], s)

	from := h.proxy.mark()
	resp, body := mcpRequest(t, http.MethodPost, h.relayURL+edgeproto.MCPPath(s.id), nil, strings.NewReader(`{"jsonrpc":"2.0"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connector request: %s %q", resp.Status, body)
	}
	open := h.proxy.await(t, "the http open", from, func(e logEntry) bool {
		o, ok := e.msg.(edgeproto.Open)
		return ok && e.serverID == s.id && o.Kind == edgeproto.KindHTTP
	}).msg.(edgeproto.Open)
	if open.RegionalRelay != "" || open.RegionalPass != "" {
		t.Fatalf("the http open names a regional relay: %+v", open)
	}
	if m := g.relay.Metrics(); m.Splices != 0 || m.BytesRelayed != 0 || len(m.Refusals) != 0 {
		t.Fatalf("the relay saw the connector request: %+v", m)
	}
}
