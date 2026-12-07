package edgetest

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/regional"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
)

// regionalRelay is a regional relay of the harness's edge, on a loopback
// origin of its own. Its info answers after delay, the length of the path
// to it. While refusing is set it answers its info and refuses every
// connection, as behind a network that passes plain requests only.
type regionalRelay struct {
	origin   string
	relay    *regional.Relay
	srv      *httptest.Server
	delay    atomic.Int64
	refusing atomic.Bool
	stopped  sync.Once
	// conns are the connections the relay accepted, for kill.
	mu    sync.Mutex
	conns []net.Conn
}

// newRegional starts a regional relay that holds first, then the edge's
// key.
func (h *harness) newRegional(first ...ed25519.PublicKey) *regionalRelay {
	h.t.Helper()
	g := &regionalRelay{srv: httptest.NewUnstartedServer(nil)}
	g.origin = "http://" + g.srv.Listener.Addr().String()
	g.relay = regional.New(regional.Config{Origin: g.origin, EdgeKeys: append(first, h.edgeKey().Public().(ed25519.PublicKey))})
	relayed := g.relay.Handler()
	g.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == edgeproto.PathRegionalInfo {
			time.Sleep(time.Duration(g.delay.Load()))
		} else if g.refusing.Load() {
			http.Error(w, `{"error":"connections refused by the test"}`, http.StatusServiceUnavailable)
			return
		}
		relayed.ServeHTTP(w, r)
	})
	g.srv.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			g.mu.Lock()
			g.conns = append(g.conns, c)
			g.mu.Unlock()
		}
	}
	g.srv.Start()
	h.t.Cleanup(g.stop)
	return g
}

// kill drops the relay's listener and every connection it holds at once,
// as a machine that loses power does.
func (g *regionalRelay) kill() {
	_ = g.srv.Listener.Close()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.conns {
		_ = c.Close()
	}
}

// stop drains the relay and closes it, as SIGTERM does.
func (g *regionalRelay) stop() {
	g.stopped.Do(func() {
		g.relay.Shutdown(context.Background())
		g.srv.Close()
	})
}

// waitRegional waits until s's status records a measurement ok accepts.
func waitRegional(t *testing.T, s *serverNode, what string, ok func(edgeagent.Regional) error) edgeagent.Regional {
	t.Helper()
	var r edgeagent.Regional
	eventually(t, what, func() error {
		st, _, err := s.state().Status()
		switch {
		case err != nil:
			return err
		case st.Regional == nil:
			return errors.New("not measured")
		}
		r = *st.Regional
		return ok(r)
	})
	return r
}

func chose(origin string) func(edgeagent.Regional) error {
	return func(r edgeagent.Regional) error {
		if r.Relay != origin {
			return fmt.Errorf("chose %q, times %+v", r.Relay, r.Times)
		}
		return nil
	}
}

// waitChosen waits until the edge counts, for each of its regional
// relays, the servers want names.
func waitChosen(t *testing.T, h *harness, want map[string]int) {
	t.Helper()
	eventually(t, fmt.Sprintf("servers by regional relay %v", want), func() error {
		got := map[string]int{}
		for _, g := range h.relay().Metrics().Regionals {
			got[g.Origin] = g.Servers
		}
		if !maps.Equal(got, want) {
			return fmt.Errorf("%v", got)
		}
		return nil
	})
}

// listRegionals lists n new regional relays at h's edge, which it
// restarts, and waits until the edge's probe found them up. From then on
// the path to the edge is 300ms long for whoever measures it, so a server
// chooses a relay that answers faster. Each relay holds first, then the
// edge's key.
func (h *harness) listRegionals(n int, first ...ed25519.PublicKey) []*regionalRelay {
	h.t.Helper()
	var relays []*regionalRelay
	for range n {
		g := h.newRegional(first...)
		relays = append(relays, g)
		h.regionals = append(h.regionals, g.origin)
	}
	h.stopEdge()
	h.startEdge()
	eventually(h.t, "the edge finding its regional relays up", func() error {
		for _, g := range h.relay().Metrics().Regionals {
			if g.State != relay.RegionalUp {
				return fmt.Errorf("%+v", g)
			}
		}
		return nil
	})
	h.proxy.mu.Lock()
	h.proxy.infoDelay = 300 * time.Millisecond
	h.proxy.mu.Unlock()
	return relays
}

// TestServersChooseTheFastestRegionalRelay lists two regional relays,
// near and far, and starts a server while the path to far is slow, then
// another while the path to near is: each chooses the relay that answers
// it fastest, the edge counts one server on each, and a connection to
// each server goes through the relay it chose. Once near stops, the
// servers' next measurement, at their next control connection, chooses
// far, and the edge's probe finds near down.
func TestServersChooseTheFastestRegionalRelay(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	relays := h.listRegionals(2)
	near, far := relays[0], relays[1]

	// Every path is slow but the one to the relay each server should
	// choose; the edge's is 300ms.
	far.delay.Store(int64(700 * time.Millisecond))
	a := h.newServer(edgeproto.PolicyAccount)
	waitRegional(t, a, "server a choosing near", chose(near.origin))
	near.delay.Store(int64(700 * time.Millisecond))
	far.delay.Store(0)
	b := h.newServer(edgeproto.PolicyAccount)
	r := waitRegional(t, b, "server b choosing far", chose(far.origin))
	if len(r.Times) != 3 || r.Times[0].Origin != h.relayURL || r.Times[1].Origin != near.origin || r.Times[2].Origin != far.origin ||
		r.Times[0].Took < 300*time.Millisecond || r.Times[1].Took < 700*time.Millisecond {
		t.Fatalf("server b's measurement %+v", r)
	}
	waitChosen(t, h, map[string]int{near.origin: 1, far.origin: 1})

	al := h.login(alice)[0]
	h.claimServer(al, a)
	h.claimServer(al, b)
	h.dialThrough(al, a, near)
	if n := far.relay.Metrics().BytesRelayed; n != 0 {
		t.Fatalf("far relayed %d bytes of a connection to the server that chose near", n)
	}
	h.dialThrough(al, b, far)

	near.stop()
	h.proxy.closeLinks()
	for _, s := range []*serverNode{a, b} {
		waitRegional(t, s, "server "+s.id+" leaving out the stopped relay", func(r edgeagent.Regional) error {
			if len(r.Times) != 3 || r.Times[1].Error == "" {
				return fmt.Errorf("times %+v", r.Times)
			}
			return chose(far.origin)(r)
		})
	}
	waitChosen(t, h, map[string]int{near.origin: 0, far.origin: 2})
	eventually(t, "the edge's probes finding near down and far up", func() error {
		if g := h.relay().Metrics().Regionals; g[0].State != relay.RegionalDown || g[0].Reason == "" || g[1].State != relay.RegionalUp {
			return fmt.Errorf("%+v", g)
		}
		return nil
	})
}

// TestOlderServersIgnoreRegionalRelays enrolls servers that send no Home,
// as builds before regional relays do, at the oldest protocol version the
// edge accepts and at its own, with an edge that lists a relay: each
// enrolls, stays and counts under no relay. The servers here decode the
// ready with this build; an older build ignores regional_relays because
// its decoder, encoding/json since the first edge release, skips members
// it does not know.
func TestOlderServersIgnoreRegionalRelays(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	g := h.newRegional()
	h.stopEdge()
	h.regionals = []string{g.origin}
	h.startEdge()
	for _, v := range []int{edgeproto.MinVersion, edgeproto.Version} {
		from := h.proxy.mark()
		old, err := h.enrollRaw(v)
		if err != nil {
			t.Fatalf("server at version %d: %v", v, err)
		}
		h.proxy.await(t, "a ready listing the relay", from, func(e logEntry) bool {
			r, ok := e.msg.(edgeproto.Ready)
			return ok && slices.Equal(r.RegionalRelays, []string{g.origin})
		})
		old.send(edgeproto.Ping{})
		for {
			if _, ok := old.read().(edgeproto.Pong); ok {
				break
			}
		}
	}
	m := h.relay().Metrics()
	if m.UnclaimedServers != 2 || len(m.Regionals) != 1 || m.Regionals[0].Servers != 0 {
		t.Fatalf("older servers: %d unclaimed, regional relays %+v", m.UnclaimedServers, m.Regionals)
	}
}

// TestServerWithoutRegionalRelays runs a server against an edge that
// lists no regional relay: it measures nothing, sends no Home and connects
// as before.
func TestServerWithoutRegionalRelays(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	h.mustDial(al, s)
	h.proxy.mu.Lock()
	for _, e := range h.proxy.log {
		if _, ok := e.msg.(edgeproto.Home); ok {
			t.Errorf("server %s sent %+v", e.serverID, e.msg)
		}
	}
	h.proxy.mu.Unlock()
	if st, _, err := s.state().Status(); err != nil || !st.Connected || st.Regional != nil {
		t.Fatalf("status %+v, %v", st, err)
	}
	if m := h.relay().Metrics(); m.Regionals != nil {
		t.Fatalf("regional relays of an edge that lists none: %+v", m.Regionals)
	}
}
