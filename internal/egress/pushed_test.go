package egress

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// newPushedProxy serves the proxy on loopback to a session at 127.0.0.1
// whose lists come from the returned Pushed, with the link up. Every name
// resolves to the upstream at 127.0.0.1.
func newPushedProxy(t *testing.T) (testProxy, *Pushed, *time.Time, *Proxy) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "upstream "+r.URL.Path+"\n")
	}))
	t.Cleanup(upstream.Close)
	upstreamAddr := netip.MustParseAddrPort(upstream.Listener.Addr().String())
	now := time.Unix(1_000_000, 0)
	pushed := NewPushed()
	pushed.now = func() time.Time { return now }
	pushed.LinkUp()
	bus := &fakeBus{}
	p := New(fakeNetwork{netip.MustParseAddr("127.0.0.1"): "run-1"}, pushed, bus)
	p.lookup = func(context.Context, string) ([]netip.Addr, []netip.Addr, error) {
		return []netip.Addr{upstreamAddr.Addr()}, []netip.Addr{upstreamAddr.Addr()}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(srv.Close)
	proxy, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return testProxy{bus: bus, proxy: proxy, port: fmt.Sprint(upstreamAddr.Port())}, pushed, &now, p
}

func TestPushedListsAnswerTheProxy(t *testing.T) {
	tp, pushed, _, _ := newPushedProxy(t)
	if resp, body, _, _ := tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "the primary has pushed no egress list for session run-1") {
		t.Fatalf("CONNECT before any list = %s %q, want 502 naming the missing list", resp.Status, body)
	}
	if err := pushed.Set("run-1", List{WorkspaceID: "ws-1", Hosts: []string{"allowed.test"}, Generation: 1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	if resp, body, _, _ := tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test = %s %q, want 200", resp.Status, body)
	}
	const denied = "cloudfield: egress to denied.test denied; allow it with cloudfield workspace env egress allow --workspace ws-1 denied.test"
	if resp, body, _, _ := tp.connect(t, "denied.test:443"); resp.StatusCode != http.StatusForbidden || body != denied+"\n" {
		t.Fatalf("CONNECT denied.test = %s %q, want 403 %q", resp.Status, body, denied)
	}
	if notes := tp.bus.notes(); len(notes) != 1 || notes[0] != "run-1: "+denied {
		t.Fatalf("timeline notes = %q, want one: %q", notes, denied)
	}

	if err := pushed.Set("run-1", List{WorkspaceID: "ws-1", Isolated: true, Hosts: AgentHosts, Generation: 1, Version: 2}); err != nil {
		t.Fatal(err)
	}
	const isolated = "cloudfield: egress to allowed.test denied; an isolated session reaches only the agents' own hosts"
	if resp, body, _, _ := tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusForbidden || body != isolated+"\n" {
		t.Fatalf("CONNECT allowed.test from an isolated session = %s %q, want 403 %q", resp.Status, body, isolated)
	}
	if resp, body, _, _ := tp.connect(t, "api.anthropic.com:"+tp.port); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT api.anthropic.com from an isolated session = %s %q, want 200", resp.Status, body)
	}
}

func TestPushedRefusesNewConnectionsOnceTheLinkIsDown(t *testing.T) {
	tp, pushed, now, _ := newPushedProxy(t)
	if err := pushed.Set("run-1", List{WorkspaceID: "ws-1", Hosts: []string{"allowed.test"}, Generation: 1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	resp, body, open, reader := tp.connect(t, "allowed.test:"+tp.port)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test = %s %q, want 200", resp.Status, body)
	}

	pushed.LinkDown()
	*now = now.Add(recheckInterval)
	if resp, body, _, _ = tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test %s after the link went down = %s %q, want 200", recheckInterval, resp.Status, body)
	}
	*now = now.Add(time.Second)
	resp, body, _, _ = tp.connect(t, "allowed.test:"+tp.port)
	if want := "cloudfield: look up session run-1: this machine has not reached its primary for 11s, so it cannot confirm the session's egress list\n"; resp.StatusCode != http.StatusBadGateway || body != want {
		t.Fatalf("CONNECT allowed.test with the link down 11s = %s %q, want 502 %q", resp.Status, body, want)
	}
	if _, err := io.WriteString(open, "GET /open HTTP/1.1\r\nHost: allowed.test\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	tunneled, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read through a tunnel opened before the link went down: %v", err)
	}
	if got, _ := io.ReadAll(tunneled.Body); string(got) != "upstream /open\n" {
		t.Fatalf("through a tunnel opened before the link went down = %q", got)
	}

	pushed.LinkUp()
	resp, body, _, _ = tp.connect(t, "allowed.test:"+tp.port)
	if want := "cloudfield: look up session run-1: the primary has not pushed the egress list of session run-1 again since this machine reached it after an outage\n"; resp.StatusCode != http.StatusBadGateway || body != want {
		t.Fatalf("CONNECT allowed.test before the primary pushed the list again = %s %q, want 502 %q", resp.Status, body, want)
	}
	if err = pushed.Set("run-1", List{WorkspaceID: "ws-1", Hosts: []string{"allowed.test"}, Generation: 1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	if resp, body, _, _ = tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test after the list came again = %s %q, want 200", resp.Status, body)
	}

	pushed.LinkDown()
	*now = now.Add(recheckInterval)
	pushed.LinkUp()
	if resp, body, _, _ = tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT allowed.test after an outage of %s = %s %q; a short outage keeps the lists", recheckInterval, resp.Status, body)
	}
}

func TestPushedStartsWithTheLinkDown(t *testing.T) {
	pushed := NewPushed()
	if err := pushed.Set("run-1", List{WorkspaceID: "ws-1", Hosts: []string{"allowed.test"}, Generation: 1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	started := pushed.downSince
	pushed.now = func() time.Time { return started.Add(recheckInterval + time.Second) }
	if _, err := pushed.GetRun(t.Context(), "run-1"); err == nil || !strings.Contains(err.Error(), "has not reached its primary") {
		t.Fatalf("GetRun before the link ever came up = %v, want the link error", err)
	}
}

func TestPushedKeepsTheNewestList(t *testing.T) {
	pushed := NewPushed()
	hosts := func(id string) string {
		t.Helper()
		ws, err := pushed.GetWorkspace(t.Context(), "ws-1")
		if err != nil {
			t.Fatalf("GetWorkspace after %s: %v", id, err)
		}
		return strings.Join(Hosts(ws.Environment.Egress), ",")
	}
	set := func(run string, l List) error {
		l.WorkspaceID = "ws-1"
		return pushed.Set(domain.RunID(run), l)
	}
	if err := set("run-1", List{Hosts: []string{"a.test"}, Generation: 2, Version: 5}); err != nil {
		t.Fatal(err)
	}
	if err := set("run-1", List{Hosts: []string{"b.test"}, Generation: 2, Version: 4}); err == nil || err.Error() != "egress list of session run-1 has version 4, older than 5" {
		t.Fatalf("an older version = %v", err)
	}
	if err := set("run-1", List{Hosts: []string{"b.test"}, Generation: 1, Version: 9}); err == nil || err.Error() != "egress list of session run-1 is for VM generation 1, older than 2" {
		t.Fatalf("an older generation = %v", err)
	}
	if got := hosts("refused pushes"); got != "a.test" {
		t.Fatalf("hosts after refused pushes = %q, want a.test", got)
	}
	if err := set("run-1", List{Hosts: []string{"a.test"}, Generation: 2, Version: 5}); err != nil {
		t.Fatalf("the same list again = %v, want it kept", err)
	}
	if err := set("run-2", List{Hosts: []string{"c.test"}, Generation: 1, Version: 3}); err != nil {
		t.Fatal(err)
	}
	if got := hosts("an older list of another session"); got != "a.test" {
		t.Fatalf("hosts = %q; another session's older list must not replace the workspace's", got)
	}
	if err := set("run-3", List{Isolated: true, Hosts: AgentHosts, Generation: 1, Version: 6}); err != nil {
		t.Fatal(err)
	}
	if got := hosts("an isolated session's list"); got != "a.test" {
		t.Fatalf("hosts = %q; an isolated session's list is not its workspace's", got)
	}
	if err := set("run-2", List{Hosts: []string{}, Generation: 1, Version: 7}); err != nil {
		t.Fatal(err)
	}
	if got := hosts("an empty list"); got != "" {
		t.Fatalf("hosts = %q; an empty list allows nothing", got)
	}
	for _, run := range []string{"run-1", "run-2"} {
		pushed.Remove(domain.RunID(run))
		if _, err := pushed.GetWorkspace(t.Context(), "ws-1"); err != nil {
			t.Fatalf("GetWorkspace with run-3 left: %v", err)
		}
	}
	pushed.Remove("run-3")
	if _, err := pushed.GetWorkspace(t.Context(), "ws-1"); err == nil {
		t.Fatal("the workspace's list outlived its last session")
	}
}

func TestProxyNeverConnectsToBlockedAddresses(t *testing.T) {
	tp, pushed, _, p := newPushedProxy(t)
	if err := pushed.Set("run-1", List{WorkspaceID: "ws-1", Hosts: []string{"allowed.test"}, Generation: 1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	p.Block([]netip.Addr{netip.MustParseAddr("::ffff:127.0.0.1")})
	const denied = "cloudfield: egress to allowed.test denied: it resolves to 127.0.0.1, and the proxy never connects to the primary this machine runs sessions for"
	if resp, body, _, _ := tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusForbidden || body != denied+"\n" {
		t.Fatalf("CONNECT to the primary's address = %s %q, want 403 %q", resp.Status, body, denied)
	}
	p.Block(nil)
	if resp, body, _, _ := tp.connect(t, "allowed.test:"+tp.port); resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT with nothing blocked = %s %q, want 200", resp.Status, body)
	}
}
