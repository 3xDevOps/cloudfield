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

	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
				if decodeErr := json.NewDecoder(r.Body).Decode(&req); decodeErr != nil {
					t.Error(decodeErr)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch format {
				case "json":
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":%q}]}}`, req.ID, before.Access)
				case "sse":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","id":%s,"result":{"content":[],"structuredContent":{"value":%q}}}`+"\n\n", req.ID, before.Access)
				case "page":
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"read","description":%q,"inputSchema":{"type":"object"}}]}}`, req.ID, before.Access)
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
						_, _ = fmt.Fprint(w, before.Access)
					}
					return
				}
				tracker.ServeHTTP(w, r)
			}))
			write := func() error {
				tr, writeErr := service.Transport(ctx, m, true)
				if writeErr != nil {
					return writeErr
				}
				s, writeErr := Open(ctx, tr)
				if writeErr != nil {
					return writeErr
				}
				defer func() { _ = s.Close() }()
				if _, writeErr = s.List(ctx); writeErr != nil {
					return writeErr
				}
				_, writeErr = s.Call(ctx, "create_issue", json.RawMessage(`{"title":"test"}`))
				return writeErr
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

func TestConnectionTemporaryRefreshSurvivesSessionDelete401(t *testing.T) {
	testTemporaryRefresh(t, "list", http.StatusServiceUnavailable)
}

func TestConnectionRefresh400DoesNotFallbackToInitialize(t *testing.T) {
	testTemporaryRefresh(t, "open", http.StatusBadRequest)
}

func testTemporaryRefresh(t *testing.T, stage string, status int) {
	t.Helper()
	ctx := t.Context()
	f := testOAuth(t)
	m := f.login(t)
	before, err := f.readMember(m)
	if err != nil {
		t.Fatal(err)
	}
	var refreshes, deletes, posts atomic.Int32
	f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if r.PostFormValue("refresh_token") != before.Refresh {
				t.Error("expected the original grant")
			}
			if refreshes.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = fmt.Fprint(w, `{"error":"temporarily_unavailable"}`)
				return
			}
			f.auth.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			if r.Header.Get("Mcp-Session-Id") != "test" {
				t.Error("expected the discovery session")
			}
		} else {
			posts.Add(1)
			if stage == "list" && r.Header.Get("Mcp-Method") == "server/discover" {
				w.Header().Set("Mcp-Session-Id", "test")
				f.tracker.ServeHTTP(w, r)
				return
			}
		}
		if r.Header.Get("Authorization") == "Bearer "+before.Access {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.tracker.ServeHTTP(w, r)
	}))
	list := func() error {
		tr, listErr := f.Transport(ctx, m, false)
		if listErr != nil {
			return listErr
		}
		s, listErr := Open(ctx, tr)
		if listErr != nil {
			return listErr
		}
		_, listErr = s.List(ctx)
		return errors.Join(listErr, s.Close())
	}
	err = list()
	var e *Error
	var auth *AuthError
	if !errors.As(err, &e) || e.Stage != stage || e.StatusCode != http.StatusUnauthorized ||
		!errors.As(err, &auth) || auth.Operation != "refresh" || auth.StatusCode != status ||
		auth.Code != "temporarily_unavailable" || auth.NeedsSignIn {
		t.Fatal("expected a temporary refresh refusal", err)
	}
	var wantDeletes int32
	if stage == "list" {
		wantDeletes = 1
	}
	if refreshes.Load() != 1 || posts.Load() != 1+wantDeletes || deletes.Load() != wantDeletes {
		t.Fatal("refreshes", refreshes.Load(), "resource POSTs", posts.Load(), "DELETEs", deletes.Load())
	}
	if got, err := f.db.GetConnectionMember(ctx, m.MemberID, m.ConnectionID, m.Generation); err != nil || got != m {
		t.Fatal("expected the active epoch", err)
	}
	if saved, err := f.readMember(m); err != nil || saved.Access != before.Access || saved.Refresh != before.Refresh {
		t.Fatal("expected the original grant", err)
	}
	if err := list(); err != nil {
		t.Fatal(err)
	}
	if saved, err := f.readMember(m); err != nil || saved.Refresh == before.Refresh || refreshes.Load() != 2 || f.auth.Count("reader", "refresh_token") != 1 {
		t.Fatal("expected one rotation on the next operation", err)
	}
}

func TestConnectionExchangeRejectsBasicWireCredentialEcho(t *testing.T) {
	const issuer = "https://issuer.example.com"
	for _, operation := range []string{"exchange", "refresh"} {
		t.Run(operation, func(t *testing.T) {
			ctx := t.Context()
			f := testOAuth(t)
			c := f.db.configs["one"]
			o := OAuthConfig{
				ClientMode: "registered", ClientID: "sample", AuthMethod: "client_secret_basic", AnyPort: true,
				Issuer: issuer, AuthorizationEndpoint: issuer + "/authorize", TokenEndpoint: issuer + "/token",
			}
			c.Generation++
			c.OAuthMode, c.OAuthDigest = o.ClientMode, OAuthDigest(o)
			_, err := f.Configure(ctx, c.Endpoint, o, "sample-secret", c.Disabled, func() (domain.Connection, error) {
				f.db.configs[c.ID] = c
				return c, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			var echoes, unexpected atomic.Int32
			tracker := connectiontest.NewTracker()
			f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch "https://" + r.Host + r.URL.Path {
				case c.Endpoint:
					switch r.Header.Get("Authorization") {
					case "":
						w.WriteHeader(http.StatusUnauthorized)
					case "Bearer sample-access":
						tracker.ServeHTTP(w, r)
					default:
						unexpected.Add(1)
						w.WriteHeader(http.StatusUnauthorized)
					}
				case testOrigin + "/.well-known/oauth-protected-resource/mcp":
					_, _ = fmt.Fprintf(w, `{"resource":%q,"authorization_servers":[%q]}`, c.Endpoint, issuer)
				case issuer + "/.well-known/oauth-authorization-server":
					_, _ = fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"response_types_supported":["code"],"code_challenge_methods_supported":["S256"],"token_endpoint_auth_methods_supported":["client_secret_basic"]}`, issuer, issuer+"/authorize", issuer+"/token")
				case issuer + "/token":
					value, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Basic ")
					if !ok || value == "" {
						t.Error("expected Basic client authentication")
					}
					if operation == "refresh" && r.PostFormValue("grant_type") == "authorization_code" {
						_, _ = fmt.Fprint(w, `{"token_type":"Bearer","access_token":"sample-access","refresh_token":"sample-refresh","expires_in":1}`)
						return
					}
					echoes.Add(1)
					_, _ = fmt.Fprintf(w, `{"token_type":"Bearer","access_token":%q}`, value)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			start, err := f.Handle(ctx, f.p, protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{ConnectionID: c.ID, Generation: c.Generation, Port: 45987}, allow)
			if err != nil {
				t.Fatal(err)
			}
			params := protocol.ConnectionSignInParams{Handle: start.Handle, ConnectionReturn: protocol.ConnectionReturn{State: start.State, Code: "sample-code", Issuer: issuer}}
			_, err = f.Handle(ctx, f.p, protocol.MethodConnectionSignInFinish, params, allow)
			if operation == "refresh" {
				if err != nil {
					t.Fatal(err)
				}
				m, readErr := f.db.GetConnectionMember(ctx, f.p.Member, c.ID, c.Generation)
				if readErr != nil {
					t.Fatal(readErr)
				}
				tr, refreshErr := f.Transport(ctx, m, false)
				err = refreshErr
				if err == nil {
					var session *Session
					session, err = Open(ctx, tr)
					if session != nil {
						_ = session.Close()
					}
				}
			}
			var auth *AuthError
			if !errors.As(err, &auth) || auth.Operation != operation || auth.Code != "invalid_response" || echoes.Load() != 1 || unexpected.Load() != 0 {
				t.Fatal("expected the issuer credential to stay at the token endpoint", err)
			}
		})
	}
}
