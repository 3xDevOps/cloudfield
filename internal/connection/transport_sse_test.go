package connection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
)

func TestConnectionGuardedSSE(t *testing.T) {
	testGuardedSSE(t, "")
}

func TestConnectionGuardedSSEAfterPrimingID(t *testing.T) {
	testGuardedSSE(t, "id: 42\r\n\r\n")
}

func testGuardedSSE(t *testing.T, prime string) {
	t.Helper()
	const token = "made-up-access"
	for _, scenario := range []string{"ping", "cancel", "limit", "literal", "escaped"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			lifetime, cancel := context.WithCancel(ctx)
			defer cancel()
			tracker := connectiontest.NewTracker()
			tracker.Legacy = true
			var calls, replies atomic.Int32
			pong := make(chan struct{}, 1)
			closed := make(chan struct{})
			n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("expected the member's bearer")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				body, err := io.ReadAll(r.Body)
				var msg struct {
					Method     string
					ID, Result json.RawMessage
				}
				if err != nil || json.Unmarshal(body, &msg) != nil {
					t.Error("expected JSON-RPC")
					return
				}
				switch msg.Method {
				case "":
					if string(msg.ID) != `"check"` || string(msg.Result) != "{}" {
						t.Error("expected a ping reply")
					}
					w.WriteHeader(http.StatusAccepted)
					if replies.Add(1) == 1 {
						pong <- struct{}{}
					}
				case "tools/call":
					calls.Add(1)
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
					_, _ = fmt.Fprint(w, prime+"data: "+`{"jsonrpc":"2.0","id":"check","method":"ping"}`+"\r\n\r\n")
					w.(http.Flusher).Flush()
					select {
					case <-pong:
					case <-ctx.Done():
						return
					}
					text := "posted"
					switch scenario {
					case "cancel":
						cancel()
						select {
						case <-r.Context().Done():
							close(closed)
						case <-ctx.Done():
						}
						return
					case "limit":
						_, _ = fmt.Fprintf(w, ": %s\n\n: %s\n\n", strings.Repeat("a", 1<<19), strings.Repeat("b", 1<<19))
					case "literal":
						text = token
					case "escaped":
						text = `ma\u0064e-up-access`
					}
					_, _ = fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","id":%s,`+"\n"+"data: "+`"result":{"content":[{"type":"text","text":"%s"}]}}`+"\n\n", msg.ID, text)
				default:
					r.Body = io.NopCloser(bytes.NewReader(body))
					tracker.ServeHTTP(w, r)
				}
			}))
			auth, err := OpenSignIns(ctx, t.TempDir(), fakeStore("bearer"), testProbe)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = auth.Close() }()
			auth.net = n
			m, err := auth.Token(ctx, Person{Member: "member", Device: "laptop"}, "one", 1, "", token, allow)
			if err != nil {
				t.Fatal(err)
			}
			tr, err := auth.Transport(lifetime, m, true)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Open(ctx, tr)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			if _, err = s.List(ctx); err != nil {
				t.Fatal(err)
			}
			result, err := s.Call(ctx, "comment", json.RawMessage("{}"))
			if calls.Load() != 1 || replies.Load() != 1 {
				t.Fatalf("calls = %d, ping replies = %d", calls.Load(), replies.Load())
			}
			if scenario == "ping" {
				if err != nil || result.Outcome != "success" || len(result.Text) != 1 || result.Text[0] != "posted" {
					t.Fatal("expected a completed call")
				}
				return
			}
			var e *Error
			if !errors.As(err, &e) || e.Stage != "call" || !e.Dispatched || e.Outside != "" || result.Outcome != "stopped" || len(result.Text) != 0 || result.Structured != nil {
				t.Fatal("expected a stopped call with no outside content")
			}
			switch scenario {
			case "limit":
				if !errors.Is(err, ErrLimit) {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				select {
				case <-closed:
				case <-ctx.Done():
					t.Fatal("expected the server stream to close")
				}
			default:
				var refusal *AuthError
				if !errors.As(err, &refusal) || refusal.Code != "credential" || strings.Contains(err.Error(), token) {
					t.Fatal("expected a private credential refusal")
				}
			}
		})
	}
}

func TestConnectionGuardedListPing401StopsBeforeWrite(t *testing.T) {
	f := testOAuth(t)
	m := f.login(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var replies, calls atomic.Int32
	replied := make(chan struct{})
	f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			f.auth.ServeHTTP(w, r)
			return
		}
		switch r.Header.Get("Mcp-Method") {
		case "tools/list":
			var msg struct{ ID json.RawMessage }
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
				t.Error(err)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: "+`{"jsonrpc":"2.0","id":"check","method":"ping"}`+"\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-replied:
				_, _ = fmt.Fprintf(w, "data: "+`{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"comment","inputSchema":{"type":"object"}}]}}`+"\n\n", msg.ID)
			case <-ctx.Done():
				t.Error("expected a ping reply")
			}
		case "":
			var msg struct{ ID, Result json.RawMessage }
			if json.NewDecoder(r.Body).Decode(&msg) != nil || string(msg.ID) != `"check"` || string(msg.Result) != "{}" {
				t.Error("expected a ping reply")
			}
			replies.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		case "tools/call":
			calls.Add(1)
			w.WriteHeader(http.StatusForbidden)
		default:
			f.tracker.ServeHTTP(w, r)
		}
	}))
	tr, err := f.Transport(ctx, m, true)
	if err != nil {
		t.Fatal(err)
	}
	client := tr.(*mcp.StreamableClientTransport).HTTPClient
	base := client.Transport
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		resp, roundTripErr := base.RoundTrip(r)
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Method") == "" {
			close(replied)
		}
		return resp, roundTripErr
	})
	s, err := Open(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	tools, listErr := s.List(ctx)
	result, callErr := s.Call(ctx, "comment", json.RawMessage("{}"))
	_ = s.Close()
	var list, call *Error
	var auth *AuthError
	if tools != nil || !errors.As(listErr, &list) || list.Stage != "list" || list.Dispatched ||
		!errors.As(listErr, &auth) || auth.StatusCode != http.StatusUnauthorized || auth.NeedsSignIn {
		t.Fatal("expected a list refusal", listErr)
	}
	if !errors.As(callErr, &call) || call.Dispatched || !errors.Is(callErr, ErrInvalidCall) || result.Outcome != "stopped" ||
		replies.Load() != 1 || calls.Load() != 0 || f.auth.Count("reader", "refresh_token") != 0 {
		t.Fatal("expected one ping reply and a stopped write", callErr)
	}
	if _, err := f.Transport(ctx, m, true); err != nil || f.auth.Count("reader", "refresh_token") != 1 {
		t.Fatal("expected a rotation before the next operation", err)
	}
}
