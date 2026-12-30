package localgw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type siteBackend struct {
	verbStubBackend
	server  net.Addr
	dials   atomic.Int32
	failure error
}

func (b *siteBackend) Forward(target string, port uint32) (io.ReadWriteCloser, error) {
	b.dials.Add(1)
	if b.failure != nil {
		return nil, b.failure
	}
	if target != "run:one" || int(port) != b.server.(*net.TCPAddr).Port {
		return nil, fmt.Errorf("unexpected probe %s %d", target, port)
	}
	return net.Dial("tcp", b.server.String())
}

func TestForwardWatchDetectsSitesAndHonorsStopAcrossRestarts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("unexpected probe method: %s", r.Method)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	ports := []protocol.DevPort{
		{Port: 5432, Address: "0.0.0.0", Process: "postgres"},
		{Port: 3000, Address: "127.0.0.11"},
		{Port: port, Address: "127.0.0.1"},
	}
	result, _ := json.Marshal(protocol.DevPortListResult{Ports: ports})
	backend := &siteBackend{server: server.Listener.Addr()}
	backend.results = map[string]json.RawMessage{protocol.MethodDevPortList: result}
	g := newVerbGateway(t, backend, cli.Config{})
	defer func() { _ = g.Close() }()
	post := func(verb, body string) {
		t.Helper()
		resp := do(g, http.MethodPost, "/local/v1/forward."+verb, body, true)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", verb, resp.Code, resp.Body)
		}
	}
	post("watch", `{"run_id":"one"}`)
	post("watch", `{"run_id":"one"}`)
	watch := g.watchSites("one", false)
	deadline := time.Now().Add(3 * time.Second)
	for {
		site, ok := g.local.forward.Lookup("run:one", port)
		if ok && site.Scheme == "http" && site.LocalPort != port {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("website not forwarded: %+v", g.local.forward.Status())
		}
		time.Sleep(time.Millisecond)
	}
	watch.poll(g, "one")
	params := fmt.Sprintf(`{"target":"run:one","port":%d}`, port)
	post("stop", params)
	watch.update(g, nil, true, time.Now())
	watch.poll(g, "one")
	if got := g.local.forward.Status(); len(got) != 0 || backend.dials.Load() != 1 {
		t.Fatalf("after stop: forwards %+v, dials %d", got, backend.dials.Load())
	}
	post("site", params)
	if site, ok := g.local.forward.Lookup("run:one", port); !ok || site.Scheme != "http" {
		t.Fatalf("manual restart failed: %+v", site)
	}
	backend.mu.Lock()
	backend.errs = map[string]*protocol.Error{protocol.MethodDevPortList: {Code: protocol.CodeDenied}}
	backend.mu.Unlock()
	watch.poll(g, "one")
	if got := g.local.forward.Status(); len(got) != 0 {
		t.Fatalf("retired run still forwarding: %+v", got)
	}
}

func TestForwardSiteExplainsUnreachablePorts(t *testing.T) {
	for _, tc := range []struct {
		failure error
		want    string
	}{
		{context.DeadlineExceeded, "timed out"},
		{&ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "session access denied"}, "session access denied"},
		{&ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "connect: connection refused"}, "connection refused"},
		{io.EOF, "closed the connection"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			g := newVerbGateway(t, &siteBackend{failure: tc.failure}, cli.Config{})
			defer func() { _ = g.Close() }()
			resp := do(g, http.MethodPost, "/local/v1/forward.site", `{"target":"run:one","port":31873}`, true)
			perr := decodeError(t, resp.Body.Bytes())
			if perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, tc.want) || !strings.Contains(perr.Message, "31873") {
				t.Fatalf("opening unavailable port: %+v", perr)
			}
		})
	}
}

func TestForwardSiteRestartsRecheckServiceAndReuseRemappedPort(t *testing.T) {
	var management atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if management.Load() {
			w.Header().Set("Content-Type", "application/json")
		} else {
			w.Header().Set("Content-Type", "text/html")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	backend := &siteBackend{server: server.Listener.Addr()}
	g := newVerbGateway(t, backend, cli.Config{})
	defer func() { _ = g.Close() }()
	watch := &siteWatch{ctx: g.ctx, target: "run:one", ports: make(map[int]siteCandidate)}
	ports := []protocol.DevPort{{Port: port, Address: "127.0.0.1"}}
	now := time.Now()
	watch.update(g, ports, true, now)
	original, ok := g.local.forward.Lookup("run:one", port)
	if !ok || original.LocalPort == port {
		t.Fatalf("expected a remapped site: %+v", original)
	}
	watch.update(g, nil, true, now.Add(sitePoll))
	if _, ok := g.local.forward.Lookup("run:one", port); ok {
		t.Fatal("forward was active without a verified listener")
	}
	watch.update(g, ports, true, now.Add(2*sitePoll))
	if resumed, ok := g.local.forward.Lookup("run:one", port); !ok || resumed.LocalPort != original.LocalPort || backend.dials.Load() != 2 {
		t.Fatalf("site lost its mapping or skipped verification: %+v, dials %d", resumed, backend.dials.Load())
	}
	watch.update(g, nil, true, now.Add(3*sitePoll))
	management.Store(true)
	watch.update(g, ports, true, now.Add(4*sitePoll))
	if _, ok := g.local.forward.Lookup("run:one", port); ok {
		t.Fatal("reopened the mapping onto a management service")
	}
	management.Store(false)
	watch.update(g, nil, true, now.Add(5*sitePoll))
	watch.update(g, ports, true, now.Add(6*sitePoll))
	watch.update(g, nil, false, now.Add(7*sitePoll))
	watch.update(g, ports, false, now.Add(12*sitePoll))
	if _, ok := g.local.forward.Lookup("run:one", port); ok {
		t.Fatal("a manual-only monitor reopened a site after the restart window")
	}
}

func TestForwardSiteRestoresManuallySelectedAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	for _, discover := range []bool{false, true} {
		g := newVerbGateway(t, &siteBackend{server: server.Listener.Addr()}, cli.Config{})
		resp := do(g, http.MethodPost, "/local/v1/forward.site", fmt.Sprintf(`{"target":"run:one","port":%d}`, port), true)
		if resp.Code != http.StatusOK {
			t.Fatalf("API open: %d %s", resp.Code, resp.Body)
		}
		watch := g.watchSites("one", discover)
		ports := []protocol.DevPort{{Port: port, Address: "127.0.0.1", Process: "uvicorn"}}
		now := time.Now()
		watch.update(g, ports, discover, now)
		initial, ok := g.local.forward.Lookup("run:one", port)
		if !ok {
			t.Fatal("API missing before restart")
		}
		watch.update(g, nil, discover, now.Add(sitePoll))
		watch.update(g, ports, discover, now.Add(2*sitePoll))
		resumed, ok := g.local.forward.Lookup("run:one", port)
		if !ok || resumed.LocalPort != initial.LocalPort || resumed.Scheme != "http" {
			t.Fatalf("API after restart with discovery=%t: %+v", discover, resumed)
		}
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Opening an address must not turn on what the member turned off in Ports; the switch there still does.
func TestForwardSiteKeepsAStoppedSiteOffUnlessAskedToStart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	g := newVerbGateway(t, &siteBackend{server: server.Listener.Addr()}, cli.Config{})
	defer func() { _ = g.Close() }()
	site := fmt.Sprintf(`{"target":"run:one","port":%d}`, port)
	open := fmt.Sprintf(`{"target":"run:one","port":%d,"keep_stopped":true}`, port)
	if w := do(g, http.MethodPost, "/local/v1/forward.site", open, true); w.Code != http.StatusOK {
		t.Fatalf("open: %d %s", w.Code, w.Body)
	}
	if w := do(g, http.MethodPost, "/local/v1/forward.stop", site, true); w.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
	if w := do(g, http.MethodPost, "/local/v1/forward.site", open, true); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "is turned off") {
		t.Fatalf("open after stop: %d %s", w.Code, w.Body)
	}
	if _, ok := g.local.forward.Lookup("run:one", port); ok {
		t.Fatal("opening an address turned a stopped forward on")
	}
	if w := do(g, http.MethodPost, "/local/v1/forward.site", site, true); w.Code != http.StatusOK {
		t.Fatalf("switch on: %d %s", w.Code, w.Body)
	}
}

func TestForwardSiteMonitorsOnlyTheRequestedPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	ports := []protocol.DevPort{{Port: port, Address: "::1"}, {Port: 31873, Address: "0.0.0.0", Process: "node"}}
	result, _ := json.Marshal(protocol.DevPortListResult{Ports: ports})
	backend := &siteBackend{server: server.Listener.Addr()}
	backend.results = map[string]json.RawMessage{protocol.MethodDevPortList: result}
	g := newVerbGateway(t, backend, cli.Config{})
	defer func() { _ = g.Close() }()
	resp := do(g, http.MethodPost, "/local/v1/forward.site", fmt.Sprintf(`{"target":"run:one","port":%d}`, port), true)
	if resp.Code != http.StatusOK {
		t.Fatalf("manual open: %d %s", resp.Code, resp.Body)
	}
	watch := g.watchSites("one", false)
	watch.poll(g, "one")
	if got := backend.dials.Load(); got != 1 {
		t.Fatalf("manual open probed other listeners: %d dials", got)
	}
	original, ok := g.local.forward.Lookup("run:one", port)
	if !ok {
		t.Fatal("manual site disappeared")
	}
	now := time.Now()
	watch.update(g, nil, false, now)
	watch.update(g, ports, false, now.Add(sitePoll))
	if resumed, ok := g.local.forward.Lookup("run:one", port); !ok || resumed.LocalPort != original.LocalPort || backend.dials.Load() != 2 {
		t.Fatalf("manual restart: %+v, dials %d", resumed, backend.dials.Load())
	}
	backend.mu.Lock()
	backend.errs = map[string]*protocol.Error{protocol.MethodDevPortList: {Code: protocol.CodeInvalidState}}
	backend.mu.Unlock()
	watch.poll(g, "one")
	if got := g.local.forward.Status(); len(got) != 0 {
		t.Fatalf("paused run still forwarding: %+v", got)
	}
}

func TestForwardDiscoveryRetriesSlowStartsWithoutStarvingOtherPorts(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	backend := &siteBackend{server: server.Listener.Addr()}
	g := newVerbGateway(t, backend, cli.Config{})
	defer func() { _ = g.Close() }()
	watch := &siteWatch{ctx: g.ctx, target: "run:one", ports: make(map[int]siteCandidate)}
	var listeners []protocol.DevPort
	for i := range 8 {
		listeners = append(listeners, protocol.DevPort{Port: 3000 + i, Address: "0.0.0.0"})
	}
	listeners = append(listeners, protocol.DevPort{Port: port, Address: "127.0.0.1"})
	now := time.Now()
	watch.update(g, listeners, true, now)
	watch.update(g, listeners, true, now.Add(sitePoll))
	if requests.Load() != 1 {
		t.Fatal("failing tunnels starved the website at the end of the list")
	}
	watch.update(g, listeners, true, now.Add(sitePoll+time.Second))
	if requests.Load() != 1 {
		t.Fatal("retried a starting web server without backoff")
	}
	watch.update(g, listeners, true, now.Add(2*sitePoll))
	if site, ok := g.local.forward.Lookup("run:one", port); !ok || site.Scheme != "http" {
		t.Fatalf("no forwarding after the server became ready: %+v", site)
	}
}

// An SSH stream opener can retry on the replacement connection if the
// original connection goes away during the open.
type relinkSiteBackend struct {
	hangingForwardBackend
	stream net.Conn
}

func (b *relinkSiteBackend) Forward(string, uint32) (io.ReadWriteCloser, error) {
	close(b.opening)
	<-b.released
	return b.stream, nil
}

func TestForwardProbeDoesNotFollowRelink(t *testing.T) {
	client, replacement := net.Pipe()
	defer func() { _ = replacement.Close() }()
	backend := &relinkSiteBackend{stream: client}
	backend.opening, backend.released = make(chan struct{}), make(chan struct{})
	g := newVerbGateway(t, backend, cli.Config{Addr: "old:2222"})
	defer func() { _ = g.Close() }()
	done := make(chan int, 1)
	go func() {
		done <- do(g, http.MethodPost, "/local/v1/forward.site", `{"target":"run:one","port":31873}`, true).Code
	}()
	select {
	case <-backend.opening:
	case <-time.After(3 * time.Second):
		t.Fatal("website probe did not dial")
	}
	g.local.switching.Lock()
	g.moveTo(cli.Config{Addr: "new:2222"}, nil)
	g.local.switching.Unlock()
	_ = replacement.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, err := replacement.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("old website probe reached replacement server: read %d, %v", n, err)
	}
	if code := <-done; code == http.StatusOK || len(g.local.forward.Status()) != 0 {
		t.Fatalf("probe from previous link became a forward: status %d", code)
	}
}
