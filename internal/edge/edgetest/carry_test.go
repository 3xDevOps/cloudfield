package edgetest

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// carrying is a harness whose edge lists a regional relay that servers
// choose over the edge.
func carrying(t *testing.T) (*harness, *regionalRelay) {
	t.Helper()
	h := newHarness(t)
	return h, h.listRegionals(1)[0]
}

// serverAt starts a server under policy and waits until it chose the
// regional relay at origin and the edge counts servers servers there.
func (h *harness) serverAt(origin string, policy edgeproto.AccessPolicy, servers int) *serverNode {
	h.t.Helper()
	s := h.newServer(policy)
	h.chosen(s, origin, servers)
	return s
}

// chosen waits until s chose the regional relay at origin and the edge
// counts servers servers there.
func (h *harness) chosen(s *serverNode, origin string, servers int) {
	h.t.Helper()
	waitRegional(h.t, s, "server "+s.id+" choosing "+origin, chose(origin))
	eventually(h.t, "the edge holding the server's choice", func() error {
		if got := h.regional(origin).Servers; got != servers {
			return fmt.Errorf("%d servers at %s, want %d", got, origin, servers)
		}
		return nil
	})
}

// regional is the regional relay at origin as the edge sees it.
func (h *harness) regional(origin string) relay.Regional {
	for _, r := range h.relay().Metrics().Regionals {
		if r.Origin == origin {
			return r
		}
	}
	h.t.Fatalf("the edge does not list %s", origin)
	return relay.Regional{}
}

// carriedBy waits until the edge holds n connections at the regional
// relay at origin.
func (h *harness) carriedBy(origin string, n int) {
	h.t.Helper()
	eventually(h.t, fmt.Sprintf("the edge holding %d connections at %s", n, origin), func() error {
		if got := h.regional(origin).Connections; got != n {
			return fmt.Errorf("%d", got)
		}
		return nil
	})
}

// dialThrough connects c to s with the real client and fails unless g
// paired the connection's two sides.
func (h *harness) dialThrough(c *client, s *serverNode, g *regionalRelay) *ssh.Client {
	h.t.Helper()
	before := g.relay.Metrics().Splices
	sc := h.mustDial(c, s)
	if got := g.relay.Metrics().Splices; got != before+1 {
		h.t.Fatalf("%s to server %s: %s carries %d connections, %d before the dial", c.user.Login, s.id, g.origin, got, before)
	}
	return sc
}

// alive fails unless the server answers a request on sc.
func alive(t *testing.T, what string, sc *ssh.Client) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, _, err := sc.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: the connection is closed: %v", what, err)
		}
	case <-time.After(waitTimeout):
		t.Fatalf("%s: no answer on the connection", what)
	}
}

// token is c's device token for the harness's edge.
func (h *harness) token(c *client) string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.dir, edgeclient.TokensFile))
	if err != nil {
		h.t.Fatal(err)
	}
	var f struct {
		Edges map[string]struct {
			Token string `json:"token"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(data, &f); err != nil || f.Edges[h.relayURL].Token == "" {
		h.t.Fatalf("device token of %s for %s: %v", c.user.Login, h.relayURL, err)
	}
	return f.Edges[h.relayURL].Token
}

// route asks the edge for a connection of c to s the way a client that
// follows it to a regional relay does, and dials nothing: the answer's
// status, and for a route the relay it names and the client side's pass.
func (h *harness) route(c *client, s *serverNode) (status int, relayOrigin, pass string) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), http.MethodGet, h.relayURL+edgeproto.ConnectPath(s.id), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.token(c))
	req.Header.Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
	req.Header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header.Get(edgeproto.HeaderRegionalRelay), resp.Header.Get(edgeproto.HeaderRegionalPass)
}

// TestSSHThroughARegionalRelay connects a client to a server that chose
// a regional relay. The relay carries the SSH stream: its byte counter
// moves and the edge's does not, the edge holds the connection and counts
// the hand-off, and its month's egress grows by what the relay carried.
// When the client closes, the server reports the end and the edge forgets
// the connection.
func TestSSHThroughARegionalRelay(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyApprovedDevices, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)

	sc := h.dialThrough(al, s, g)
	edgeBytes, relayBytes := h.relay().Metrics().BytesRelayed, g.relay.Metrics().BytesRelayed
	if info := call[protocol.ServerInfoResult](t, controlOver(t, sc), protocol.MethodServerInfo, struct{}{}); info.Member.ID == "" {
		t.Fatalf("server.info through the relay: %+v", info)
	}
	if got := g.relay.Metrics().BytesRelayed; got <= relayBytes {
		t.Fatalf("the relay's byte counter stayed at %d", got)
	}
	if got := h.relay().Metrics().BytesRelayed; got != edgeBytes {
		t.Fatalf("the edge relayed %d bytes of a connection its relay carries", got-edgeBytes)
	}
	if r := h.regional(g.origin); r.Connections != 1 || r.Handoffs != 1 {
		t.Fatalf("the edge's view of the relay: %+v", r)
	}
	eventually(t, "the month's egress counting what the relay carried", func() error {
		m, carried := h.relay().Metrics(), g.relay.Metrics().BytesRelayed
		if want := int64(m.BytesRelayed + carried); m.EgressThisMonth != want {
			return fmt.Errorf("egress %d, want the edge's %d and the relay's %d", m.EgressThisMonth, m.BytesRelayed, carried)
		}
		return nil
	})
	if st, _, err := s.state().Status(); err != nil || st.Regional == nil || st.Regional.Relay != g.origin || st.Protocol != edgeproto.Version {
		t.Fatalf("server status %+v, %v", st, err)
	}

	_ = sc.Close()
	h.carriedBy(g.origin, 0)
	eventually(t, "the relay ending the copy", func() error {
		if n := g.relay.Metrics().Splices; n != 0 {
			return fmt.Errorf("%d copies", n)
		}
		return nil
	})
}

// TestSSHThroughARegionalRelayWithTwoKeys lists a regional relay that
// holds another key first and the edge's second, as while the edge
// changes its key: the edge's probe finds it up, a server chooses it, and
// a client's connection to the server goes through it.
func TestSSHThroughARegionalRelayWithTwoKeys(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	g := h.listRegionals(1, other)[0]
	s := h.serverAt(g.origin, edgeproto.PolicyApprovedDevices, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	sc := h.dialThrough(al, s, g)
	if info := call[protocol.ServerInfoResult](t, controlOver(t, sc), protocol.MethodServerInfo, struct{}{}); info.Member.ID == "" {
		t.Fatalf("server.info through the relay: %+v", info)
	}
	h.carriedBy(g.origin, 1)
}

// TestOlderPeersGoThroughTheEdge connects, with a regional relay listed
// and chosen, a client that does not ask for one, as builds before
// regional relays do, and a current client to a server whose control
// channel is at the protocol before them: the edge carries both
// connections, sends that server neither Carried nor an open that names
// the relay, and does not count it among the servers that chose the relay.
func TestOlderPeersGoThroughTheEdge(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)

	ws, _, err := websocket.Dial(t.Context(), h.relayURL+edgeproto.ConnectPath(s.id), &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization":         {"Bearer " + h.token(al)},
		edgeproto.HeaderVersion: {strconv.Itoa(edgeproto.VersionRegionalRelay - 1)},
	}})
	if err != nil {
		t.Fatalf("a client that asks for no relay: %v", err)
	}
	sc, banner, err := sshOver(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), s, edgeproto.AccountUser(alice.account()), al.signer(t))
	if err != nil {
		t.Fatalf("ssh through the edge: %v %s", err, banner)
	}
	t.Cleanup(func() { _ = sc.Close() })
	alive(t, "the older client's connection", sc)

	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if c, ok := e.msg.(edgeproto.Challenge); ok {
			c.Version = edgeproto.VersionRegionalRelay - 1
			return c, true
		}
		return e.msg, true
	})
	from := h.proxy.mark()
	old := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	if got := h.relay().Metrics().ServersByProtocol[edgeproto.VersionRegionalRelay-1]; got != 1 {
		t.Fatalf("%d servers at the protocol before regional relays", got)
	}
	h.claimServer(al, old)
	alive(t, "a connection to the older server", h.mustDial(al, old))

	if m := g.relay.Metrics(); m.Splices != 0 || m.BytesRelayed != 0 || len(m.Refusals) != 0 {
		t.Fatalf("the relay saw a connection of an older peer: %+v", m)
	}
	if n := h.regional(g.origin).Servers; n != 1 {
		t.Fatalf("the edge counts %d servers at the relay, want only the current one", n)
	}
	h.proxy.mu.Lock()
	defer h.proxy.mu.Unlock()
	for _, e := range h.proxy.log[from:] {
		_, carried := e.msg.(edgeproto.Carried)
		if open, ok := e.msg.(edgeproto.Open); e.serverID == old.id && (carried || ok && open.RegionalRelay != "") {
			t.Fatalf("the edge sent the older server %+v", e.msg)
		}
	}
}

// TestRegionalRelayThatRefusesConnections has a relay answer its info
// and refuse connections. The server reports the failed attach and no
// relay, so the edge forgets the connection, counts the failure and
// carries the next connections itself. The first client connects through
// the edge either way: it is handed off and falls back after the relay
// refuses it, or the failed attach reaches the edge before the hand-off
// and the edge carries the connection itself.
func TestRegionalRelayThatRefusesConnections(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)

	g.refusing.Store(true)
	alive(t, "the connection that fell back", h.mustDial(al, s))
	h.carriedBy(g.origin, 0)
	eventually(t, "the server leaving the relay", func() error {
		st, _, err := s.state().Status()
		if err != nil || st.Regional == nil || st.Regional.Relay != "" || h.regional(g.origin).Servers != 0 {
			return fmt.Errorf("status %+v, %v; the edge counts %d servers at the relay", st.Regional, err, h.regional(g.origin).Servers)
		}
		return nil
	})
	if n := h.relay().Metrics().Refusals["server did not attach at the regional relay"]; n != 1 {
		t.Fatalf("%d failed attaches counted", n)
	}

	// A client that has not met the failure asks for a relay and gets none.
	handoffs := h.regional(g.origin).Handoffs
	bo := h.login(bob)[0]
	h.join(h.control(al, s), bo, s, "collaborator")
	alive(t, "a later connection", h.mustDial(bo, s))
	if r := h.regional(g.origin); r.Handoffs != handoffs {
		t.Fatalf("%d hand-offs to a relay the server left", r.Handoffs-handoffs)
	}
	if n := h.relay().Metrics().Refusals["server did not attach at the regional relay"]; n != 1 {
		t.Fatalf("%d failed attaches counted after the later connections", n)
	}
}

// TestRegionalRelayStops stops a relay, as SIGTERM does, under an open
// connection: the connection ends and the server reports it. Clients
// connect again at once, by the relay's refusal and one more dial through
// the edge, or through the edge alone once its probe found the relay
// down.
func TestRegionalRelayStops(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	h.claimServer(al, s)
	h.join(h.control(al, s), bo, s, "collaborator")
	sc := h.dialThrough(al, s, g)

	start := time.Now()
	g.stop()
	closedWithin(t, "the relay stopping", sc, start, 5*time.Second)
	h.carriedBy(g.origin, 0)
	alive(t, "a connection right after the relay stopped", h.mustDial(al, s))
	eventually(t, "the edge's probe finding the relay down", func() error {
		if r := h.regional(g.origin); r.State != relay.RegionalDown {
			return fmt.Errorf("%+v", r)
		}
		return nil
	})
	handoffs := h.regional(g.origin).Handoffs
	alive(t, "a connection once the relay is down", h.mustDial(bo, s))
	if got := h.regional(g.origin).Handoffs; got != handoffs {
		t.Fatalf("the edge handed a connection to a relay that is down")
	}
}

// TestRegionalRelayKilled drops every socket of a relay at once, with no
// drain, under an open connection: the connection ends on both sides, the
// edge forgets it, and the client connects again.
func TestRegionalRelayKilled(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	sc := h.dialThrough(al, s, g)

	start := time.Now()
	g.kill()
	closedWithin(t, "the relay dying", sc, start, 5*time.Second)
	h.carriedBy(g.origin, 0)
	alive(t, "a connection after the relay died", h.mustDial(al, s))
}

// TestHandOffsOfOneDeviceAreCapped asks for 48 connections of one device
// to one server and dials none of them at the relay. The edge hands off
// MaxConnsPerDevice and refuses the rest, another member still connects
// through the relay meanwhile, and once the relay gave up on the server
// sides nobody joined, the device connects again.
func TestHandOffsOfOneDeviceAreCapped(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	res, err := h.claim(al, s.claimCode(t, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	joined, err := h.joinBy(bo, inviteLogin(t, h.control(al, s), bo, s.id, "collaborator"))
	if err != nil {
		t.Fatal(err)
	}
	// The claim and the join each hold a connection of their device.
	_ = res.Conn.Close()
	_ = joined.Conn.Close()
	eventually(t, "the edge dropping the claim and join connections", func() error {
		if n := h.relay().Metrics().Splices; n != 0 {
			return fmt.Errorf("%d splices", n)
		}
		return nil
	})

	routes, refused := 0, 0
	for range edgeproto.MaxSSHConnsPerServer {
		switch status, relayOrigin, pass := h.route(bo, s); {
		case status == http.StatusOK && relayOrigin == g.origin && pass != "":
			routes++
		case status == http.StatusTooManyRequests:
			refused++
		default:
			t.Fatalf("answer %d naming %q", status, relayOrigin)
		}
	}
	if routes != edgeproto.MaxConnsPerDevice || refused != edgeproto.MaxSSHConnsPerServer-edgeproto.MaxConnsPerDevice {
		t.Fatalf("%d routes and %d refusals, want %d routes", routes, refused, edgeproto.MaxConnsPerDevice)
	}
	_, err = h.dial(bo, h.link(s))
	wantRefusal(t, "the device at its limit", err, edgeproto.RefusalConnLimit)
	alive(t, "another member meanwhile", h.dialThrough(al, s, g))

	// Alice's control channel and her connection above stay.
	h.carriedBy(g.origin, 2)
	alive(t, "the device once its hand-offs ended", h.mustDial(bo, s))
}
