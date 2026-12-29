package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// blockUpstream answers with the path. For /stream it sends one line, then
// a second once more is closed.
type blockUpstream struct {
	addr   netip.AddrPort
	more   chan struct{}
	served atomic.Int32
}

func newBlockUpstream(t *testing.T, ip string) *blockUpstream {
	t.Helper()
	u := &blockUpstream{more: make(chan struct{})}
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.served.Add(1)
		_, _ = io.WriteString(w, "upstream "+r.URL.Path+"\n")
		if r.URL.Path != "/stream" {
			return
		}
		_ = http.NewResponseController(w).Flush()
		select {
		case <-u.more:
			_, _ = io.WriteString(w, "more\n")
		case <-r.Context().Done():
		}
	}))
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	u.addr = netip.MustParseAddrPort(ln.Addr().String())
	return u
}

// target is host at the upstream's port.
func (u *blockUpstream) target(host string) string {
	return net.JoinHostPort(host, fmt.Sprint(u.addr.Port()))
}

type blockProxy struct {
	testProxy
	p    *Proxy
	a, b *blockUpstream
}

// newBlockProxy serves the proxy on loopback to a run at 127.0.0.1 whose
// workspace allows a.test and b.test: a.test resolves to upstream a and
// b.test to upstream b, each at a loopback address of its own.
func newBlockProxy(t *testing.T) blockProxy {
	t.Helper()
	a, b := newBlockUpstream(t, "127.0.0.1"), newBlockUpstream(t, "127.0.0.2")
	st := &fakeStore{
		run: domain.Run{ID: "run-1", WorkspaceID: "ws-1"},
		ws: domain.Workspace{ID: "ws-1", Environment: domain.WorkspaceEnvironment{
			Egress: domain.EgressPolicy{On: true, Hosts: []string{"a.test", "b.test"}},
		}},
	}
	p := New(fakeNetwork{netip.MustParseAddr("127.0.0.1"): "run-1"}, st, &fakeBus{})
	p.lookup = func(_ context.Context, host string) ([]netip.Addr, []netip.Addr, error) {
		addr := b.addr.Addr()
		if host == "a.test" {
			addr = a.addr.Addr()
		}
		return []netip.Addr{addr}, []netip.Addr{addr}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(srv.Close)
	proxy, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return blockProxy{testProxy: testProxy{store: st, proxy: proxy}, p: p, a: a, b: b}
}

// tunnel opens a CONNECT tunnel to target.
func (bp blockProxy) tunnel(t *testing.T, target string) (net.Conn, *bufio.Reader) {
	t.Helper()
	resp, body, conn, reader := bp.connect(t, target)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT %s = %s %q, want 200", target, resp.Status, body)
	}
	return conn, reader
}

// stream forwards a request for target's /stream and reads its first line.
func (bp blockProxy) stream(t *testing.T, target string) *bufio.Reader {
	t.Helper()
	resp, err := bp.client().Get("http://" + target + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	reader := bufio.NewReader(resp.Body)
	if line, readErr := reader.ReadString('\n'); readErr != nil || line != "upstream /stream\n" {
		t.Fatalf("first line streamed from %s = %q, %v", target, line, readErr)
	}
	return reader
}

// nextLine reads a stream's next line, or fails after five seconds.
func nextLine(t *testing.T, stream *bufio.Reader) (string, error) {
	t.Helper()
	type read struct {
		line string
		err  error
	}
	got := make(chan read, 1)
	go func() {
		line, err := stream.ReadString('\n')
		got <- read{line, err}
	}()
	select {
	case r := <-got:
		return r.line, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("a forwarded response neither sent a line nor ended in five seconds")
		return "", nil
	}
}

// Block ends the tunnels and forwarded requests open to an address it now
// names, and leaves those open to any other address as they were.
func TestProxyBlockEndsOpenConnectionsToItsAddresses(t *testing.T) {
	bp := newBlockProxy(t)
	tunnelA, readA := bp.tunnel(t, bp.a.target("a.test"))
	tunnelB, readB := bp.tunnel(t, bp.b.target("b.test"))
	streamA, streamB := bp.stream(t, bp.a.target("a.test")), bp.stream(t, bp.b.target("b.test"))

	bp.p.Block([]netip.Addr{bp.a.addr.Addr()})

	if err := tunnelA.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := readA.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("read from a tunnel to an address Block named = %v, want EOF", err)
	}
	if line, err := nextLine(t, streamA); err == nil {
		t.Errorf("a forwarded response from an address Block named sent %q", line)
	}

	if err := tunnelB.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tunnelB, "GET /after HTTP/1.1\r\nHost: b.test\r\n\r\n"); err != nil {
		t.Fatalf("write to a tunnel to another address: %v", err)
	}
	resp, err := http.ReadResponse(readB, nil)
	if err != nil {
		t.Fatalf("read from a tunnel to another address: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(body) != "upstream /after\n" {
		t.Errorf("a tunnel to another address carried %q, %v", body, err)
	}
	close(bp.b.more)
	if line, err := nextLine(t, streamB); err != nil || line != "more\n" {
		t.Errorf("a forwarded response from another address went on with %q, %v", line, err)
	}
}

// A connection that was opening when Block named its address carries
// nothing: the request it was for is answered 502 and never reaches the
// address.
func TestProxyBlockRefusesAConnectionStillOpening(t *testing.T) {
	for _, method := range []string{http.MethodConnect, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			bp := newBlockProxy(t)
			opening, blocked := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(blocked) })
			defer release()
			bp.p.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dialChecked(ctx, network, address)
				close(opening)
				<-blocked
				return conn, err
			}
			conn, err := net.Dial("tcp", bp.proxy.Host)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			target := bp.a.target("a.test")
			request := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
			if method == http.MethodGet {
				request = fmt.Sprintf("GET http://%s/late HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
			}
			if _, err = io.WriteString(conn, request); err != nil {
				t.Fatal(err)
			}
			select {
			case <-opening:
			case <-time.After(5 * time.Second):
				t.Fatal("the request opened no connection through the proxy's dial")
			}
			bp.p.Block([]netip.Addr{bp.a.addr.Addr()})
			release()

			if err = conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway {
				t.Errorf("a request whose connection was opening when Block named its address = %s, want 502", resp.Status)
			}
			if n := bp.a.served.Load(); n != 0 {
				t.Errorf("the address Block named served %d requests", n)
			}
		})
	}
}
