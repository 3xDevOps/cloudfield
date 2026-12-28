package regional

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/cloudfield-ai/cloudfield/internal/edge/addrlimit"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// testOrigin is the relay's origin: requests to the test server, on
// 127.0.0.1 at another port, name its host.
const testOrigin = "http://127.0.0.1:8080"

type env struct {
	r   *Relay
	key ed25519.PrivateKey
	url string
}

// newEnv starts a relay that holds first, then the env's key.
func newEnv(t *testing.T, first ...ed25519.PublicKey) *env {
	t.Helper()
	key := newKey(t)
	r := New(Config{Origin: testOrigin, EdgeKeys: append(first, key.Public().(ed25519.PublicKey))})
	r.attachDeadline = 5 * time.Second
	srv := httptest.NewServer(r.Handler())
	t.Cleanup(srv.Close)
	return &env{r: r, key: key, url: srv.URL}
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func (e *env) pass(t *testing.T, key ed25519.PrivateKey, relay, conn, side string) string {
	t.Helper()
	now := time.Now()
	signed, err := edgeproto.SignRegionalPass(key, edgeproto.RegionalPass{Relay: relay, ConnID: conn, Side: side, IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// dial attaches side of conn with a pass of the edge's key.
func (e *env) dial(t *testing.T, conn, side string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	return e.dialWith(t, conn, e.pass(t, e.key, testOrigin, conn, side))
}

func (e *env) dialWith(t *testing.T, conn, pass string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	h := http.Header{}
	if pass != "" {
		h.Set("Authorization", "Bearer "+pass)
	}
	ws, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(e.url, "http")+edgeproto.RegionalConnPath(conn), &websocket.DialOptions{HTTPHeader: h})
	if err == nil {
		t.Cleanup(func() { _ = ws.CloseNow() })
	}
	return ws, resp, err
}

// refused wants a dial refused with status and an error body holding text.
func refused(t *testing.T, what string, resp *http.Response, err error, status int, text string) {
	t.Helper()
	if err == nil || resp == nil || resp.StatusCode != status {
		t.Fatalf("%s: %v %v, want %d", what, resp, err, status)
	}
	var body edgeproto.ErrorBody
	if derr := json.NewDecoder(resp.Body).Decode(&body); derr != nil || !strings.Contains(body.Error, text) {
		t.Fatalf("%s: body %+v, %v, want %q", what, body, derr, text)
	}
}

func netConn(ws *websocket.Conn) net.Conn {
	return websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
}

// exchange sends a message each way between a and b.
func exchange(t *testing.T, a, b net.Conn) {
	t.Helper()
	for _, dir := range []struct {
		from, to net.Conn
		msg      string
	}{{a, b, "SSH-2.0-client\r\n"}, {b, a, "SSH-2.0-server\r\n"}} {
		if _, err := dir.from.Write([]byte(dir.msg)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(dir.msg))
		if _, err := io.ReadFull(dir.to, got); err != nil || string(got) != dir.msg {
			t.Fatalf("read %q, %v, want %q", got, err, dir.msg)
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPairsEitherOrder pairs the two sides whichever arrives first, copies
// both ways, counts the bytes and closes the server side when the client
// side ends.
func TestPairsEitherOrder(t *testing.T) {
	for _, serverFirst := range []bool{true, false} {
		e := newEnv(t)
		conn := edgeproto.NewConnID()
		var server, client *websocket.Conn
		if serverFirst {
			var err error
			if server, _, err = e.dial(t, conn, edgeproto.SideServer); err != nil {
				t.Fatal(err)
			}
			if client, _, err = e.dial(t, conn, edgeproto.SideClient); err != nil {
				t.Fatal(err)
			}
		} else {
			dialed, pass := make(chan error, 1), e.pass(t, e.key, testOrigin, conn, edgeproto.SideClient)
			go func() {
				var err error
				client, _, err = e.dialWith(t, conn, pass)
				dialed <- err
			}()
			eventually(t, "the client side waits", func() bool { return e.r.Metrics().Waiting == 1 })
			var err error
			if server, _, err = e.dial(t, conn, edgeproto.SideServer); err != nil {
				t.Fatal(err)
			}
			if err = <-dialed; err != nil {
				t.Fatal(err)
			}
		}
		if m := e.r.Metrics(); m.Splices != 1 || m.Waiting != 0 {
			t.Fatalf("server first %v: paired metrics %+v", serverFirst, m)
		}
		s, c := netConn(server), netConn(client)
		exchange(t, c, s)
		eventually(t, "both messages are counted", func() bool { return e.r.Metrics().BytesRelayed == uint64(2*len("SSH-2.0-client\r\n")) })
		_ = c.Close()
		if _, err := s.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("server first %v: server side read %v after the client side closed, want EOF", serverFirst, err)
		}
		eventually(t, "the link is gone", func() bool { m := e.r.Metrics(); return m.Splices == 0 && m.Waiting == 0 })
	}
}

func TestClientWithoutServerGets504(t *testing.T) {
	e := newEnv(t)
	e.r.attachDeadline = 200 * time.Millisecond
	_, resp, err := e.dial(t, edgeproto.NewConnID(), edgeproto.SideClient)
	refused(t, "client side alone", resp, err, http.StatusGatewayTimeout, string(edgeproto.RefusalNotAttached))
	if got := e.r.Metrics().Refusals[string(edgeproto.RefusalNotAttached)]; got != 1 {
		t.Fatalf("refusals counted %d, want 1", got)
	}
}

func TestServerWithoutClientIsClosed(t *testing.T) {
	e := newEnv(t)
	e.r.attachDeadline = 200 * time.Millisecond
	server, _, err := e.dial(t, edgeproto.NewConnID(), edgeproto.SideServer)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = server.Read(t.Context())
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation || !strings.Contains(err.Error(), clientMissing) {
		t.Fatalf("parked server side read %v, want a close with %q", err, clientMissing)
	}
	eventually(t, "the link is gone", func() bool { return e.r.Metrics().Waiting == 0 })
}

func TestOneSocketPerSide(t *testing.T) {
	e := newEnv(t)
	conn := edgeproto.NewConnID()
	if _, _, err := e.dial(t, conn, edgeproto.SideServer); err != nil {
		t.Fatal(err)
	}
	_, resp, err := e.dial(t, conn, edgeproto.SideServer)
	refused(t, "second server side", resp, err, http.StatusTooManyRequests, "the server side of connection "+conn+" is at this relay already")
	if _, _, err = e.dial(t, conn, edgeproto.SideClient); err != nil {
		t.Fatal(err)
	}
	_, resp, err = e.dial(t, conn, edgeproto.SideClient)
	refused(t, "second client side", resp, err, http.StatusTooManyRequests, "the client side of connection "+conn+" is at this relay already")
	if got := e.r.Metrics().Refusals[string(edgeproto.RefusalConnLimit)]; got != 2 {
		t.Fatalf("refusals counted %d, want 2", got)
	}
}

func TestPassRefused(t *testing.T) {
	e := newEnv(t)
	conn := edgeproto.NewConnID()
	otherKey := newKey(t)
	for _, tt := range []struct {
		name, pass, want string
	}{
		{"no pass", "", "pass refused: send the pass as Authorization: Bearer <pass>"},
		{"another key", e.pass(t, otherKey, testOrigin, conn, edgeproto.SideServer), "pass refused: regional pass: " + edgeproto.ErrGrantSignature.Error()},
		{"another relay", e.pass(t, e.key, "https://relay2.example", conn, edgeproto.SideServer),
			"pass refused: " + edgeproto.ErrPassScope.Error() + ": it names the relay https://relay2.example, this is " + testOrigin},
		{"another connection", e.pass(t, e.key, testOrigin, edgeproto.NewConnID(), edgeproto.SideServer), "pass refused: " + edgeproto.ErrPassScope.Error()},
	} {
		_, resp, err := e.dialWith(t, conn, tt.pass)
		refused(t, tt.name, resp, err, http.StatusForbidden, tt.want)
	}
	if got := e.r.Metrics().Refusals["pass refused"]; got != 4 {
		t.Fatalf("refusals counted %d, want 4", got)
	}
}

// TestTwoKeys runs a relay that holds keys a and b, as during a change of
// the edge's key: it pairs a side passed under a with one passed under b,
// refuses a pass of a third key and one of a for another relay, and lists
// both keys in its info, a first.
func TestTwoKeys(t *testing.T) {
	a, c := newKey(t), newKey(t)
	e := newEnv(t, a.Public().(ed25519.PublicKey))
	conn := edgeproto.NewConnID()
	for _, tt := range []struct {
		name, pass, want string
	}{
		{"a third key", e.pass(t, c, testOrigin, conn, edgeproto.SideServer), "pass refused: regional pass: " + edgeproto.ErrGrantSignature.Error()},
		{"the first key, another relay", e.pass(t, a, "https://relay2.example", conn, edgeproto.SideServer),
			"pass refused: " + edgeproto.ErrPassScope.Error() + ": it names the relay https://relay2.example, this is " + testOrigin},
		{"the second key, another connection", e.pass(t, e.key, testOrigin, edgeproto.NewConnID(), edgeproto.SideServer), "pass refused: " + edgeproto.ErrPassScope.Error()},
	} {
		_, resp, err := e.dialWith(t, conn, tt.pass)
		refused(t, tt.name, resp, err, http.StatusForbidden, tt.want)
	}
	server, _, err := e.dialWith(t, conn, e.pass(t, a, testOrigin, conn, edgeproto.SideServer))
	if err != nil {
		t.Fatalf("server side passed under the first key: %v", err)
	}
	client, _, err := e.dial(t, conn, edgeproto.SideClient)
	if err != nil {
		t.Fatalf("client side passed under the second key: %v", err)
	}
	exchange(t, netConn(client), netConn(server))

	resp, err := http.Get(e.url + edgeproto.PathRegionalInfo)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	var info edgeproto.RegionalInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	fa, fb := edgeproto.EdgeKeyFingerprint(a.Public().(ed25519.PublicKey)), edgeproto.EdgeKeyFingerprint(e.key.Public().(ed25519.PublicKey))
	if info.Fingerprint != fa || !slices.Equal(info.Fingerprints, []string{fa, fb}) {
		t.Fatalf("info lists %q and %q, want %s first, then %s", info.Fingerprint, info.Fingerprints, fa, fb)
	}
}

// TestOtherHostsAreMisdirected serves the relay's paths on its own host
// only, and /healthz on any.
func TestOtherHostsAreMisdirected(t *testing.T) {
	e := newEnv(t)
	get := func(host, path string) (int, string) {
		req, err := http.NewRequest(http.MethodGet, e.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close() //nolint:errcheck // test
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, body := get("edge.example.test", edgeproto.PathRegionalInfo); code != http.StatusMisdirectedRequest ||
		!strings.Contains(body, `this regional relay serves http://127.0.0.1:8080, not the host "edge.example.test"`) {
		t.Fatalf("info on another host: %d %s", code, body)
	}
	if code, body := get("edge.example.test", "/healthz"); code != http.StatusOK || body != "ok\n" {
		t.Fatalf("healthz on another host: %d %s", code, body)
	}
	if code, _ := get("127.0.0.1:8080", edgeproto.PathRegionalInfo); code != http.StatusOK {
		t.Fatalf("info on the relay's host: %d", code)
	}
}

func TestInfo(t *testing.T) {
	e := newEnv(t)
	e.r.bytes.Store(4242)
	resp, err := http.Get(e.url + edgeproto.PathRegionalInfo)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	var info edgeproto.RegionalInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	fp := edgeproto.EdgeKeyFingerprint(e.key.Public().(ed25519.PublicKey))
	if info.Origin != testOrigin || info.Fingerprint != fp || !slices.Equal(info.Fingerprints, []string{fp}) ||
		info.Release == "" || info.Draining || info.RelayedBytes != 4242 || time.Since(info.Time).Abs() > time.Minute ||
		resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("info %+v, Cache-Control %q", info, resp.Header.Get("Cache-Control"))
	}
}

// TestShutdown refuses new sides and closes waiting ones at once, and
// closes a live copy as going away once its grace is over.
func TestShutdown(t *testing.T) {
	e := newEnv(t)
	live := edgeproto.NewConnID()
	server, _, err := e.dial(t, live, edgeproto.SideServer)
	if err != nil {
		t.Fatal(err)
	}
	client, _, err := e.dial(t, live, edgeproto.SideClient)
	if err != nil {
		t.Fatal(err)
	}
	parked, _, err := e.dial(t, edgeproto.NewConnID(), edgeproto.SideServer)
	if err != nil {
		t.Fatal(err)
	}
	waiting, alone := make(chan *http.Response, 1), edgeproto.NewConnID()
	pass := e.pass(t, e.key, testOrigin, alone, edgeproto.SideClient)
	go func() {
		_, resp, _ := e.dialWith(t, alone, pass)
		waiting <- resp
	}()
	eventually(t, "two sides wait", func() bool { return e.r.Metrics().Waiting == 2 })

	stopped, begin := make(chan time.Time, 1), time.Now()
	go func() {
		e.r.Shutdown(context.Background())
		stopped <- time.Now()
	}()
	if _, _, err = parked.Read(t.Context()); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("parked server side read %v, want going away", err)
	}
	if resp := <-waiting; resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("waiting client side: %v, want 503", resp)
	}
	_, resp, err := e.dial(t, edgeproto.NewConnID(), edgeproto.SideServer)
	refused(t, "a side while draining", resp, err, http.StatusServiceUnavailable, stopping)
	if !e.r.Metrics().Draining {
		t.Fatal("metrics do not say draining")
	}

	exchange(t, netConn(client), netConn(server))
	closed := make(chan error, 2)
	for _, side := range []*websocket.Conn{client, server} {
		go func() {
			_, _, err := side.Read(t.Context())
			closed <- err
		}()
	}
	for range 2 {
		if err := <-closed; websocket.CloseStatus(err) != websocket.StatusGoingAway {
			t.Fatalf("live copy read %v, want going away", err)
		}
	}
	if took := (<-stopped).Sub(begin); took < copyGrace {
		t.Fatalf("Shutdown returned after %s, before the grace of %s", took, copyGrace)
	}
}

// TestAddressCap closes a connection past its address block's limit as
// soon as it is accepted.
func TestAddressCap(t *testing.T) {
	e := newEnv(t)
	e.r.addrs = addrlimit.New(1)
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: e.r.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(e.r.Listener(inner)) }()
	t.Cleanup(func() { _ = srv.Close() })
	first, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if _, err = http.Get("http://" + inner.Addr().String() + "/healthz"); err == nil {
		t.Fatal("a second connection from one address was served")
	}
	if got := e.r.Metrics().Refusals["too many connections from one address"]; got != 1 {
		t.Fatalf("refusals counted %d, want 1", got)
	}
}

// TestCopyBackpressure stops reading a side whose peer does not read
// instead of buffering.
func TestCopyBackpressure(t *testing.T) {
	r := New(Config{Origin: testOrigin, EdgeKeys: []ed25519.PublicKey{newKey(t).Public().(ed25519.PublicKey)}})
	src, srcPeer := net.Pipe()
	dst, dstPeer := net.Pipe()
	piped := make(chan struct{})
	go func() {
		r.pipe(dst, src)
		close(piped)
	}()
	var written atomic.Int64
	go func() {
		chunk := make([]byte, 1024)
		for {
			n, err := srcPeer.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	// Nobody reads dstPeer.
	var last int64 = -1
	for {
		time.Sleep(50 * time.Millisecond)
		n := written.Load()
		if n == last {
			break
		}
		last = n
	}
	if last > copyBufferSize {
		t.Fatalf("relay took %d bytes with a stalled reader, bound %d", last, copyBufferSize)
	}
	if _, err := io.ReadFull(dstPeer, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	_ = src.Close()
	_ = dstPeer.Close()
	<-piped
	if got := r.Metrics().BytesRelayed; got < 1024 {
		t.Fatalf("relayed %d bytes, want at least the 1024 read", got)
	}
}
