package edgeclient

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/edge/regional"
)

// What the server says first, through the edge or through the regional
// relay, before it echoes.
const (
	viaEdge  = "via edge\n"
	viaRelay = "via relay\n"
)

// regionalWorld is a fake edge, a real regional relay that trusts the
// edge's key, and the server behind both. route decides the edge's answer
// to a connect request, and splices it to the server when it answers
// nothing; by default it names the relay to a client that asks for one.
type regionalWorld struct {
	t      *testing.T
	edge   *fakeEdge
	relay  string
	key    ed25519.PrivateKey
	client *Client
	token  string

	mu    sync.Mutex
	route func(w http.ResponseWriter, asked bool) bool
	// asked is, per connect request, whether it asked for a regional relay.
	asked []bool
	// atRelay is every request the relay received, as it arrived.
	atRelay []string
}

func newRegionalWorld(t *testing.T) *regionalWorld {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w := &regionalWorld{t: t, edge: newFakeEdge(t), key: key}
	w.route = w.toRelay
	srv := httptest.NewUnstartedServer(nil)
	w.relay = "http://" + srv.Listener.Addr().String()
	relay := regional.New(regional.Config{Origin: w.relay, EdgeKeys: []ed25519.PublicKey{key.Public().(ed25519.PublicKey)}}).Handler()
	srv.Config.Handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		dump, _ := httputil.DumpRequest(r, false)
		w.mu.Lock()
		w.atRelay = append(w.atRelay, string(dump))
		w.mu.Unlock()
		relay.ServeHTTP(rw, r)
	})
	srv.Start()
	t.Cleanup(srv.Close)
	w.edge.mux.HandleFunc("GET "+edgeproto.PathConnect, w.connect)
	w.edge.mux.HandleFunc("GET "+edgeproto.PathClaimConnect, w.connect)
	w.client = newTestClient(t, w.edge)
	w.token = signIn(t, w.client)
	t.Cleanup(func() {
		for _, req := range w.relayRequests() {
			if strings.Contains(req, w.token) {
				t.Errorf("the regional relay received the device token:\n%s", req)
			}
		}
	})
	return w
}

func (w *regionalWorld) connect(rw http.ResponseWriter, r *http.Request) {
	asked := r.Header.Get(edgeproto.HeaderRegionalRelay) == edgeproto.RegionalRelayAccept
	w.mu.Lock()
	w.asked = append(w.asked, asked)
	route := w.route
	w.mu.Unlock()
	if route(rw, asked) {
		return
	}
	ws, err := websocket.Accept(rw, r, nil)
	if err == nil {
		serve(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), viaEdge)
	}
}

func (w *regionalWorld) setRoute(route func(w http.ResponseWriter, asked bool) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.route = route
}

func (w *regionalWorld) askedSoFar() []bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.asked)
}

func (w *regionalWorld) relayRequests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.atRelay)
}

// toRelay names the relay to a client that asks for one, and attaches the
// server's side there with a pass of its own.
func (w *regionalWorld) toRelay(rw http.ResponseWriter, asked bool) bool {
	if !asked {
		return false
	}
	id := edgeproto.NewConnID()
	go w.attach(id, w.pass(w.key, w.relay, id, edgeproto.SideServer), func(nc net.Conn) { serve(nc, viaRelay) })
	answerRoute(rw, w.relay, w.pass(w.key, w.relay, id, edgeproto.SideClient))
	return true
}

// routeTo names relay to a client that asks for one, with a client pass
// the edge's key signed for it.
func (w *regionalWorld) routeTo(relay string) func(http.ResponseWriter, bool) bool {
	return func(rw http.ResponseWriter, asked bool) bool {
		if asked {
			answerRoute(rw, relay, w.pass(w.key, relay, edgeproto.NewConnID(), edgeproto.SideClient))
		}
		return asked
	}
}

// attach plays the server's side of the connection id at the relay with
// server, or with none drops the socket at once.
func (w *regionalWorld) attach(id, pass string, server func(net.Conn)) {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+pass)
	ws, _, err := websocket.Dial(context.Background(), w.relay+edgeproto.RegionalConnPath(id), &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		return
	}
	if server == nil {
		_ = ws.CloseNow()
		return
	}
	server(websocket.NetConn(context.Background(), ws, websocket.MessageBinary))
}

func (w *regionalWorld) pass(key ed25519.PrivateKey, relay, id, side string) string {
	now := time.Now()
	signed, err := edgeproto.SignRegionalPass(key, edgeproto.RegionalPass{Relay: relay, ConnID: id, Side: side, IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)})
	if err != nil {
		w.t.Error(err)
	}
	return signed
}

// failedAt is when the stored sign-in says a regional relay last failed.
func (w *regionalWorld) failedAt() time.Time {
	w.t.Helper()
	s, err := w.client.session()
	if err != nil {
		w.t.Fatal(err)
	}
	return s.RegionalFailed
}

// answerRoute answers a connect request as an edge that routes it through
// relay does.
func answerRoute(rw http.ResponseWriter, relay, pass string) {
	rw.Header().Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
	rw.Header().Set(edgeproto.HeaderRegionalRelay, relay)
	rw.Header().Set(edgeproto.HeaderRegionalPass, pass)
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(http.StatusOK)
}

// serve plays the server on nc: it says hello, then echoes.
func serve(nc net.Conn, hello string) {
	defer func() { _ = nc.Close() }()
	if _, err := io.WriteString(nc, hello); err == nil {
		_, _ = io.Copy(nc, nc)
	}
}

// hello is the first line the server sent on nc.
func hello(t *testing.T, nc net.Conn) string {
	t.Helper()
	_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(nc).ReadString('\n')
	if err != nil {
		t.Fatalf("read the server's hello: %v", err)
	}
	_ = nc.SetReadDeadline(time.Time{})
	return line
}

// closedOrigin is a loopback origin nothing listens on.
func closedOrigin(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + l.Addr().String()
	_ = l.Close()
	return origin
}

// stalledOrigin is a loopback origin with scheme that accepts connections
// and never answers.
func stalledOrigin(t *testing.T, scheme string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	return scheme + "://" + l.Addr().String()
}

func TestDialFollowsTheEdgeToARegionalRelay(t *testing.T) {
	w := newRegionalWorld(t)
	nc, err := w.client.Dial(t.Context(), testServerID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nc.Close() }()
	if got := hello(t, nc); got != viaRelay {
		t.Fatalf("the server said %q, want %q", got, viaRelay)
	}
	if _, err = nc.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err = io.ReadFull(nc, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo through the relay = %q, %v", buf, err)
	}
	if nc.Fallback != nil {
		t.Fatalf("Fallback = %v after the relay carried the connection", nc.Fallback)
	}
	if got, want := nc.RemoteAddr().String(), strings.TrimPrefix(w.relay, "http://"); got != want {
		t.Fatalf("RemoteAddr = %s, want the relay %s", got, want)
	}
	if got := w.askedSoFar(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("connect requests asked for a relay: %v, want [true]", got)
	}
	var withPass int
	for _, req := range w.relayRequests() {
		if strings.Contains(req, "Authorization: Bearer ") {
			withPass++
		}
	}
	if withPass != 2 {
		t.Fatalf("the relay saw %d requests with a pass, want the server's and the client's", withPass)
	}

	claim, err := w.client.DialClaim(t.Context(), testServerID)
	if err != nil {
		t.Fatal(err)
	}
	_ = claim.Close()
	if got := w.askedSoFar(); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("connect requests asked for a relay: %v, want a claim not to ask", got)
	}
}

// An answer is a route only as a 200 with the edge's protocol version, a
// relay origin the client may dial, and a pass. Anything else is the
// refusal it is today, with no fallback and nothing sent to a relay.
func TestRouteNeedsTheVersionAnOriginAndAPass(t *testing.T) {
	for name, edit := range map[string]func(h http.Header){
		"a bare 200":                     func(h http.Header) { clear(h) },
		"no protocol version":            func(h http.Header) { h.Del(edgeproto.HeaderVersion) },
		"no relay":                       func(h http.Header) { h.Del(edgeproto.HeaderRegionalRelay) },
		"no pass":                        func(h http.Header) { h.Del(edgeproto.HeaderRegionalPass) },
		"a relay that is not an origin":  func(h http.Header) { h.Set(edgeproto.HeaderRegionalRelay, "relay.example") },
		"plain http to a host elsewhere": func(h http.Header) { h.Set(edgeproto.HeaderRegionalRelay, "http://relay.example") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newRegionalWorld(t)
			w.setRoute(func(rw http.ResponseWriter, asked bool) bool {
				h := http.Header{}
				h.Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
				h.Set(edgeproto.HeaderRegionalRelay, w.relay)
				h.Set(edgeproto.HeaderRegionalPass, w.pass(w.key, w.relay, edgeproto.NewConnID(), edgeproto.SideClient))
				edit(h)
				for k, v := range h {
					rw.Header()[k] = v
				}
				rw.WriteHeader(http.StatusOK)
				return true
			})
			_, err := w.client.Dial(t.Context(), testServerID)
			var refused *RefusedError
			if !errors.As(err, &refused) || refused.Status != http.StatusOK {
				t.Fatalf("Dial = %v, want the 200 refused", err)
			}
			if got := w.askedSoFar(); len(got) != 1 {
				t.Fatalf("the edge saw %d connect requests, want 1", len(got))
			}
			if got := w.relayRequests(); len(got) != 0 {
				t.Fatalf("the relay saw %d requests, want none", len(got))
			}
			if !w.failedAt().IsZero() {
				t.Fatal("a refusal was recorded as a relay failure")
			}
		})
	}
}

// A compromised edge must not make a client on a real edge dial plain
// http, which reaches services on this machine.
func TestRouteOverPlainHTTPOnlyFromALoopbackEdge(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}}
	resp.Header.Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
	resp.Header.Set(edgeproto.HeaderRegionalPass, "pass")
	for _, tc := range []struct {
		edge, relay string
		ok          bool
	}{
		{"https://edge.example", "https://relay.example", true},
		{"https://edge.example", "http://127.0.0.1:8080", false},
		{"http://127.0.0.1:9000", "http://127.0.0.1:8080", true},
	} {
		c, err := New(t.TempDir(), tc.edge)
		if err != nil {
			t.Fatal(err)
		}
		resp.Header.Set(edgeproto.HeaderRegionalRelay, tc.relay)
		if _, ok := c.routeOf(resp); ok != tc.ok {
			t.Errorf("edge %s naming relay %s: route %v, want %v", tc.edge, tc.relay, ok, tc.ok)
		}
	}
}

// Whatever fails at the relay, the connection comes through the edge on
// the one more request that asks for no relay, Fallback names the relay,
// and the failure is recorded.
func TestRelayFailureFallsBackToTheEdgeOnce(t *testing.T) {
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		// route returns the relay it names and the edge's answers.
		route func(t *testing.T, w *regionalWorld) (string, func(http.ResponseWriter, bool) bool)
		want  string
	}{
		{"unreachable", func(t *testing.T, w *regionalWorld) (string, func(http.ResponseWriter, bool) bool) {
			relay := closedOrigin(t)
			return relay, w.routeTo(relay)
		}, "dial tcp"},
		{"pass refused", func(_ *testing.T, w *regionalWorld) (string, func(http.ResponseWriter, bool) bool) {
			return w.relay, func(rw http.ResponseWriter, asked bool) bool {
				if asked {
					answerRoute(rw, w.relay, w.pass(other, w.relay, edgeproto.NewConnID(), edgeproto.SideClient))
				}
				return asked
			}
		}, "pass refused"},
		{"server side gone", func(_ *testing.T, w *regionalWorld) (string, func(http.ResponseWriter, bool) bool) {
			return w.relay, func(rw http.ResponseWriter, asked bool) bool {
				if asked {
					id := edgeproto.NewConnID()
					w.attach(id, w.pass(w.key, w.relay, id, edgeproto.SideServer), nil)
					answerRoute(rw, w.relay, w.pass(w.key, w.relay, id, edgeproto.SideClient))
				}
				return asked
			}
		}, "ended the connection before the server sent anything"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRegionalWorld(t)
			relay, route := tc.route(t, w)
			w.setRoute(route)
			start := time.Now()
			nc, err := w.client.Dial(t.Context(), testServerID)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = nc.Close() }()
			if got := hello(t, nc); got != viaEdge {
				t.Fatalf("the server said %q, want %q", got, viaEdge)
			}
			if nc.Fallback == nil || !strings.Contains(nc.Fallback.Error(), "through a regional relay: "+HostOf(relay)) ||
				!strings.Contains(nc.Fallback.Error(), tc.want) {
				t.Fatalf("Fallback = %v, want the relay's failure: %s", nc.Fallback, tc.want)
			}
			if got := w.askedSoFar(); !slices.Equal(got, []bool{true, false}) {
				t.Fatalf("connect requests asked for a relay: %v, want [true false]", got)
			}
			if at := w.failedAt(); at.Before(start) || at.After(time.Now()) {
				t.Fatalf("recorded failure at %s, want between %s and now", at, start)
			}
		})
	}
}

// A relay's failure reaches the terminal even when the edge carries the
// connection, so the relay's text in it, here the name in its
// certificate, holds no control characters.
func TestRelayFailureCannotDriveTheTerminal(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"x\x1b]0;title\x07\x1b[31mred"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	relay := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	w := newRegionalWorld(t)
	w.setRoute(w.routeTo(relay))
	nc, err := w.client.Dial(t.Context(), testServerID)
	if err != nil {
		t.Fatal(err)
	}
	_ = nc.Close()
	if nc.Fallback == nil || !strings.Contains(nc.Fallback.Error(), "through a regional relay: "+HostOf(relay)) {
		t.Fatalf("Fallback = %v, want the relay's failure", nc.Fallback)
	}
	if got := nc.Fallback.Error(); got != Clean(got) {
		t.Fatalf("Fallback = %q, want control characters replaced", got)
	}
}

// A relay that stalls costs relayLimit, or relayStageTimeout in the TLS
// handshake, not the edge's own timeouts, before the connection falls
// back, and the failure says where it stalled.
func TestStalledRelayFallsBackAtItsLimit(t *testing.T) {
	silent := func(_ *testing.T, w *regionalWorld) func(http.ResponseWriter, bool) bool {
		return func(rw http.ResponseWriter, asked bool) bool {
			if asked {
				id := edgeproto.NewConnID()
				go w.attach(id, w.pass(w.key, w.relay, id, edgeproto.SideServer), func(nc net.Conn) { _, _ = io.Copy(io.Discard, nc) })
				answerRoute(rw, w.relay, w.pass(w.key, w.relay, id, edgeproto.SideClient))
			}
			return asked
		}
	}
	for _, tc := range []struct {
		name  string
		limit time.Duration
		// after is how long the relay's part should take.
		after time.Duration
		route func(t *testing.T, w *regionalWorld) func(http.ResponseWriter, bool) bool
		want  string
	}{
		{"never answers", 500 * time.Millisecond, 500 * time.Millisecond, func(t *testing.T, w *regionalWorld) func(http.ResponseWriter, bool) bool {
			return w.routeTo(stalledOrigin(t, "http"))
		}, "context deadline exceeded"},
		{"passes nothing from the server", 500 * time.Millisecond, 500 * time.Millisecond, silent, "passed nothing from the server within"},
		{"stalls the TLS handshake", relayLimit, relayStageTimeout, func(t *testing.T, w *regionalWorld) func(http.ResponseWriter, bool) bool {
			return w.routeTo(stalledOrigin(t, "https"))
		}, "TLS handshake timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func(limit time.Duration) { relayLimit = limit }(relayLimit)
			relayLimit = tc.limit
			w := newRegionalWorld(t)
			w.setRoute(tc.route(t, w))
			start := time.Now()
			nc, err := w.client.Dial(t.Context(), testServerID)
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = nc.Close() }()
			if got := hello(t, nc); got != viaEdge {
				t.Fatalf("the server said %q, want %q", got, viaEdge)
			}
			if nc.Fallback == nil || !strings.Contains(nc.Fallback.Error(), tc.want) {
				t.Fatalf("Fallback = %v, want the relay's failure: %s", nc.Fallback, tc.want)
			}
			if took < tc.after || took > tc.after+3*time.Second {
				t.Fatalf("Dial took %s, want about %s", took, tc.after)
			}
		})
	}
}

// The request that falls back asks for no relay, so a second route is the
// refusal it is today: one fallback, never a loop.
func TestFallbackFollowsNoSecondRoute(t *testing.T) {
	w := newRegionalWorld(t)
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w.setRoute(func(rw http.ResponseWriter, _ bool) bool {
		answerRoute(rw, w.relay, w.pass(other, w.relay, edgeproto.NewConnID(), edgeproto.SideClient))
		return true
	})
	_, err = w.client.Dial(t.Context(), testServerID)
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.Status != http.StatusOK || !strings.Contains(err.Error(), "pass refused") {
		t.Fatalf("Dial = %v, want the second route refused after the relay's failure", err)
	}
	if got := w.askedSoFar(); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("connect requests asked for a relay: %v, want [true false]", got)
	}
	if got := w.relayRequests(); len(got) != 1 {
		t.Fatalf("the relay saw %d requests, want 1", len(got))
	}
}

func TestEdgeRefusalIsNotRetried(t *testing.T) {
	w := newRegionalWorld(t)
	w.setRoute(func(rw http.ResponseWriter, _ bool) bool {
		writeJSON(rw, edgeproto.RefusalNotMember.Status(), edgeproto.ErrorBody{Error: string(edgeproto.RefusalNotMember)})
		return true
	})
	if _, err := w.client.Dial(t.Context(), testServerID); !errors.Is(err, edgeproto.RefusalNotMember) {
		t.Fatalf("Dial = %v, want the edge's refusal", err)
	}
	if got := w.askedSoFar(); len(got) != 1 {
		t.Fatalf("the edge saw %d connect requests after refusing, want 1", len(got))
	}
	if !w.failedAt().IsZero() {
		t.Fatal("the edge's refusal was recorded as a relay failure")
	}
}

// When the edge fails the fallback too, the error is the edge's, so a
// caller tells the layer from it, and it names the relay's failure first.
func TestRelayAndEdgeBothFail(t *testing.T) {
	w := newRegionalWorld(t)
	relay := closedOrigin(t)
	toRelay := w.routeTo(relay)
	w.setRoute(func(rw http.ResponseWriter, asked bool) bool {
		if !toRelay(rw, asked) {
			writeJSON(rw, edgeproto.RefusalNotAttached.Status(), edgeproto.ErrorBody{Error: string(edgeproto.RefusalNotAttached)})
		}
		return true
	})
	_, err := w.client.Dial(t.Context(), testServerID)
	if !errors.Is(err, edgeproto.RefusalNotAttached) || !strings.Contains(err.Error(), "through a regional relay: "+HostOf(relay)) {
		t.Fatalf("Dial = %v, want the edge's refusal after the relay's failure", err)
	}
	if w.failedAt().IsZero() {
		t.Fatal("the relay's failure was not recorded")
	}
}

// After a relay failure the client asks for no relay for regionalRetry,
// then asks again. A failure time ahead of the clock, as after the clock
// was set back, holds nothing back.
func TestRelayFailureIsRememberedForTheRetryInterval(t *testing.T) {
	w := newRegionalWorld(t)
	w.setRoute(w.routeTo(closedOrigin(t)))
	for range 2 {
		nc, err := w.client.Dial(t.Context(), testServerID)
		if err != nil {
			t.Fatal(err)
		}
		_ = nc.Close()
	}
	if got := w.askedSoFar(); !slices.Equal(got, []bool{true, false, false}) {
		t.Fatalf("connect requests asked for a relay: %v, want the second connection not to ask", got)
	}
	w.setRoute(w.toRelay)
	for _, at := range []time.Time{time.Now().Add(-regionalRetry), time.Now().Add(24 * time.Hour)} {
		if err := updateTokens(w.client.dir, func(f tokensFile) {
			e := f.Edges[w.client.origin]
			e.RegionalFailed = at
			f.Edges[w.client.origin] = e
		}); err != nil {
			t.Fatal(err)
		}
		nc, err := w.client.Dial(t.Context(), testServerID)
		if err != nil {
			t.Fatal(err)
		}
		got := hello(t, nc)
		_ = nc.Close()
		if got != viaRelay {
			t.Fatalf("with a failure recorded at %s the server said %q, want %q", at, got, viaRelay)
		}
	}
	if got := w.askedSoFar(); !slices.Equal(got, []bool{true, false, false, true, true}) {
		t.Fatalf("connect requests asked for a relay: %v, want the last two to ask again", got)
	}
}

// A caller that gives up while the relay is tried gets no fallback, the
// relay is not held to have failed, and a refusal the relay sent meanwhile
// is only text, so it cannot pass for the edge's.
func TestGivingUpDuringTheRelayIsNoFailure(t *testing.T) {
	// The refusal's body stays open, so the caller's deadline passes while
	// the client reads it.
	refusing := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set(edgeproto.HeaderVersion, strconv.Itoa(edgeproto.Version))
		rw.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(rw, `{"error":"pass refused"}`)
		rw.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(refusing.Close)
	for name, relay := range map[string]string{
		"while it says nothing":      stalledOrigin(t, "http"),
		"while its refusal comes in": refusing.URL,
	} {
		t.Run(name, func(t *testing.T) {
			w := newRegionalWorld(t)
			w.setRoute(w.routeTo(relay))
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := w.client.Dial(ctx, testServerID)
			var refused *RefusedError
			if errors.As(err, &refused) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Dial = %v, want the caller's deadline and no refusal", err)
			}
			if got := w.askedSoFar(); len(got) != 1 {
				t.Fatalf("the edge saw %d connect requests after the caller gave up, want 1", len(got))
			}
			if !w.failedAt().IsZero() {
				t.Fatal("the caller's giving up was recorded as a relay failure")
			}
		})
	}
}
