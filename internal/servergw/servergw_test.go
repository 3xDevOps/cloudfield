package servergw

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/webgate"
)

type whoIs struct {
	calls int
	id    sshd.WhoIsIdentity
	err   error
}

func (w *whoIs) WhoIs(context.Context, string) (sshd.WhoIsIdentity, error) {
	w.calls++
	return w.id, w.err
}

type (
	noGit  struct{ sshd.GitTransport }
	noPTY  struct{ sshd.PTYAttacher }
	noRuns struct{ sshd.RunController }
)

func (noRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

func TestTailnetRequestIdentity(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.CreateMember(ctx, &domain.Member{DisplayName: "Alice", TailnetLogin: "alice@example.com", Color: "#e6194b", Role: domain.RoleAdmin}); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	resolver := &whoIs{}
	srv, err := sshd.New(sshd.Config{Addr: "127.0.0.1:0", HostKeyPath: filepath.Join(t.TempDir(), "host_ed25519_key"),
		Store: db, Bus: bus, Git: noGit{}, PTY: noPTY{}, Runs: noRuns{}, WhoIs: resolver})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	g, err := New(Config{SSH: srv})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Close() })
	g.node = []netip.Addr{netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("fd7a:115c:a1e0::1")}

	t.Run("connection return with connections off", func(t *testing.T) {
		before := resolver.calls
		req := httptest.NewRequest(http.MethodGet, "https://dashboard.example/connection/callback?state="+strings.Repeat("s", 43)+"&code=sample", nil)
		req.Header.Set("Accept", "text/html")
		req.RemoteAddr = "100.64.0.2:50000"
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || resolver.calls != before || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status %d, lookups %d, headers %v", w.Code, resolver.calls-before, w.Header())
		}
	})

	alice := sshd.WhoIsIdentity{Login: "alice@example.com", NodeID: "node-alice"}
	ownNode := "the server's own tailnet node; the tailnet dashboard is for a person's own machines: open it from another machine signed in to the tailnet as you"
	for _, tc := range []struct {
		name    string
		remote  string
		id      sshd.WhoIsIdentity
		err     error
		status  int
		message string
	}{
		{"own node refused", "100.64.0.1:50000", alice, nil, http.StatusForbidden, ownNode},
		{"own node over IPv6 refused", "[fd7a:115c:a1e0::1]:50000", alice, nil, http.StatusForbidden, ownNode},
		{"tagged node refused", "100.64.0.3:50000", sshd.WhoIsIdentity{NodeID: "node-ci", Tagged: true}, nil, http.StatusForbidden,
			"tagged tailnet node; the dashboard identifies members by their tailnet login and a tagged node has none"},
		{"lookup failure refused", "100.64.0.2:50000", sshd.WhoIsIdentity{}, errors.New("tailscaled is down"), http.StatusServiceUnavailable,
			"tailnet identity unavailable: sshd: tailnet whois: tailscaled is down"},
		{"member's other node admitted", "100.64.0.2:50000", alice, nil, http.StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver.id, resolver.err = tc.id, tc.err
			paths := []string{"/api/v1/capabilities"}
			if tc.status != http.StatusOK {
				paths = append(paths, "/ws/events")
			}
			if tc.message == ownNode {
				paths = append(paths, "/")
			}
			for _, path := range paths {
				r := httptest.NewRequest(http.MethodGet, path, nil)
				r.RemoteAddr = tc.remote
				if strings.HasPrefix(path, "/ws/") {
					r.Header.Set("Connection", "Upgrade")
					r.Header.Set("Upgrade", "websocket")
					r.Header.Set("Sec-WebSocket-Version", "13")
					r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
				}
				w := httptest.NewRecorder()
				g.ServeHTTP(w, r)
				if path == "/" {
					if w.Code != tc.status || w.Body.String() != tc.message+".\n" {
						t.Fatalf("page: status %d body %q, want %d and the message", w.Code, w.Body, tc.status)
					}
					continue
				}
				if w.Code != tc.status {
					t.Fatalf("%s: status %d, want %d: %s", path, w.Code, tc.status, w.Body)
				}
				if tc.message == "" {
					continue
				}
				var body webgate.ErrorBody
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error == nil || body.Error.Message != tc.message {
					t.Fatalf("%s: body %s, want message %q", path, w.Body, tc.message)
				}
				if want := protocol.CodeDenied; tc.status == http.StatusForbidden && body.Error.Code != want {
					t.Fatalf("%s: code %v, want %v", path, body.Error.Code, want)
				}
			}
		})
	}

	t.Run("own node page refused on a listener", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		g.node = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		g.core.Serve(ln)
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || string(page) != ownNode+".\n" {
			t.Fatalf("status %d body %q, want 403 and the message", resp.StatusCode, page)
		}
	})
}
