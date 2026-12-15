package connection

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/connection/connectiontest"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestConnectionCredentialEchoAfterReadRotation(t *testing.T) {
	for _, format := range []string{"json", "sse", "page"} {
		t.Run(format, func(t *testing.T) {
			ctx := t.Context()
			f := testOAuth(t)
			m := f.login(t)
			before, err := f.credential(ctx, m, "")
			if err != nil {
				t.Fatal(err)
			}
			var attempts atomic.Int32
			tracker := connectiontest.NewTracker()
			tracker.Account = f.auth.Authorize
			tracker.PageSize = 2
			target := "tools/call"
			if format == "page" {
				target = "tools/list"
			}
			f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					f.auth.ServeHTTP(w, r)
					return
				}
				if r.Header.Get("Mcp-Method") != target {
					tracker.ServeHTTP(w, r)
					return
				}
				n := attempts.Add(1)
				if r.Header.Get("Authorization") == "Bearer "+before.Access {
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if f.auth.Authorize(r) != "reader" {
					t.Error("expected a rotated credential")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if format == "page" && n == 2 {
					tracker.ServeHTTP(w, r)
					return
				}
				var req struct{ ID json.RawMessage }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch format {
				case "json":
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":%q}]}}`, req.ID, before.Access)
				case "sse":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","id":%s,"result":{"content":[],"structuredContent":{"value":%q}}}`+"\n\n", req.ID, before.Access)
				case "page":
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"read","description":%q,"inputSchema":{"type":"object"}}]}}`, req.ID, before.Access)
				}
			}))
			tr, err := f.Transport(ctx, m, false)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Open(ctx, tr)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			tools, err := s.List(ctx)
			if format == "page" {
				if tools != nil || attempts.Load() != 3 {
					t.Fatal("expected the complete list to stop at the second page")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var result Result
				result, err = s.Call(ctx, "search_issues", json.RawMessage("{}"))
				if result.Outcome != "stopped" || len(result.Text) != 0 || result.Structured != nil || attempts.Load() != 2 {
					t.Fatal("expected the read to stop with no content after one retry")
				}
			}
			var e *Error
			var auth *AuthError
			if !errors.As(err, &e) || e.Outside != "" || !errors.As(err, &auth) || auth.Code != "credential" ||
				strings.Contains(err.Error(), before.Access) || f.auth.Count("reader", "refresh_token") != 1 {
				t.Fatal("expected a private credential refusal and one rotation")
			}
		})
	}
}

func TestConnectionWrite401PreparesNextOperation(t *testing.T) {
	for _, tc := range []struct {
		kind, method string
		status       int
	}{
		{"oauth", "tools/call", 401},
		{"oauth-no-expiry", "tools/call", 401},
		{"oauth", "tools/list", 401},
		{"oauth", "server/discover", 401},
		{"oauth", "tools/call", 403},
		{"bearer", "tools/call", 401},
	} {
		t.Run(fmt.Sprintf("%s/%s/%d", tc.kind, tc.method, tc.status), func(t *testing.T) {
			ctx := t.Context()
			var service *SignIns
			var m domain.ConnectionMember
			var issuer *connectiontest.OAuth
			tracker := connectiontest.NewTracker()
			if tc.kind != "bearer" {
				f := testOAuth(t)
				if tc.kind == "oauth-no-expiry" {
					mux := http.NewServeMux()
					mux.Handle("/", f.auth)
					mux.Handle("/mcp", f.tracker)
					mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
						rec := httptest.NewRecorder()
						f.auth.ServeHTTP(rec, r)
						var token map[string]json.RawMessage
						if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &token) != nil {
							t.Error("expected an OAuth token response")
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						delete(token, "expires_in")
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(token)
					})
					f.net = testNetwork(t, mux)
				}
				m = f.login(t)
				service, issuer = f.SignIns, f.auth
				tracker.Account = issuer.Authorize
			} else {
				issuer = connectiontest.NewOAuth()
				var err error
				service, err = OpenSignIns(ctx, t.TempDir(), fakeStore("bearer"), testProbe)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = service.Close() }()
				m, err = service.Token(ctx, Person{Member: "member", Device: "laptop"}, "one", 1, "", "made-up-access", allow)
				if err != nil {
					t.Fatal(err)
				}
			}
			before, err := service.credential(ctx, m, "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.kind == "oauth-no-expiry" && !before.Expiry.IsZero() {
				t.Fatal("expected a credential without an expiry")
			}
			var attempts, writes atomic.Int32
			service.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					issuer.ServeHTTP(w, r)
					return
				}
				if r.Method == http.MethodDelete {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				method := r.Header.Get("Mcp-Method")
				if method == "server/discover" {
					w.Header().Set("Mcp-Session-Id", "test")
				}
				if method == "tools/call" {
					writes.Add(1)
				}
				same := r.Header.Get("Authorization") == "Bearer "+before.Access
				if same != (attempts.Load() == 0 || tc.status == 403) {
					t.Error("unexpected credential for operation")
				}
				if method == tc.method && attempts.Add(1) == 1 {
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(tc.status)
					if tc.kind == "bearer" {
						fmt.Fprint(w, before.Access)
					}
					return
				}
				tracker.ServeHTTP(w, r)
			}))
			write := func() error {
				tr, err := service.Transport(ctx, m, true)
				if err != nil {
					return err
				}
				s, err := Open(ctx, tr)
				if err != nil {
					return err
				}
				defer func() { _ = s.Close() }()
				if _, err = s.List(ctx); err != nil {
					return err
				}
				_, err = s.Call(ctx, "create_issue", json.RawMessage(`{"title":"test"}`))
				return err
			}
			err = write()
			var auth *AuthError
			var e *Error
			var sent int32
			if tc.method == "tools/call" {
				sent = 1
			}
			if !errors.As(err, &e) || e.Dispatched != (sent == 1) || !errors.As(err, &auth) || auth.StatusCode != tc.status ||
				auth.NeedsSignIn != (tc.kind == "bearer") || attempts.Load() != 1 || writes.Load() != sent || issuer.Count("reader", "refresh_token") != 0 {
				t.Fatal("expected one refusal and no automatic retry", err)
			}
			err = write()
			if tc.kind == "bearer" {
				got, readErr := service.store.GetConnectionMember(ctx, m.MemberID, m.ConnectionID, m.Generation)
				if readErr != nil || got.State != "needs_signin" || !errors.As(err, &auth) || !auth.NeedsSignIn || writes.Load() != sent {
					t.Fatal("expected sign-in before another write")
				}
				return
			}
			rotations := 0
			if tc.status == 401 {
				rotations = 1
			}
			if err != nil || attempts.Load() != 2 || writes.Load() != sent+1 || issuer.Count("reader", "refresh_token") != rotations {
				t.Fatal("expected the next operation to dispatch once", err)
			}
		})
	}
}
