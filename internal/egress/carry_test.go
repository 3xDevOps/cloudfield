package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type fakeCarry struct {
	mu     sync.Mutex
	conf   carry.Confinement
	ok     bool
	err    error
	served []string
}

func (f *fakeCarry) set(conf carry.Confinement, ok bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conf, f.ok, f.err = conf, ok, err
}

func (f *fakeCarry) Sandbox(context.Context, domain.RunID) (carry.Confinement, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conf, f.ok, f.err
}

func (f *fakeCarry) ServeGit(w http.ResponseWriter, r *http.Request, run *domain.Run, ws *domain.Workspace) {
	f.mu.Lock()
	f.served = append(f.served, string(run.ID)+" "+string(ws.ID)+" "+r.Method+" "+r.URL.RequestURI())
	f.mu.Unlock()
	_, _ = io.WriteString(w, "endpoint "+r.URL.Path+"\n")
}

func (f *fakeCarry) servedRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.served...)
}

// forgeAddr is where the test resolver puts github.com and api.github.com;
// nothing listens there.
var forgeAddr = netip.MustParseAddr("192.0.2.10")

type carriedProxy struct {
	testProxy
	carry *fakeCarry
	// upstream records the Host of every request a plain upstream got.
	upstream *hostLog
	tlsPort  string
}

type hostLog struct {
	mu    sync.Mutex
	hosts []string
}

func (h *hostLog) add(host string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hosts = append(h.hosts, host)
}

func (h *hostLog) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.hosts...)
}

// newCarriedProxy serves the proxy to run-1 at 127.0.0.1 whose workspace
// allows allowed.test, *.wild.test, the forge's hosts and its content
// hosts. github.com, api.github.com, git.example.test and shared.wild.test resolve to
// forgeAddr; every other name to a plain upstream and a TLS upstream.
func newCarriedProxy(t *testing.T, conf carry.Confinement, ok bool) carriedProxy {
	t.Helper()
	log := &hostLog{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r.Host)
		_, _ = io.WriteString(w, "upstream "+r.URL.Path+"\n")
	}))
	t.Cleanup(upstream.Close)
	tlsUpstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r.Host)
		_, _ = io.WriteString(w, "download "+r.URL.Path+"\n")
	}))
	t.Cleanup(tlsUpstream.Close)
	upstreamAddr := netip.MustParseAddrPort(upstream.Listener.Addr().String())
	tlsAddr := netip.MustParseAddrPort(tlsUpstream.Listener.Addr().String())
	bus := &fakeBus{}
	st := &fakeStore{
		run: domain.Run{ID: "run-1", WorkspaceID: "ws-1"},
		ws: domain.Workspace{ID: "ws-1", Environment: domain.WorkspaceEnvironment{
			Egress: domain.EgressPolicy{On: true, Hosts: []string{
				"allowed.test", "*.wild.test", "github.com", "api.github.com",
				"raw.githubusercontent.com", "objects.githubusercontent.com",
			}},
		}},
	}
	fc := &fakeCarry{conf: conf, ok: ok}
	p := New(fakeNetwork{netip.MustParseAddr("127.0.0.1"): "run-1"}, st, bus)
	p.recheck = 10 * time.Millisecond
	p.lookup = func(_ context.Context, host string) ([]netip.Addr, []netip.Addr, error) {
		switch host {
		case "github.com", "api.github.com", "git.example.test", "shared.wild.test":
			return []netip.Addr{forgeAddr}, []netip.Addr{forgeAddr}, nil
		}
		return []netip.Addr{upstreamAddr.Addr()}, []netip.Addr{upstreamAddr.Addr()}, nil
	}
	p.SetCarry(fc)
	srv := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(srv.Close)
	proxy, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return carriedProxy{
		testProxy: testProxy{bus: bus, store: st, proxy: proxy, port: fmt.Sprint(upstreamAddr.Port())},
		carry:     fc, upstream: log, tlsPort: fmt.Sprint(tlsAddr.Port()),
	}
}

func confined() carry.Confinement {
	return carry.Confinement{Confined: true, Forge: []string{"github.com", "*.github.com", "git.example.test"}}
}

func TestCarriedListDropsForgeHosts(t *testing.T) {
	extra := &domain.Workspace{ID: "ws-lib", Origin: "git@git.example.test:acme/lib.git"}
	conf := carry.Confinement{Confined: true, Forge: carry.ForgeHosts([]*domain.Workspace{{ID: "ws-1"}, extra})}
	list := []string{"github.com", "api.github.com", "codeload.github.com", "raw.githubusercontent.com", "git.example.test", "registry.npmjs.org"}
	for _, tc := range []struct {
		name string
		run  domain.Run
		ws   domain.Workspace
		want map[string]bool
	}{
		{"egress on", domain.Run{}, domain.Workspace{Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{On: true, Hosts: list}}},
			map[string]bool{"raw.githubusercontent.com": true, "registry.npmjs.org": true}},
		{"egress off", domain.Run{}, domain.Workspace{Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{Hosts: list}}},
			map[string]bool{"raw.githubusercontent.com": true, "registry.npmjs.org": true}},
		{"egress off, default list", domain.Run{}, domain.Workspace{},
			map[string]bool{"raw.githubusercontent.com": true, "registry.npmjs.org": true, "api.anthropic.com": true}},
		{"isolated", domain.Run{Permission: domain.PermissionIsolated}, domain.Workspace{Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{Hosts: list}}},
			map[string]bool{"api.anthropic.com": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, host := range append(list, "api.anthropic.com", "example.test") {
				if got := carriedAllowed(&tc.run, &tc.ws, conf, host); got != tc.want[host] {
					t.Errorf("carriedAllowed(%s) = %v, want %v", host, got, tc.want[host])
				}
			}
		})
	}
}

func TestCarriedForgeHostRefusedWithTheCarriedLine(t *testing.T) {
	cp := newCarriedProxy(t, confined(), true)
	for _, target := range []string{"github.com:443", "api.github.com:443", "codeload.github.com:443", "git.example.test:443"} {
		resp, body, _, _ := cp.connect(t, target)
		host, _, _ := strings.Cut(target, ":")
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, carriedLine(host)) {
			t.Fatalf("CONNECT %s = %s %q, want 403 with the carried line", target, resp.Status, body)
		}
	}
	resp, err := cp.client().Get("http://api.github.com/repos/acme/app")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), carriedLine("api.github.com")) {
		t.Fatalf("GET http://api.github.com = %s %q, want 403 with the carried line", resp.Status, body)
	}
	notes := cp.bus.notes()
	if len(notes) != 4 {
		t.Fatalf("timeline notes = %q, want one per host", notes)
	}
	if hosts := cp.upstream.all(); len(hosts) != 0 {
		t.Fatalf("the proxy forwarded %q", hosts)
	}
}

// TestCarriedSSHToForgeRefused holds that a confined sandbox reaches no
// forge SSH endpoint through the proxy, whatever the port.
func TestCarriedSSHToForgeRefused(t *testing.T) {
	cp := newCarriedProxy(t, confined(), true)
	for _, target := range []string{"github.com:22", "ssh.github.com:443", "ssh.github.com:22"} {
		resp, body, _, _ := cp.connect(t, target)
		host, _, _ := strings.Cut(target, ":")
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, carriedLine(host)) {
			t.Fatalf("CONNECT %s = %s %q, want 403 with the carried line", target, resp.Status, body)
		}
	}
	if hosts := cp.upstream.all(); len(hosts) != 0 {
		t.Fatalf("the proxy forwarded %q", hosts)
	}
}

func TestReservedHostGoesToTheEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{{"confined", true}, {"unconfined", false}} {
		t.Run(tc.name, func(t *testing.T) {
			conf := carry.Confinement{}
			if tc.ok {
				conf = confined()
			}
			cp := newCarriedProxy(t, conf, tc.ok)
			resp, err := cp.client().Get("http://" + ReservedGitHost + "/ws-1.git/info/refs?service=git-upload-pack")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(body) != "endpoint /ws-1.git/info/refs\n" {
				t.Fatalf("GET %s = %s %q, want the endpoint's answer", ReservedGitHost, resp.Status, body)
			}
			want := "run-1 ws-1 GET /ws-1.git/info/refs?service=git-upload-pack"
			if served := cp.carry.servedRequests(); len(served) != 1 || served[0] != want {
				t.Fatalf("endpoint served %q, want %q", served, want)
			}
			connect, connectBody, _, _ := cp.connect(t, ReservedGitHost+":443")
			if connect.StatusCode != http.StatusForbidden || !strings.Contains(connectBody, "the carried endpoint serves only git fetch and push") {
				t.Fatalf("CONNECT %s = %s %q, want 403", ReservedGitHost, connect.Status, connectBody)
			}
		})
	}
}

func TestCarriedTunnelRequiresSNIToMatch(t *testing.T) {
	cp := newCarriedProxy(t, confined(), true)
	for name, hello := range map[string][]byte{
		"another host": clientHello("api.github.com", false),
		"no host":      clientHello("", false),
		"encrypted":    clientHello("raw.githubusercontent.com", true),
		"not tls":      []byte("GET / HTTP/1.1\r\nHost: raw.githubusercontent.com\r\n\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			resp, body, conn, reader := cp.connect(t, "raw.githubusercontent.com:"+cp.port)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("CONNECT = %s %q, want 200 before the ClientHello", resp.Status, body)
			}
			if _, err := conn.Write(hello); err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if got, err := io.ReadAll(reader); err != nil || len(got) != 0 {
				t.Fatalf("tunnel answered %q (%v), want it closed with nothing passed on", got, err)
			}
		})
	}
	if hosts := cp.upstream.all(); len(hosts) != 0 {
		t.Fatalf("the upstream got %q", hosts)
	}
	notes := strings.Join(cp.bus.notes(), "\n")
	// The timeline notes a host's refusal once, whichever case came first.
	if !strings.Contains(notes, "egress to raw.githubusercontent.com denied: the ") {
		t.Fatalf("timeline notes = %q, want the refusal", notes)
	}
}

func TestCarriedConfinementUnreadableFailsClosed(t *testing.T) {
	cp := newCarriedProxy(t, carry.Confinement{}, false)
	cp.carry.set(carry.Confinement{}, false, errors.New("database is locked"))
	resp, body, _, _ := cp.connect(t, "allowed.test:"+cp.port)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "cloudfield: read whether the session is carried: database is locked") {
		t.Fatalf("CONNECT allowed.test = %s %q, want 502 with the error", resp.Status, body)
	}
	plain, err := cp.client().Get("http://allowed.test:" + cp.port + "/x")
	if err != nil {
		t.Fatal(err)
	}
	_ = plain.Body.Close()
	if plain.StatusCode != http.StatusBadGateway {
		t.Fatalf("GET http://allowed.test = %s, want 502", plain.Status)
	}
	if hosts := cp.upstream.all(); len(hosts) != 0 {
		t.Fatalf("the upstream got %q", hosts)
	}
}

// TestUncarriedProxyUnchanged holds that an unconfined run behind a proxy
// with Carry set reaches the forge and its list as without it.
func TestUncarriedProxyUnchanged(t *testing.T) {
	cp := newCarriedProxy(t, carry.Confinement{}, false)
	resp, body, conn, reader := cp.connect(t, "allowed.test:"+cp.port)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test = %s %q, want 200", resp.Status, body)
	}
	if _, err := io.WriteString(conn, "GET /tunnel HTTP/1.1\r\nHost: allowed.test\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	tunneled, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read through the tunnel: %v", err)
	}
	if got, _ := io.ReadAll(tunneled.Body); string(got) != "upstream /tunnel\n" {
		t.Fatalf("through the tunnel = %q", got)
	}
	plain, err := cp.client().Get("http://shared.wild.test:" + cp.port + "/x")
	if err != nil {
		t.Fatal(err)
	}
	_ = plain.Body.Close()
	if plain.StatusCode == http.StatusForbidden {
		t.Fatalf("GET http://shared.wild.test = %s; an unconfined run is not refused for sharing the forge's address", plain.Status)
	}
	denied, deniedBody, _, _ := cp.connect(t, "denied.test:443")
	if denied.StatusCode != http.StatusForbidden || !strings.Contains(deniedBody, "allow it with cloudfield workspace env egress allow") {
		t.Fatalf("CONNECT denied.test = %s %q, want the existing line", denied.Status, deniedBody)
	}
}

func TestCarriedRecheckClosesForgeTunnel(t *testing.T) {
	cp := newCarriedProxy(t, confined(), true)
	resp, body, conn, reader := cp.connect(t, "allowed.test:"+cp.tlsPort)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test = %s %q", resp.Status, body)
	}
	client := tls.Client(&readerConn{Conn: conn, r: reader}, &tls.Config{ServerName: "allowed.test", InsecureSkipVerify: true})
	if err := client.Handshake(); err != nil {
		t.Fatalf("TLS through the tunnel: %v", err)
	}
	moved := confined()
	moved.Forge = append(moved.Forge, "allowed.test")
	cp.carry.set(moved, true, nil)
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("read after the host joined the forge set: %v, want the tunnel closed", err)
	}
}

// TestCarriedContentHostsDoNotReachTheForge sends, from a confined source,
// every way of reaching the forge through a content host.
func TestCarriedContentHostsDoNotReachTheForge(t *testing.T) {
	cp := newCarriedProxy(t, confined(), true)
	for name, hello := range map[string][]byte{
		"names the API":   clientHello("api.github.com", false),
		"names no host":   clientHello("", false),
		"encrypted hello": clientHello("raw.githubusercontent.com", true),
	} {
		resp, body, conn, reader := cp.connect(t, "raw.githubusercontent.com:"+cp.tlsPort)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: CONNECT = %s %q", name, resp.Status, body)
		}
		_, _ = conn.Write(hello)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if got, _ := io.ReadAll(reader); len(got) != 0 {
			t.Fatalf("%s: the tunnel passed on %q", name, got)
		}
	}

	resp, body, _, _ := cp.connect(t, "shared.wild.test:443")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, carriedLine("shared.wild.test")) {
		t.Fatalf("CONNECT to a name on the forge's address = %s %q, want the carried line", resp.Status, body)
	}

	// Go drops the Host header of an absolute-form request, so the
	// forwarded request names the content host.
	conn, err := net.Dial("tcp", cp.proxy.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = fmt.Fprintf(conn, "GET http://raw.githubusercontent.com:%s/acme/app/main/README HTTP/1.1\r\nHost: api.github.com\r\nConnection: close\r\n\r\n", cp.port); err != nil {
		t.Fatal(err)
	}
	plain, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = plain.Body.Close()
	for _, host := range cp.upstream.all() {
		if !strings.HasPrefix(host, "raw.githubusercontent.com") {
			t.Fatalf("a request reached the upstream as %q", host)
		}
	}

	ok, okBody, okConn, okReader := cp.connect(t, "raw.githubusercontent.com:"+cp.tlsPort)
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT raw.githubusercontent.com = %s %q", ok.Status, okBody)
	}
	client := tls.Client(&readerConn{Conn: okConn, r: okReader}, &tls.Config{ServerName: "raw.githubusercontent.com", InsecureSkipVerify: true})
	if _, err = io.WriteString(client, "GET /acme/app/main/README HTTP/1.1\r\nHost: raw.githubusercontent.com\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("download through the tunnel: %v", err)
	}
	download, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatalf("download through the tunnel: %v", err)
	}
	if got, _ := io.ReadAll(download.Body); string(got) != "download /acme/app/main/README\n" {
		t.Fatalf("download = %q", got)
	}
}

func TestCheckSNI(t *testing.T) {
	split := clientHello("raw.githubusercontent.com", false)
	// The same handshake message in two records.
	hs := split[5:]
	twoRecords := append([]byte{0x16, 3, 1, 0, 10}, hs[:10]...)
	twoRecords = append(twoRecords, 0x16, 3, 1, byte((len(hs)-10)>>8), byte(len(hs)-10))
	twoRecords = append(twoRecords, hs[10:]...)
	for name, tc := range map[string]struct {
		hello []byte
		want  string
	}{
		"match":         {clientHello("raw.githubusercontent.com", false), ""},
		"match, case":   {clientHello("Raw.GitHubUserContent.com.", false), ""},
		"two records":   {twoRecords, ""},
		"another host":  {clientHello("api.github.com", false), "named api.github.com"},
		"no host":       {clientHello("", false), "named no host"},
		"encrypted":     {clientHello("raw.githubusercontent.com", true), "Encrypted ClientHello"},
		"not handshake": {[]byte{0x17, 3, 3, 0, 1, 0}, "did not start with a TLS ClientHello"},
		"truncated":     {clientHello("raw.githubusercontent.com", false)[:20], "read the TLS ClientHello"},
	} {
		raw, err := checkSNI(strings.NewReader(string(tc.hello)), "raw.githubusercontent.com")
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		case tc.want == "" && string(raw) != string(tc.hello):
			t.Errorf("%s: returned %d bytes, want the %d read", name, len(raw), len(tc.hello))
		}
	}
}

// clientHello is a minimal TLS 1.2-framed ClientHello naming sni, with an
// Encrypted ClientHello extension when ech is set.
func clientHello(sni string, ech bool) []byte {
	u16 := func(n int) []byte { return []byte{byte(n >> 8), byte(n)} }
	var exts []byte
	if sni != "" {
		entry := append([]byte{0}, u16(len(sni))...)
		entry = append(entry, sni...)
		list := append(u16(len(entry)), entry...)
		exts = append(exts, 0, 0)
		exts = append(exts, u16(len(list))...)
		exts = append(exts, list...)
	}
	if ech {
		exts = append(exts, 0xfe, 0x0d, 0, 1, 0)
	}
	body := append([]byte{3, 3}, make([]byte, 32)...)
	body = append(body, 0, 0, 2, 0x13, 0x01, 1, 0)
	body = append(body, u16(len(exts))...)
	body = append(body, exts...)
	hs := append([]byte{1, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}, body...)
	return append([]byte{0x16, 3, 1, byte(len(hs) >> 8), byte(len(hs))}, hs...)
}

// readerConn reads what the CONNECT response's reader buffered first.
type readerConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *readerConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
