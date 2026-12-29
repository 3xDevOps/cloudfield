package egress

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type assistantProxy struct {
	p        *Proxy
	sock     string
	upstream *httptest.Server
	closer   io.Closer
	// hits counts the upstream's handshakes, and dials every dial the
	// proxy attempts.
	hits  *atomic.Int32
	dials *atomic.Int32
	// queries are the names looked up, and checked the addresses each
	// dial was allowed.
	mu      sync.Mutex
	queries []string
	checked [][]netip.Addr
	// answer, when set, answers lookups in place of publicAddr.
	answer func(host string) []netip.Addr
	// hold, when set, holds each dial until its context ends.
	hold chan struct{}
}

// publicAddr is the address every name resolves to unless answer says
// otherwise; a dial to it at port 443 reaches the upstream.
var publicAddr = netip.MustParseAddr("8.8.4.4")

// newAssistantProxy serves Claude Code's Assistant proxy for member m1 on
// a unix socket. The upstream answers with the request's Host and counts its
// handshakes.
func newAssistantProxy(t *testing.T) *assistantProxy {
	t.Helper()
	ap := &assistantProxy{hits: &atomic.Int32{}, dials: &atomic.Int32{}}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "upstream "+r.Host)
	}))
	upstream.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			ap.hits.Add(1)
		}
	}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	ap.upstream = upstream
	addr := upstream.Listener.Addr().String()
	ap.p = New(fakeNetwork{}, &fakeStore{}, &fakeBus{})
	ap.p.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		ap.mu.Lock()
		defer ap.mu.Unlock()
		ap.queries = append(ap.queries, host)
		if ap.answer != nil {
			return ap.answer(host), nil
		}
		return []netip.Addr{publicAddr}, nil
	}
	ap.p.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		ap.dials.Add(1)
		addrs, _ := ctx.Value(addrsKey{}).([]netip.Addr)
		ap.mu.Lock()
		ap.checked = append(ap.checked, addrs)
		hold := ap.hold
		ap.mu.Unlock()
		if hold != nil {
			<-ctx.Done()
			close(hold)
			return nil, ctx.Err()
		}
		if _, port, _ := net.SplitHostPort(address); port != "443" {
			return nil, fmt.Errorf("test dial to %s", address)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	ap.sock = ap.serve(t, "m1", "claude")
	return ap
}

// serve serves member's Assistant proxy for agent on ap's Proxy and
// returns its socket.
func (ap *assistantProxy) serve(t *testing.T, member domain.MemberID, agent string) string {
	t.Helper()
	// A unix socket address holds 108 bytes; t.TempDir can be longer.
	dir, err := os.MkdirTemp("", "eg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	closer, err := ap.p.ServeAssistant(dir, member, agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closer.Close() })
	if ap.closer == nil {
		ap.closer = closer
	}
	return filepath.Join(dir, AssistantSocket)
}

func (ap *assistantProxy) send(t *testing.T, request string) (*http.Response, string, net.Conn) {
	t.Helper()
	return sendOn(t, ap.sock, request)
}

func sendOn(t *testing.T, sock, request string) (*http.Response, string, net.Conn) {
	t.Helper()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err = io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: strings.Fields(request)[0]})
	if err != nil {
		t.Fatalf("%s: %v", strings.SplitN(request, "\r\n", 2)[0], err)
	}
	var body string
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		body = string(data)
	}
	return resp, body, conn
}

func (ap *assistantProxy) connect(t *testing.T, target string) (*http.Response, string, net.Conn) {
	t.Helper()
	return ap.send(t, fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target))
}

// handshake speaks TLS through an open tunnel and returns the upstream's
// answer to a GET.
func (ap *assistantProxy) handshake(conn net.Conn, cfg *tls.Config) (string, error) {
	cfg.RootCAs = ap.upstream.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	cfg.InsecureSkipVerify = true
	tc := tls.Client(conn, cfg)
	if err := tc.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	if err := tc.Handshake(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(tc, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", cfg.ServerName); err != nil {
		return "", err
	}
	resp, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

// assistantHosts are the hosts W-01 lets each agent reach, written out so
// a change to AssistantHosts fails here.
var assistantHosts = map[string][]string{
	"claude": {"api.anthropic.com", "platform.claude.com", "claude.ai"},
	"codex":  {"chatgpt.com", "api.openai.com", "auth.openai.com"},
}

func TestAssistantProxyTunnelsOnlyItsAgentsHosts(t *testing.T) {
	if !maps.EqualFunc(AssistantHosts, assistantHosts, slices.Equal) {
		t.Fatalf("AssistantHosts = %v, want %v", AssistantHosts, assistantHosts)
	}
	ap := newAssistantProxy(t)
	socks := map[string]string{"claude": ap.sock, "codex": ap.serve(t, "m2", "codex")}
	for agent, hosts := range assistantHosts {
		other := "codex"
		if agent == "codex" {
			other = "claude"
		}
		for _, host := range hosts {
			resp, body, conn := sendOn(t, socks[agent], fmt.Sprintf("CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n", host, host))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: CONNECT %s:443 = %s %q, want 200", agent, host, resp.Status, body)
			}
			if got, err := ap.handshake(conn, &tls.Config{ServerName: host}); err != nil || got != "upstream "+host {
				t.Errorf("%s: through the tunnel to %s = %q, %v", agent, host, got, err)
			}
		}
		want := fmt.Sprintf("the Assistant reaches only %s's hosts: %s", agent, strings.Join(hosts, ", "))
		targets := []string{hosts[0] + ":22", hosts[0] + ":80", "example.com:443"}
		for _, host := range assistantHosts[other] {
			targets = append(targets, host+":443")
		}
		for _, target := range targets {
			resp, body, _ := sendOn(t, socks[agent], fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target))
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "cloudfield: egress to "+target+" denied; "+want) {
				t.Errorf("%s: CONNECT %s = %s %q, want 403 naming %q", agent, target, resp.Status, body, want)
			}
		}
	}
	resp, body, conn := ap.connect(t, "API.Anthropic.com:443")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT API.Anthropic.com:443 = %s %q", resp.Status, body)
	}
	if got, err := ap.handshake(conn, &tls.Config{ServerName: "API.Anthropic.com"}); err != nil || got != "upstream API.Anthropic.com" {
		t.Errorf("a name in mixed case in both CONNECT and SNI = %q, %v; want it tunnelled", got, err)
	}
	if _, err := New(fakeNetwork{}, &fakeStore{}, &fakeBus{}).ServeAssistant(t.TempDir(), "m1", "gemini"); err == nil {
		t.Error("ServeAssistant served an agent with no host list")
	}
}

// chunkedConn writes one byte at a time, so a ClientHello arrives in many
// reads.
type chunkedConn struct{ net.Conn }

func (c chunkedConn) Write(b []byte) (int, error) {
	for i := range b {
		if _, err := c.Conn.Write(b[i : i+1]); err != nil {
			return i, err
		}
	}
	return len(b), nil
}

func TestAssistantProxyRequiresTheSNIToMatch(t *testing.T) {
	ap := newAssistantProxy(t)
	for _, sni := range []string{"example.com", "platform.claude.com", ""} {
		resp, body, conn := ap.connect(t, "api.anthropic.com:443")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT = %s %q", resp.Status, body)
		}
		cfg := &tls.Config{ServerName: sni}
		if sni == "" {
			// A client sends no SNI for an address.
			cfg.ServerName = "127.0.0.1"
		}
		if got, err := ap.handshake(conn, cfg); err == nil {
			t.Errorf("SNI %q through a tunnel to api.anthropic.com reached the upstream: %q", sni, got)
		}
	}
	for name, hello := range map[string][]byte{
		"truncated": {0x16, 0x03, 0x01, 0x00, 0x40, 0x01, 0x00},
		"oversized": append([]byte{0x16, 0x03, 0x01, 0xff, 0xff}, make([]byte, 1024)...),
	} {
		resp, body, conn := ap.connect(t, "api.anthropic.com:443")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT = %s %q", resp.Status, body)
		}
		if _, err := conn.Write(hello); err != nil {
			t.Fatal(err)
		}
		_ = conn.(*net.UnixConn).CloseWrite()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, _ := io.Copy(io.Discard, conn); n != 0 {
			t.Errorf("a %s ClientHello got %d bytes back", name, n)
		}
	}
	if ap.dials.Load() != 0 {
		t.Fatalf("the proxy dialled %d times for refused ClientHellos", ap.dials.Load())
	}
	resp, body, conn := ap.connect(t, "api.anthropic.com:443")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %s %q", resp.Status, body)
	}
	if got, err := ap.handshake(chunkedConn{conn}, &tls.Config{ServerName: "api.anthropic.com"}); err != nil || got != "upstream api.anthropic.com" {
		t.Errorf("a matching ClientHello sent a byte at a time = %q, %v; want it tunnelled", got, err)
	}
}

func TestAssistantProxyRefusesEncryptedClientHello(t *testing.T) {
	ap := newAssistantProxy(t)
	resp, body, conn := ap.connect(t, "api.anthropic.com:443")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %s %q", resp.Status, body)
	}
	cfg := &tls.Config{ServerName: "api.anthropic.com", MinVersion: tls.VersionTLS13, EncryptedClientHelloConfigList: echConfigList(t, "api.anthropic.com")}
	if got, err := ap.handshake(conn, cfg); err == nil {
		t.Errorf("a ClientHello with ECH reached the upstream: %q", got)
	}
	if ap.hits.Load() != 0 || ap.dials.Load() != 0 {
		t.Error("the proxy connected to the upstream for a ClientHello with ECH")
	}
}

func TestAssistantProxyTakesOnlyConnect(t *testing.T) {
	ap := newAssistantProxy(t)
	for _, request := range []string{
		"GET http://api.anthropic.com/ HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n",
		"GET / HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n",
		"POST https://api.anthropic.com/v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 0\r\n\r\n",
		"OPTIONS * HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n",
	} {
		resp, body, _ := ap.send(t, request)
		if resp.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(body, "cloudfield: the Assistant's proxy takes CONNECT only") {
			t.Errorf("%s = %s %q", strings.SplitN(request, "\r\n", 2)[0], resp.Status, body)
		}
	}
	if ap.hits.Load() != 0 || ap.dials.Load() != 0 {
		t.Error("a request that is not CONNECT reached the upstream")
	}
}

func TestAssistantProxyResolvesTheAbsoluteName(t *testing.T) {
	ap := newAssistantProxy(t)
	suffixed := netip.MustParseAddr("8.8.8.8")
	ap.answer = func(host string) []netip.Addr {
		if strings.HasSuffix(host, ".") {
			return []netip.Addr{publicAddr}
		}
		return []netip.Addr{suffixed}
	}
	for _, target := range []string{"api.anthropic.com:443", "api.anthropic.com.:443"} {
		resp, body, conn := ap.connect(t, target)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT %s = %s %q", target, resp.Status, body)
		}
		if got, err := ap.handshake(conn, &tls.Config{ServerName: "api.anthropic.com"}); err != nil {
			t.Fatalf("through the tunnel to %s = %q, %v", target, got, err)
		}
	}
	ap.mu.Lock()
	defer ap.mu.Unlock()
	if !slices.Equal(ap.queries, []string{"api.anthropic.com.", "api.anthropic.com."}) {
		t.Errorf("looked up %q, want the absolute name each time", ap.queries)
	}
	for _, addrs := range ap.checked {
		if !slices.Equal(addrs, []netip.Addr{publicAddr}) {
			t.Errorf("dialled %v, want only the absolute name's %v", addrs, publicAddr)
		}
	}
}

func TestAssistantProxyDialsOnlyGlobalAddresses(t *testing.T) {
	ap := newAssistantProxy(t)
	excluded := []netip.Addr{
		netip.MustParseAddr("198.18.0.1"), netip.MustParseAddr("2001:2::1"), netip.MustParseAddr("::ffff:10.0.0.1"),
		netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("100.100.100.200"),
		netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("fd00::1"), netip.MustParseAddr("203.0.113.9"),
		netip.MustParseAddr("192.88.99.2"), netip.MustParseAddr("100:0:0:1::1"),
	}
	ap.answer = func(string) []netip.Addr { return excluded }
	resp, body, _ := ap.connect(t, "api.anthropic.com:443")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "the proxy connects only to globally reachable addresses") {
		t.Fatalf("CONNECT to a name with no global address = %s %q, want 403", resp.Status, body)
	}
	if ap.dials.Load() != 0 {
		t.Fatalf("the proxy dialled %d times for a name with no global address", ap.dials.Load())
	}
	ap.answer = func(string) []netip.Addr { return append(slices.Clone(excluded), publicAddr) }
	resp, body, conn := ap.connect(t, "api.anthropic.com:443")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT to a name with one global address = %s %q", resp.Status, body)
	}
	if got, err := ap.handshake(conn, &tls.Config{ServerName: "api.anthropic.com"}); err != nil {
		t.Fatalf("through the tunnel = %q, %v", got, err)
	}
	ap.mu.Lock()
	defer ap.mu.Unlock()
	if len(ap.checked) != 1 || !slices.Equal(ap.checked[0], []netip.Addr{publicAddr}) {
		t.Errorf("dialled %v, want only %v", ap.checked, publicAddr)
	}
}

func TestAssistantProxyEndsItsTunnelsWhenClosed(t *testing.T) {
	t.Run("before the hello", func(t *testing.T) {
		ap := newAssistantProxy(t)
		resp, body, conn := ap.connect(t, "api.anthropic.com:443")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT = %s %q", resp.Status, body)
		}
		if err := ap.closer.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := ap.handshake(conn, &tls.Config{ServerName: "api.anthropic.com"}); err == nil {
			t.Error("a tunnel opened before its listener closed reached the upstream")
		}
		if ap.dials.Load() != 0 {
			t.Errorf("the proxy dialled %d times after its listener closed", ap.dials.Load())
		}
	})
	t.Run("while dialling", func(t *testing.T) {
		ap := newAssistantProxy(t)
		held := make(chan struct{})
		ap.mu.Lock()
		ap.hold = held
		ap.mu.Unlock()
		resp, body, conn := ap.connect(t, "api.anthropic.com:443")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT = %s %q", resp.Status, body)
		}
		go func() { _, _ = ap.handshake(conn, &tls.Config{ServerName: "api.anthropic.com"}) }()
		deadline := time.Now().Add(5 * time.Second)
		for ap.dials.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if err := ap.closer.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-held:
		case <-time.After(5 * time.Second):
			t.Fatal("a dial in progress did not see its listener close")
		}
	})
}

func TestAssistantProxyBoundsAMembersConnections(t *testing.T) {
	ap := newAssistantProxy(t)
	ap.p.assistantConns = 2
	sock := ap.serve(t, "m2", "claude")
	other := ap.serve(t, "m3", "claude")
	var held []net.Conn
	for range 2 {
		conn, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		// An unfinished request holds the connection.
		if _, err = io.WriteString(conn, "CONNECT api.anthropic.com:443 HTTP/1.1\r\n"); err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
	}
	waiting, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = waiting.Close() }()
	if _, err = io.WriteString(waiting, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	answered := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(waiting).ReadString('\n')
		answered <- line
	}()
	select {
	case line := <-answered:
		t.Fatalf("a third connection was served at a cap of two: %q", line)
	case <-time.After(300 * time.Millisecond):
	}
	if resp, body, _ := sendOn(t, other, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("another member's listener while one is at its cap = %s %q", resp.Status, body)
	}
	_ = held[0].Close()
	select {
	case line := <-answered:
		if !strings.Contains(line, "403") {
			t.Fatalf("the waiting connection got %q, want its refusal", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing a held connection did not free its place")
	}
	_ = held[1].Close()
}

// echConfigList is an ECHConfigList (RFC 9849) for an X25519 key, enough
// for a client to send an encrypted_client_hello extension.
func echConfigList(t *testing.T, publicName string) []byte {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.PublicKey().Bytes()
	var c []byte
	c = append(c, 1)                             // config_id
	c = binary.BigEndian.AppendUint16(c, 0x0020) // DHKEM(X25519, HKDF-SHA256)
	c = binary.BigEndian.AppendUint16(c, uint16(len(pub)))
	c = append(c, pub...)
	c = binary.BigEndian.AppendUint16(c, 4)
	c = binary.BigEndian.AppendUint16(c, 0x0001) // HKDF-SHA256
	c = binary.BigEndian.AppendUint16(c, 0x0001) // AES-128-GCM
	c = append(c, 0)                             // maximum_name_length
	c = append(c, byte(len(publicName)))
	c = append(c, publicName...)
	c = binary.BigEndian.AppendUint16(c, 0) // extensions
	var cfg []byte
	cfg = binary.BigEndian.AppendUint16(cfg, 0xfe0d)
	cfg = binary.BigEndian.AppendUint16(cfg, uint16(len(c)))
	cfg = append(cfg, c...)
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(cfg))), cfg...)
}

func TestAssistantProxyBoundsANameLookup(t *testing.T) {
	ap := newAssistantProxy(t)
	ap.p.assistantConns = 1
	ap.p.assistantLookup = 100 * time.Millisecond
	var lookups atomic.Int32
	ap.p.resolve = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []netip.Addr{publicAddr}, nil
	}
	sock := ap.serve(t, "m2", "claude")
	stuck, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(stuck, "CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if err = stuck.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stuck).ReadString('\n')
	if err != nil || !strings.Contains(line, "502") {
		t.Fatalf("a lookup that never answers = %q, %v; want 502 once its bound passes", line, err)
	}
	_ = stuck.Close()
	resp, body, conn := sendOn(t, sock, "CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\n\r\n")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the next request on the same listener = %s %q", resp.Status, body)
	}
	if got, err := ap.handshake(conn, &tls.Config{ServerName: "api.anthropic.com"}); err != nil {
		t.Fatalf("through the tunnel = %q, %v", got, err)
	}
}

func TestAssistantProxyLookupEndsWhenItsListenerCloses(t *testing.T) {
	ap := newAssistantProxy(t)
	ap.p.assistantLookup = time.Hour
	waiting, ended := make(chan struct{}), make(chan error, 1)
	ap.p.resolve = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		close(waiting)
		<-ctx.Done()
		ended <- ctx.Err()
		return nil, ctx.Err()
	}
	dir, err := os.MkdirTemp("", "eg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	closer, err := ap.p.ServeAssistant(dir, "m-close", "claude")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", filepath.Join(dir, AssistantSocket))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err = io.WriteString(conn, "CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy never looked the name up")
	}
	if err = closer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the lookup ended with %v, want its listener's cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a lookup outlived its listener")
	}
}

// lockedLog is a log destination the proxy's goroutines write while a test
// reads it.
type lockedLog struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) lines(substr string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for line := range strings.Lines(l.buf.String()) {
		if strings.Contains(line, substr) {
			out = append(out, line)
		}
	}
	return out
}

func TestAssistantRefusalsAreLoggedOncePerHost(t *testing.T) {
	logs := &lockedLog{}
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })
	ap := newAssistantProxy(t)
	sock := ap.serve(t, "m-log", "claude")
	refused := func(target string) {
		t.Helper()
		resp, _, conn := sendOn(t, sock, fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target))
		_ = conn.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CONNECT %s = %s, want 403", target, resp.Status)
		}
	}
	refused(".:443")
	refused("h0.example:443")
	for i := range maxReportedHosts + 1 {
		refused(fmt.Sprintf("h%d.example:443", i))
	}
	refused("h0.example:443")
	refused(fmt.Sprintf("h%d.example:443", maxReportedHosts+5))

	named := logs.lines("refused a host")
	full := logs.lines("refused more hosts than are logged")
	if len(named) != maxReportedHosts {
		t.Fatalf("logged %d refused hosts, want %d: %q", len(named), maxReportedHosts, named)
	}
	for i, line := range named {
		if !strings.Contains(line, "member=m-log") || !strings.Contains(line, fmt.Sprintf("host=h%d.example ", i)) {
			t.Errorf("refusal line %d = %q, want host h%d.example of m-log", i, line, i)
		}
	}
	if len(full) != 1 || strings.Contains(full[0], "example") || strings.Contains(full[0], "reason=") {
		t.Fatalf("limit lines %q, want one that names no host and no reason", full)
	}

	for i := range maxReportedRuns {
		ap.p.assistantNote(domain.MemberID(fmt.Sprintf("other-%d", i)), "h.example")
	}
	if n := len(ap.p.assistantReported); n != maxReportedRuns {
		t.Fatalf("members remembered past the limit = %d, want %d: one dropped per new member, not all", n, maxReportedRuns)
	}
}
