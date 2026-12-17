package localgw

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type siteBackend struct {
	verbStubBackend
	server net.Addr
	dials  atomic.Int32
}

func (b *siteBackend) Forward(target string, port uint32) (io.ReadWriteCloser, error) {
	b.dials.Add(1)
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
		w.WriteHeader(http.StatusNotFound)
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
	defer g.Close()
	post := func(verb, body string) {
		t.Helper()
		resp := do(g, http.MethodPost, "/local/v1/forward."+verb, body, true)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", verb, resp.Code, resp.Body)
		}
	}
	post("watch", `{"run_id":"one"}`)
	post("watch", `{"run_id":"one"}`)
	watch := g.watchSites("one")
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
	watch.update(g, ports)
	params := fmt.Sprintf(`{"target":"run:one","port":%d}`, port)
	post("stop", params)
	watch.update(g, nil)
	watch.update(g, ports)
	if got := g.local.forward.Status(); len(got) != 0 || backend.dials.Load() != 1 {
		t.Fatalf("after stop: forwards %+v, dials %d", got, backend.dials.Load())
	}
	post("site", params)
	if site, ok := g.local.forward.Lookup("run:one", port); !ok || site.Scheme != "http" {
		t.Fatalf("manual restart failed: %+v", site)
	}
	watch.retire(g)
	if got := g.local.forward.Status(); len(got) != 0 {
		t.Fatalf("retired run still forwarding: %+v", got)
	}
}
