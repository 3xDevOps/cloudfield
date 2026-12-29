package connection_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
)

func TestConnectionStatefulSDKHandshake(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "catalog", Version: "test"}, nil)
	search := tool("search")
	server.AddTool(&search, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "found"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mcp-Session-Id") != "" {
			requests.Add(1)
			if got := r.Header.Get("Mcp-Protocol-Version"); got != "2025-11-25" {
				t.Errorf("%s protocol version = %q, want 2025-11-25", r.Method, got)
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s := open(t, srv, "blue")
	if tools := list(t, s); len(tools) != 1 || tools[0].Name != search.Name {
		t.Fatalf("tools = %+v", tools)
	}
	result, err := s.Call(t.Context(), search.Name, json.RawMessage(`{}`))
	if err != nil || result.Outcome != "success" || len(result.Text) != 1 || result.Text[0] != "found" {
		t.Fatalf("call = %+v, %v", result, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 4 {
		t.Fatalf("session requests = %d, want initialized, list, call and delete", got)
	}
}

func TestConnectionDiscoveryFallbackByStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		plain  string
	}{
		{"method", http.StatusBadRequest, `JSON RPC not handled: "server/discover" unsupported`},
		{"version", http.StatusBadRequest, "Bad Request: Unsupported protocol version"},
		{"methodNotAllowed", http.StatusMethodNotAllowed, "Method Not Allowed"},
		{"unauthorized", http.StatusUnauthorized, ""},
		{"forbidden", http.StatusForbidden, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := connectiontest.NewTracker()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Mcp-Method") != "server/discover" {
					tr.ServeHTTP(w, r)
					return
				}
				if tc.plain != "" {
					http.Error(w, tc.plain, tc.status)
					return
				}
				var req struct{ ID json.RawMessage }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("WWW-Authenticate", "Bearer")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"use initialize"}}`, req.ID)
			}))
			defer srv.Close()
			client := srv.Client()
			base := client.Transport
			client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				res, err := base.RoundTrip(r)
				if err == nil {
					connection.RecordStatus(r.Context(), res.StatusCode)
				}
				return res, err
			})
			s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
				Endpoint: srv.URL, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1,
			})
			if s != nil {
				defer func() { _ = s.Close() }()
			}
			count := tr.Count("", "initialize")
			if tc.plain != "" {
				if err != nil || s == nil || count != 1 || tr.Count("", "notifications/initialized") != 1 {
					t.Fatalf("initialize count = %d, open = %v", count, err)
				}
				return
			}
			var e *connection.Error
			if count != 0 || s != nil || !errors.As(err, &e) || e.StatusCode != tc.status || e.Stage != "open" {
				t.Fatalf("initialize count = %d, want 0 and HTTP %d, got %v", count, tc.status, err)
			}
		})
	}
}

func TestConnectionOpenKeepsNotificationStatus(t *testing.T) {
	tr := connectiontest.NewTracker()
	tr.Legacy = true
	var closed atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			closed.Store(true)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Header.Get("Mcp-Session-Id") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Mcp-Method") != "server/discover" {
			w.Header().Set("Mcp-Session-Id", "blue")
		}
		tr.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client := srv.Client()
	base := client.Transport
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		res, err := base.RoundTrip(r)
		if err == nil {
			connection.RecordStatus(r.Context(), res.StatusCode)
		}
		return res, err
	})
	s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1,
	})
	if s != nil {
		defer func() { _ = s.Close() }()
	}
	var e *connection.Error
	if !errors.As(err, &e) || e.StatusCode != http.StatusUnauthorized || !closed.Load() {
		t.Fatalf("expected 401 and session close, got %v, closed=%v", err, closed.Load())
	}
}

func TestConnectionDiscoveryMethodNotFoundHTTP404(t *testing.T) {
	for _, tc := range []struct {
		name, stage string
		wantInit    int32
	}{
		{"method", "", 1},
		{"endpoint", "open", 0},
		{"otherID", "open", 0},
		{"otherCode", "open", 0},
		{"session", "list", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var initialized atomic.Int32
			srv := replyServer(t, true, func(w http.ResponseWriter, msg replyMessage) bool {
				switch msg.Method {
				case "initialize":
					initialized.Add(1)
					return false
				case "server/discover":
					if tc.name == "endpoint" {
						http.Error(w, "Not Found", http.StatusNotFound)
						return true
					}
				case "tools/list":
					if tc.stage != "list" {
						return false
					}
				default:
					return false
				}
				code := -32601
				if tc.name == "otherID" {
					msg.ID = json.RawMessage(`"other"`)
				}
				if tc.name == "otherCode" {
					code = -32000
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":"not found"}}`, msg.ID, code)
				return true
			})
			s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
				Endpoint: srv.URL, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1,
			})
			if s != nil {
				defer func() { _ = s.Close() }()
				var tools []connection.Tool
				tools, err = s.List(t.Context())
				if err == nil && len(tools) != 4 {
					t.Fatalf("tools = %+v", tools)
				}
			}
			if got := initialized.Load(); got != tc.wantInit {
				t.Fatalf("initialize count = %d, want %d, error = %v", got, tc.wantInit, err)
			}
			if tc.stage == "" && s != nil && err == nil {
				return
			}
			var e *connection.Error
			if !errors.As(err, &e) || e.Stage != tc.stage || e.StatusCode != http.StatusNotFound {
				t.Fatalf("stage = %q, got %v", tc.stage, err)
			}
		})
	}
}

func TestConnectionOpenLostInitializedReplyHasNoStatus(t *testing.T) {
	var sent atomic.Bool
	srv := replyServer(t, true, func(w http.ResponseWriter, msg replyMessage) bool {
		if msg.Method == "notifications/initialized" {
			sent.Store(true)
			panic(http.ErrAbortHandler)
		}
		return false
	})
	s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1,
	})
	if s != nil {
		defer func() { _ = s.Close() }()
	}
	var e *connection.Error
	if !sent.Load() || s != nil || !errors.As(err, &e) || e.Stage != "open" || e.StatusCode != 0 || !errors.Is(err, connection.ErrTransport) {
		t.Fatalf("initialized sent = %v, open = %v", sent.Load(), err)
	}
}
