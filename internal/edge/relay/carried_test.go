package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
)

// regionalStub answers a regional relay's info path as a relay of the
// edge would.
type regionalStub struct {
	url         string
	fingerprint atomic.Pointer[string]
	bytes       atomic.Uint64
	draining    atomic.Bool
}

// newRegionalStub starts a stub that answers 503 until it holds a
// fingerprint.
func newRegionalStub(t *testing.T) *regionalStub {
	t.Helper()
	g := &regionalStub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp := g.fingerprint.Load()
		if fp == nil {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(edgeproto.RegionalInfo{Origin: "http://" + r.Host, Fingerprint: *fp, Time: time.Now(),
			Draining: g.draining.Load(), RelayedBytes: g.bytes.Load()})
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

// carriedEnv is an edge with egress budget, listing one regional relay
// its probe found up.
func carriedEnv(t *testing.T, budget int64, egress *fakeEgress) (*env, *regionalStub) {
	t.Helper()
	g := newRegionalStub(t)
	return carriedEnvAt(t, g, budget, egress), g
}

// carriedEnvAt is carriedEnv with g as the relay.
func carriedEnvAt(t *testing.T, g *regionalStub, budget int64, egress *fakeEgress) *env {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fp := edgeproto.EdgeKeyFingerprint(key.Public().(ed25519.PublicKey))
	g.fingerprint.Store(&fp)
	e := newEnvKeyed(t, key, budget, egress, g.url)
	// A concurrent explicit probe could publish an older byte total after the next sample.
	eventually(t, "the startup probe marking the regional relay up", func() bool {
		return e.r.Metrics().Regionals[0].State == RegionalUp
	})
	return e
}

// choose has a's server report home as its regional relay and waits until
// the edge holds the choice.
func (a *agent) choose(t *testing.T, home string) {
	t.Helper()
	a.send(t, edgeproto.Home{RegionalRelay: home})
	eventually(t, "the edge holding the server's choice", func() bool {
		a.e.r.mu.Lock()
		defer a.e.r.mu.Unlock()
		reg := a.e.r.servers[a.id]
		return reg != nil && reg.home == home
	})
}

// member adds a device of a new account that is a member of a's server
// and returns the device and its token.
func (a *agent) member(t *testing.T, subject string) (edgeproto.Device, string) {
	t.Helper()
	acct := account(subject)
	a.e.dir.addMember(a.id, acct)
	return a.e.addDevice(t, acct, "dev-"+subject)
}

// ask dials path with token as a client that follows the edge to a
// regional relay when follows is set. It returns the edge's answer when
// that is not an upgrade, and nil when the edge carries the connection.
func (e *env) ask(t *testing.T, path, token string, follows bool) *http.Response {
	t.Helper()
	header := bearerHeader(token)
	if follows {
		header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
	}
	ws, resp, err := websocket.Dial(t.Context(), e.wsBase+path, &websocket.DialOptions{HTTPHeader: header})
	switch {
	case err == nil:
		t.Cleanup(func() { _ = ws.CloseNow() })
		return nil
	case resp == nil:
		t.Fatal(err)
	}
	return resp
}

// handOff opens a connection to a's server with token and returns the
// open the server got: the edge answered with a route to the regional
// relay.
func (a *agent) handOff(t *testing.T, token string) edgeproto.Open {
	t.Helper()
	resp := a.e.ask(t, edgeproto.ConnectPath(a.id), token, true)
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Header.Get(edgeproto.HeaderRegionalPass) == "" {
		t.Fatalf("the edge did not answer with a route: %+v", resp)
	}
	return next[edgeproto.Open](t, a)
}

// carried is the connections the edge holds at its first regional relay.
func (e *env) carried() int { return e.r.Metrics().Regionals[0].Connections }

// TestHandOff asks for a connection in every combination that decides
// who carries it. Only an ssh connection of a client that follows, to a
// server at VersionRegionalRelay that chose a relay the probe found up,
// under an unspent egress budget, is handed to the relay: the client gets
// a route and a pass for its side, the server an open naming the relay
// with a pass for its own, and the edge's data path takes no socket for
// it. Every other connection the edge carries itself, and a server below
// the version does not count as one that chose the relay.
func TestHandOff(t *testing.T) {
	month := monthOf(time.Now())
	for _, tt := range []struct {
		name    string
		follows bool
		version int
		home    bool
		down    bool
		claim   bool
		budget  int64
		want    bool
	}{
		{name: "handed off", follows: true, version: edgeproto.Version, home: true, want: true},
		{name: "handed off under an unspent budget", follows: true, version: edgeproto.Version, home: true, budget: 1 << 30, want: true},
		{name: "client does not follow", version: edgeproto.Version, home: true},
		{name: "server below the version", follows: true, version: edgeproto.VersionRegionalRelay - 1, home: true},
		{name: "server chose the edge", follows: true, version: edgeproto.Version},
		{name: "relay down", follows: true, version: edgeproto.Version, home: true, down: true},
		{name: "claim connection", follows: true, version: edgeproto.Version, home: true, claim: true},
		{name: "egress budget spent", follows: true, version: edgeproto.Version, home: true, budget: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, g := carriedEnv(t, tt.budget, &fakeEgress{months: map[string]int64{month: 5}})
			signer := newSigner(t)
			id := edgeproto.ServerID(signer.PublicKey())
			path := edgeproto.ClaimConnectPath(id)
			if !tt.claim {
				e.dir.owners[id], e.dir.ownerOf[id] = true, edgeproto.AccountPrincipal(account("owner"))
				path = edgeproto.ConnectPath(id)
			}
			a := enrollAt(t, e, signer, tt.version)
			a.attach = true
			go a.run()
			switch {
			case !tt.home:
			case tt.version >= edgeproto.VersionRegionalRelay:
				a.choose(t, g.url)
			default:
				a.send(t, edgeproto.Home{RegionalRelay: g.url})
				a.send(t, edgeproto.Ping{})
				next[edgeproto.Pong](t, a)
				if n := e.r.Metrics().Regionals[0].Servers; n != 0 {
					t.Fatalf("%d servers counted at the relay, want none below the version", n)
				}
			}
			if tt.down {
				g.draining.Store(true)
				e.r.probeRegionals()
			}
			_, token := a.member(t, "1")

			resp := e.ask(t, path, token, tt.follows)
			open := next[edgeproto.Open](t, a)
			if !tt.want {
				if resp != nil || open.RegionalRelay != "" || open.RegionalPass != "" || e.carried() != 0 {
					t.Fatalf("answer %+v, open %+v, %d carried: want the edge to carry it", resp, open, e.carried())
				}
				a.nextData(t)
				return
			}
			if resp == nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" ||
				resp.Header.Get(edgeproto.HeaderVersion) != strconv.Itoa(edgeproto.Version) || resp.Header.Get(edgeproto.HeaderRegionalRelay) != g.url {
				t.Fatalf("answer %+v, want a route to %s", resp, g.url)
			}
			now := time.Now()
			for side, pass := range map[string]string{edgeproto.SideClient: resp.Header.Get(edgeproto.HeaderRegionalPass), edgeproto.SideServer: open.RegionalPass} {
				p, err := edgeproto.VerifyRegionalPass(e.r.pub, pass, edgeproto.RegionalPassScope{Relay: g.url, ConnID: open.ConnID, Side: side}, now)
				if err != nil || p.ExpiresAt.Sub(p.IssuedAt) != edgeproto.GrantTTL {
					t.Fatalf("%s pass %+v: %v", side, p, err)
				}
			}
			if open.RegionalRelay != g.url || open.Kind != edgeproto.KindSSH || open.Grant == "" {
				t.Fatalf("open %+v", open)
			}
			if _, err := a.dialData(open.ConnID, open.Ticket); err == nil || !strings.Contains(err.Error(), "403") {
				t.Fatalf("data socket of a carried connection: %v, want 403", err)
			}
			if m := e.r.Metrics(); m.Regionals[0].Connections != 1 || m.Regionals[0].Handoffs != 1 || m.Splices != 0 {
				t.Fatalf("metrics %+v", m)
			}
		})
	}
}

// TestCarriedCountsAgainstItsDeviceAtOneServer hands off MaxConnsPerDevice
// connections of one device to a server that never reports an end. The
// device gets no more to that server, still connects to another, and
// another device still connects to the first.
func TestCarriedCountsAgainstItsDeviceAtOneServer(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	a, b := claimedAgent(t, e), claimedAgent(t, e)
	a.choose(t, g.url)
	b.choose(t, g.url)
	_, token := a.member(t, "1")
	e.dir.addMember(b.id, account("1"))
	for range edgeproto.MaxConnsPerDevice {
		a.handOff(t, token)
	}
	if status, text := e.get(t, a.id, bearerHeader(token)); status != http.StatusTooManyRequests || text != string(edgeproto.RefusalConnLimit) {
		t.Fatalf("device over its limit at one server: %d %q", status, text)
	}
	b.handOff(t, token)
	_, other := a.member(t, "2")
	a.handOff(t, other)
}

// TestRevocationsCloseCarriedConnections ends a carried connection by
// each path that ends a connection: the edge forgets it and has the
// server close it by id. A server the owner removed gets Unenroll
// instead, which closes all of them there.
func TestRevocationsCloseCarriedConnections(t *testing.T) {
	for _, tt := range []struct {
		name   string
		revoke func(e *env, a *agent, dev edgeproto.Device)
	}{
		{"device revoked", func(e *env, _ *agent, dev edgeproto.Device) { e.r.RevokeDevice(dev.ID) }},
		{"account deleted", func(e *env, _ *agent, _ edgeproto.Device) { e.r.AccountDeleted(account("1"), nil) }},
		{"server closed", func(e *env, a *agent, _ edgeproto.Device) { e.r.CloseServer(a.id) }},
		{"member removed", func(e *env, a *agent, _ edgeproto.Device) {
			e.dir.mu.Lock()
			e.dir.dirs[a.id] = slices.DeleteFunc(e.dir.dirs[a.id], func(d edgeproto.DirectoryEntry) bool { return d.Subject == "1" })
			e.dir.mu.Unlock()
			e.r.revoke(a.id)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
			a := claimedAgent(t, e)
			a.choose(t, g.url)
			dev, token := a.member(t, "1")
			open := a.handOff(t, token)
			_, other := a.member(t, "2")
			kept := a.handOff(t, other)

			tt.revoke(e, a, dev)
			closed := []string{next[edgeproto.CloseConn](t, a).ConnID}
			want := []string{open.ConnID}
			if tt.name == "server closed" {
				closed = append(closed, next[edgeproto.CloseConn](t, a).ConnID)
				want = append(want, kept.ConnID)
			}
			slices.Sort(closed)
			slices.Sort(want)
			if !slices.Equal(closed, want) {
				t.Fatalf("server told to close %v, want %v", closed, want)
			}
			eventually(t, "the edge forgetting the connection", func() bool { return e.carried() == 2-len(want) })
		})
	}

	t.Run("owner removed the server", func(t *testing.T) {
		e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
		a := claimedAgent(t, e)
		a.choose(t, g.url)
		_, token := a.member(t, "1")
		a.handOff(t, token)
		e.r.unenroll(t.Context(), a.id)
		next[edgeproto.Unenroll](t, a)
		eventually(t, "the edge forgetting the connection", func() bool { return e.carried() == 0 })
	})
}

// TestUndeliveredCloseEndsTheControlChannel revokes a carried connection
// whose server's control channel takes no write: the edge ends that
// channel, so the server enrolls again and learns from Carried what the
// edge holds.
func TestUndeliveredCloseEndsTheControlChannel(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	a := claimedAgent(t, e)
	a.choose(t, g.url)
	dev, token := a.member(t, "1")
	a.handOff(t, token)

	accepted := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err == nil {
			accepted <- ws
		}
	}))
	defer srv.Close()
	if _, _, err := websocket.Dial(t.Context(), srv.URL, nil); err != nil {
		t.Fatal(err)
	}
	dead := <-accepted
	_ = dead.CloseNow()
	e.r.mu.Lock()
	twin := *e.r.servers[a.id]
	twin.ws = dead
	twin.ctx, twin.cancel = context.WithCancelCause(e.r.ctx)
	e.r.servers[a.id] = &twin
	e.r.mu.Unlock()

	e.r.RevokeDevice(dev.ID)
	eventually(t, "the control channel that took no close ending", func() bool { return twin.ctx.Err() != nil && !e.r.Online(a.id) })
	if e.carried() != 0 {
		t.Fatalf("%d carried connections after the revocation", e.carried())
	}
}

// TestConnClosedDropsTheCarriedConnection has a server report the end of
// a carried connection: the edge forgets it and sends no close back. A
// report from another server, or for a connection the edge splices
// itself, changes nothing. A report with an error counts as a refusal.
func TestConnClosedDropsTheCarriedConnection(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	a, b := claimedAgent(t, e), claimedAgent(t, e)
	a.choose(t, g.url)
	_, token := a.member(t, "1")
	first, second := a.handOff(t, token), a.handOff(t, token)
	e.dir.addMember(b.id, account("1"))
	e.connect(t, b, token)
	own := next[edgeproto.Open](t, b)
	eventually(t, "the splice", func() bool { return e.r.Metrics().Splices == 1 })

	b.send(t, edgeproto.ConnClosed{ConnID: first.ConnID})
	b.send(t, edgeproto.ConnClosed{ConnID: own.ConnID})
	b.send(t, edgeproto.Ping{})
	next[edgeproto.Pong](t, b)
	if e.carried() != 2 || e.r.Metrics().Splices != 1 {
		t.Fatalf("after reports the edge ignores: %d carried, %d splices", e.carried(), e.r.Metrics().Splices)
	}
	for _, id := range []string{first.ConnID, own.ConnID} {
		e.r.mu.Lock()
		c := e.r.conns[id]
		e.r.mu.Unlock()
		if c == nil {
			t.Fatalf("no record of connection %s after a report the edge ignores", id)
		}
		if err := context.Cause(c.ctx); err != nil {
			t.Fatalf("connection %s cancelled by a report the edge ignores: %v", id, err)
		}
	}

	a.send(t, edgeproto.ConnClosed{ConnID: first.ConnID})
	a.send(t, edgeproto.ConnClosed{ConnID: second.ConnID, Error: "dial failed"})
	eventually(t, "the edge forgetting both", func() bool { return e.carried() == 0 })
	if n := e.r.Metrics().Refusals["server did not attach at the regional relay"]; n != 1 {
		t.Fatalf("%d attach failures counted, want 1", n)
	}
	a.send(t, edgeproto.Ping{})
	for {
		m := next[edgeproto.Message](t, a)
		if _, ok := m.(edgeproto.CloseConn); ok {
			t.Fatalf("the edge sent %+v for an end the server reported", m)
		}
		if _, ok := m.(edgeproto.Pong); ok {
			return
		}
	}
}

// TestCarriedConnectionThatEndedGetsNoRoute ends a carried connection
// while its open is out, by a revocation and by its server's report, with
// the server's acceptance of the open already waiting. The edge holds no
// record of the connection any more, so the open fails with what ended
// it, every time, and no client is sent to the relay.
func TestCarriedConnectionThatEndedGetsNoRoute(t *testing.T) {
	for _, cause := range []error{edgeproto.RefusalTokenRevoked, errConnClosed} {
		e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
		signer := newSigner(t)
		id := edgeproto.ServerID(signer.PublicKey())
		e.dir.owners[id], e.dir.ownerOf[id] = true, edgeproto.AccountPrincipal(account("owner"))
		a := enroll(t, e, signer)
		go a.run()
		a.choose(t, g.url)
		dev, _ := a.member(t, "1")
		c, msg, err := e.r.register(edgeproto.KindSSH, a.id, account("1"), dev, netip.AddrPort{}, true)
		if err != nil || c.carrier != g.url {
			t.Fatalf("register: carrier %q, %v", c.carrier, err)
		}
		c.cancel(cause)
		for range 32 {
			select {
			case c.result <- "":
			default:
			}
			if _, err := e.r.await(t.Context(), c.reg, c, msg); !errors.Is(err, cause) {
				t.Fatalf("open of a connection ended by %q: %v", cause, err)
			}
		}
	}
}

// TestCloseFollowsTheOpen revokes a device while the edge checks the
// access of a connection of it that a relay would carry, before the open
// is sent: the server gets no close of a connection ahead of its open, and
// the client no route.
func TestCloseFollowsTheOpen(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	a := claimedAgent(t, e)
	a.choose(t, g.url)
	dev, token := a.member(t, "1")
	var once sync.Once
	e.dir.mu.Lock()
	e.dir.admittedHook = func() {
		if e.carried() == 1 {
			once.Do(func() {
				e.r.RevokeDevice(dev.ID)
				// Time for a close sent ahead of the open to reach the server.
				time.Sleep(100 * time.Millisecond)
			})
		}
	}
	e.dir.mu.Unlock()

	header := bearerHeader(token)
	header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
	if status, text := e.get(t, a.id, header); status != edgeproto.RefusalTokenRevoked.Status() || text != string(edgeproto.RefusalTokenRevoked) {
		t.Fatalf("the client got %d %q, want the revocation", status, text)
	}
	var opened string
	for {
		switch m := next[edgeproto.Message](t, a).(type) {
		case edgeproto.Open:
			opened = m.ConnID
		case edgeproto.CloseConn:
			if m.ConnID != opened {
				t.Fatalf("the server got the close of %s before its open", m.ConnID)
			}
			return
		}
	}
}

// TestConnectionNoLongerCarriedIsCarriedByTheEdge ends a carried
// connection whose open is out as an enrollment below the version does:
// the edge opens it again without the relay and carries it, so the client
// gets its connection.
func TestConnectionNoLongerCarriedIsCarriedByTheEdge(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.owners[id], e.dir.ownerOf[id] = true, edgeproto.AccountPrincipal(account("owner"))
	a := enroll(t, e, signer)
	go a.run()
	a.choose(t, g.url)
	_, token := a.member(t, "1")

	header := bearerHeader(token)
	header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
	answer := make(chan error, 1)
	go func() {
		ws, _, err := websocket.Dial(t.Context(), e.wsBase+edgeproto.ConnectPath(a.id), &websocket.DialOptions{HTTPHeader: header})
		if err == nil {
			t.Cleanup(func() { _ = ws.CloseNow() })
		}
		answer <- err
	}()
	first := next[edgeproto.Open](t, a)
	e.r.mu.Lock()
	e.r.conns[first.ConnID].cancel(errNotCarried)
	e.r.mu.Unlock()
	second := next[edgeproto.Open](t, a)
	if second.RegionalRelay != "" || second.ConnID == first.ConnID {
		t.Fatalf("second open %+v, want another without a relay", second)
	}
	nc, err := a.dialData(second.ConnID, second.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nc.Close() })
	if err := <-answer; err != nil {
		t.Fatalf("the client got %v, want its connection", err)
	}
}

// TestFailedAttachBeforeTheRouteIsCarriedByTheEdge has a server report
// that it could not attach at the relay while the client still waits for
// its answer, which takes the edge handling that report before it reads
// the server's OpenResult; the server here sends none. The edge opens the
// connection again without the relay and carries it, so the client gets
// its connection and no route to follow. That open still follows the
// server to a new control channel.
func TestFailedAttachBeforeTheRouteIsCarriedByTheEdge(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	signer := newSigner(t)
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.owners[id], e.dir.ownerOf[id] = true, edgeproto.AccountPrincipal(account("owner"))
	a := enroll(t, e, signer)
	go a.run()
	a.choose(t, g.url)
	_, token := a.member(t, "1")

	header := bearerHeader(token)
	header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
	answer := make(chan error, 1)
	go func() {
		ws, _, err := websocket.Dial(t.Context(), e.wsBase+edgeproto.ConnectPath(a.id), &websocket.DialOptions{HTTPHeader: header})
		if err == nil {
			t.Cleanup(func() { _ = ws.CloseNow() })
		}
		answer <- err
	}()
	first := next[edgeproto.Open](t, a)
	if first.RegionalRelay != g.url {
		t.Fatalf("first open %+v, want one naming the relay", first)
	}
	a.send(t, edgeproto.ConnClosed{ConnID: first.ConnID, Error: "dial failed"})
	second := next[edgeproto.Open](t, a)
	if second.RegionalRelay != "" || second.ConnID == first.ConnID {
		t.Fatalf("second open %+v, want another without a relay", second)
	}
	fresh := enroll(t, e, signer)
	fresh.attach = true
	go fresh.run()
	if err := <-answer; err != nil {
		t.Fatalf("the client got %v, want its connection", err)
	}
	// The client has its answer just before the edge marks the splice.
	eventually(t, "the edge splicing the connection", func() bool { return e.r.Metrics().Splices == 1 })
	if m := e.r.Metrics(); m.Regionals[0].Handoffs != 0 || m.Regionals[0].Connections != 0 {
		t.Fatalf("metrics %+v", m)
	}
}

// TestCarriedFollowsReady enrolls a server again and again while clients
// keep opening connections to it. On every control channel the first
// message after Ready is Carried, before any open, and it lists the
// carried connections of that server the edge held when it installed the
// channel: not another server's, and not one whose end was reported.
func TestCarriedFollowsReady(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	a.choose(t, g.url)
	b := claimedAgent(t, e)
	b.choose(t, g.url)
	_, token := a.member(t, "1")
	e.dir.addMember(b.id, account("1"))
	held, ended := a.handOff(t, token), a.handOff(t, token)
	foreign := b.handOff(t, token)
	a.send(t, edgeproto.ConnClosed{ConnID: ended.ConnID})
	eventually(t, "the edge forgetting the ended connection", func() bool { return e.carried() == 2 })

	// round enrolls the server again, which fails unless Carried follows
	// Ready, checks what it lists, and refuses every open on the new control channel, so that the opens of
	// one round are not what the connection limits refuse in the next.
	round := func() {
		cur := enroll(t, e, signer)
		ids := map[string]bool{}
		for _, conn := range cur.carried.Conns {
			ids[conn.ConnID] = true
		}
		if !ids[held.ConnID] || ids[ended.ConnID] || ids[foreign.ConnID] {
			t.Fatalf("carried %+v, want %s and neither %s nor %s", cur.carried, held.ConnID, ended.ConnID, foreign.ConnID)
		}
		go func() {
			for {
				m, _, err := readControl(context.Background(), cur.ws)
				if err != nil && !errors.Is(err, edgeproto.ErrUnknownMessage) {
					return
				}
				if o, ok := m.(edgeproto.Open); ok {
					_ = cur.write(edgeproto.OpenResult{ConnID: o.ConnID, Error: "busy"})
				}
			}
		}()
		cur.choose(t, g.url)
	}
	round()

	stop := make(chan struct{})
	var clients sync.WaitGroup
	for i := range 4 {
		_, other := e.addDevice(t, account("1"), "dev-other-"+strconv.Itoa(i))
		clients.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				req, _ := http.NewRequest(http.MethodGet, e.base+edgeproto.ConnectPath(a.id), nil)
				req.Header = bearerHeader(other)
				req.Header.Set(edgeproto.HeaderRegionalRelay, edgeproto.RegionalRelayAccept)
				if resp, err := http.DefaultClient.Do(req); err == nil {
					_ = resp.Body.Close()
				}
			}
		})
	}
	for range 20 {
		round()
	}
	close(stop)
	clients.Wait()
}

// TestEnrollmentThatLeavesDropsNothing has a second process of a server
// enroll, read Ready and leave, as `cloudfield-server edge move` does to
// probe an edge: the edge keeps the server's carried connections, and
// lists them to the server when it enrolls again within the grace.
func TestEnrollmentThatLeavesDropsNothing(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	e.r.carriedGrace = time.Second
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	a.choose(t, g.url)
	_, token := a.member(t, "1")
	open := a.handOff(t, token)

	probe := enroll(t, e, signer)
	_ = probe.ws.Close(websocket.StatusNormalClosure, "")
	eventually(t, "the probe's control channel ending", func() bool { return !e.r.Online(a.id) })
	if e.carried() != 1 {
		t.Fatalf("%d carried connections after the probe left", e.carried())
	}
	back := enroll(t, e, signer)
	if c := back.carried; len(c.Conns) != 1 || c.Conns[0].ConnID != open.ConnID {
		t.Fatalf("carried %+v, want %s", c, open.ConnID)
	}
	time.Sleep(2 * e.r.carriedGrace)
	if e.carried() != 1 {
		t.Fatalf("%d carried connections once the grace of the absence ended", e.carried())
	}

	// A server away for the whole grace no longer holds them.
	_ = back.ws.Close(websocket.StatusNormalClosure, "")
	eventually(t, "the edge forgetting the connections of a server that stayed away", func() bool { return e.carried() == 0 })
	last := enroll(t, e, signer)
	if c := last.carried; len(c.Conns) != 0 {
		t.Fatalf("carried %+v after the grace", c)
	}

	// A server that leaves nothing carried behind starts no grace.
	_ = last.ws.Close(websocket.StatusNormalClosure, "")
	eventually(t, "the last control channel ending", func() bool { return !e.r.Online(a.id) })
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	if len(e.r.carriedDrops) != 0 {
		t.Fatalf("%d graces running for a server that holds no carried connection", len(e.r.carriedDrops))
	}
}

// TestServerBelowTheVersionHoldsNoCarriedConnection enrolls a server
// again at the version before regional relays, as after a downgrade: the
// edge forgets its carried connections and sends it no Carried.
func TestServerBelowTheVersionHoldsNoCarriedConnection(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	a.choose(t, g.url)
	_, token := a.member(t, "1")
	a.handOff(t, token)

	old := enrollAt(t, e, signer, edgeproto.VersionRegionalRelay-1)
	go old.run()
	eventually(t, "the edge forgetting the connection", func() bool { return e.carried() == 0 })
	old.send(t, edgeproto.Ping{})
	for {
		m := next[edgeproto.Message](t, old)
		switch m.(type) {
		case edgeproto.Carried, edgeproto.CloseConn:
			t.Fatalf("a server below the version got %+v", m)
		case edgeproto.Pong:
			return
		}
	}
}

// TestShutdownLeavesCarriedConnections stops an edge that holds carried
// connections: it neither waits spliceGrace for them nor has the server
// close one, also not one that a revocation ends while it stops.
func TestShutdownLeavesCarriedConnections(t *testing.T) {
	e, g := carriedEnv(t, 0, &fakeEgress{months: map[string]int64{}})
	a := claimedAgent(t, e)
	a.choose(t, g.url)
	dev, token := a.member(t, "1")
	a.handOff(t, token)
	_, other := a.member(t, "2")
	a.handOff(t, other)

	// Shutdown's first step, taken here so that the revocation falls
	// inside the shutdown while the control channel still takes a write.
	e.r.mu.Lock()
	e.r.closing = true
	e.r.mu.Unlock()
	e.r.RevokeDevice(dev.ID)
	eventually(t, "the edge forgetting the revoked connection", func() bool { return e.carried() == 1 })
	a.send(t, edgeproto.Ping{})
	for pong := false; !pong; {
		switch m := next[edgeproto.Message](t, a).(type) {
		case edgeproto.CloseConn:
			t.Fatalf("a stopping edge sent %+v", m)
		case edgeproto.Pong:
			pong = true
		}
	}

	start := time.Now()
	if err := e.r.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took >= spliceGrace {
		t.Fatalf("shutdown took %s with only a carried connection", took)
	}
	for m := range a.msgs {
		if _, ok := m.(edgeproto.CloseConn); ok {
			t.Fatalf("a stopping edge sent %+v", m)
		}
	}
}

// TestRegionalBytesCountAsEgress probes a regional relay whose byte total
// moves: each probe adds what the relay carried since the last to the
// month's egress and not to the bytes the edge relayed. The total of the
// first probe is not added, a total below the last is that of a relay
// that started again, and no total takes the count past what it holds.
func TestRegionalBytesCountAsEgress(t *testing.T) {
	g := newRegionalStub(t)
	g.bytes.Store(1000)
	egress := &fakeEgress{months: map[string]int64{}}
	e := carriedEnvAt(t, g, 600, egress)
	for _, step := range []struct {
		total uint64
		want  int64
	}{
		{1000, 0},
		{1500, 500},
		{1500, 500},
		{200, 700},
		{math.MaxUint64, math.MaxInt64},
		{0, math.MaxInt64},
	} {
		g.bytes.Store(step.total)
		e.r.probeRegionals()
		if m := e.r.Metrics(); m.EgressThisMonth != step.want || m.BytesRelayed != 0 || m.Throttled != (step.want >= 600) {
			t.Fatalf("relay total %d: egress %d, relayed %d, throttled %v; want egress %d", step.total, m.EgressThisMonth, m.BytesRelayed, m.Throttled, step.want)
		}
	}
	if err := e.r.flushEgress(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := egress.months[monthOf(time.Now())]; got != math.MaxInt64 {
		t.Fatalf("saved egress %d", got)
	}
}

// TestRegionalRelaysAreCheckedAtStart refuses a list that names a relay
// twice or in a form other than the canonical one.
func TestRegionalRelaysAreCheckedAtStart(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range [][]string{
		{"https://relay.example", "https://relay.example"},
		{"https://relay.example:443"},
		{"https://RELAY.example"},
		{"relay.example"},
	} {
		_, err := New(t.Context(), Config{Origin: "https://edge.example", EdgeKey: key, Directory: &fakeDir{},
			Egress: &fakeEgress{months: map[string]int64{}}, RegionalRelays: list})
		if err == nil || !strings.Contains(err.Error(), "regional relay") {
			t.Errorf("New with regional relays %v = %v", list, err)
		}
	}
}
