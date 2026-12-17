package localops

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestDetectSiteHTTPSDoesNotFollowRedirects(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != "/" || r.Host != "localhost:8443" {
			t.Errorf("unexpected probe: %s %s%s", r.Method, r.Host, r.URL)
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	defer server.Close()
	scheme, _ := DetectSite(t.Context(), 8443, func() (io.ReadWriteCloser, error) {
		return net.Dial("tcp", server.Listener.Addr().String())
	}, true)
	if scheme != "https" {
		t.Fatalf("detected scheme = %q", scheme)
	}
}

func TestDetectSiteRejectsNonHTTPBanner(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	go func() {
		_, _ = http.ReadRequest(bufio.NewReader(server))
		_, _ = io.WriteString(server, "SSH-2.0-example\r\n")
		_ = server.Close()
	}()
	if scheme, err := DetectSite(t.Context(), 3000, func() (io.ReadWriteCloser, error) {
		return client, nil
	}, true); scheme != "" || err != nil {
		t.Fatalf("non-HTTP service: detected %q, error %v", scheme, err)
	}
}

func TestDetectSiteDoesNotAutoPublishManagementAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	dial := func() (io.ReadWriteCloser, error) { return net.Dial("tcp", server.Listener.Addr().String()) }
	if scheme, err := DetectSite(t.Context(), 31873, dial, true); scheme != "" || err != nil {
		t.Fatalf("auto-detected a JSON API as %q, error %v", scheme, err)
	}
	if scheme, _ := DetectSite(t.Context(), 31873, dial, false); scheme != "http" {
		t.Fatalf("explicit open failed to detect HTTP: %q", scheme)
	}
}

func TestSiteSubdomainsPreserveVirtualHostAndRejectRebinding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test-Host", r.Host)
		w.Header().Set("X-Test-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		http.Redirect(w, r, "http://"+r.Host+"/account", http.StatusFound)
	}))
	defer server.Close()
	manager := NewForwardManager()
	defer manager.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	local, err := manager.EnsureSite("run:one", port, 0, "http", func() (io.ReadWriteCloser, error) {
		return net.Dial("tcp", server.Listener.Addr().String())
	})
	if err != nil {
		t.Fatal(err)
	}
	request := func(host string) *http.Response {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(local)+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = net.JoinHostPort(host, strconv.Itoa(local))
		r.Header.Set("Origin", "http://"+r.Host)
		res, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res
	}
	const tenant = "team-1.app.localhost"
	remoteHost := tenant + ":" + strconv.Itoa(port)
	origin := "http://" + tenant + ":" + strconv.Itoa(local)
	res := request(tenant)
	if res.Header.Get("X-Test-Host") != remoteHost || res.Header.Get("X-Test-Origin") != "http://"+remoteHost ||
		res.Header.Get("Location") != origin+"/account" || res.Header.Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("virtual host did not survive remapping: %v", res.Header)
	}
	for _, host := range []string{"attacker.example", "localhost.evil", "notlocalhost", "a.localhost.evil", "a..localhost", "-bad.localhost", ".localhost"} {
		if res := request(host); res.StatusCode != http.StatusForbidden {
			t.Errorf("Host %q reached upstream: %s", host, res.Status)
		}
	}
}

func TestSiteConflictPreservesOAuthAndWebSocketOrigin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			http.Redirect(w, r, "http://"+r.Host+"/account", http.StatusFound)
			return
		}
		if r.Header.Get("Origin") != "http://"+r.Host || r.Header.Get("Upgrade") != "websocket" {
			http.Error(w, "bad upgrade", http.StatusForbidden)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n%s\n", r.Host)
		_ = rw.Flush()
		_, _ = io.Copy(conn, rw)
	}))
	defer server.Close()
	manager := NewForwardManager()
	defer manager.Close()
	dial := func() (io.ReadWriteCloser, error) { return net.Dial("tcp", server.Listener.Addr().String()) }
	port := server.Listener.Addr().(*net.TCPAddr).Port
	local, err := manager.EnsureSite("run:one", port, 0, "http", dial)
	if err != nil || local == port {
		t.Fatalf("remap = %d, %v", local, err)
	}
	if err = manager.Ensure("run:one", port, dial); err == nil {
		t.Fatal("reported the original OAuth port ready for a remapped website")
	}
	host := "127.0.0.1:" + strconv.Itoa(local)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+host+"/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if got := res.Header.Get("Location"); got != "http://"+host+"/account" {
		t.Fatalf("redirect escaped the remapped site: %q", got)
	}
	conn, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = fmt.Fprintf(conn, "GET /hmr HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", host, host)
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %s", resp.Status)
	}
	if h, err := reader.ReadString('\n'); err != nil || h != "localhost:"+strconv.Itoa(port)+"\n" {
		t.Fatalf("upstream host: %q, %v", h, err)
	}
	_, _ = io.WriteString(conn, "reload\n")
	if got, err := reader.ReadString('\n'); err != nil || got != "reload\n" {
		t.Fatalf("upgrade echo: %q, %v", got, err)
	}
}
