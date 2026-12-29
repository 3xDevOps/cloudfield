package connection_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
)

type replyMessage struct {
	Method string
	ID     json.RawMessage
	Result json.RawMessage
	done   <-chan struct{}
}

func replyServer(t *testing.T, legacy bool, respond func(http.ResponseWriter, replyMessage) bool) *httptest.Server {
	t.Helper()
	tr := connectiontest.NewTracker()
	tr.Legacy = legacy
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		msg := replyMessage{done: r.Context().Done()}
		if err = json.Unmarshal(body, &msg); err != nil {
			t.Error(err)
			return
		}
		if !respond(w, msg) {
			r.Body = io.NopCloser(bytes.NewReader(body))
			tr.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestConnectionPinUsesExactWireKeys(t *testing.T) {
	var pages atomic.Int32
	srv := replyServer(t, false, func(w http.ResponseWriter, msg replyMessage) bool {
		if msg.Method != "tools/list" {
			return false
		}
		fields := `"inputSchema":{"type":"object"}`
		if pages.Add(1) == 2 {
			fields = `"inputSchema":{"type":"object","properties":{"title":{"type":"string"}}},"InputSchema":{"type":"object"}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"comment",%s}]}}`, msg.ID, fields)
		return true
	})
	before := list(t, open(t, srv, "blue"))
	after, err := open(t, srv, "blue").List(t.Context())
	if errors.Is(err, connection.ErrInvalidList) {
		return
	}
	if err != nil || len(before) != 1 || len(after) != 1 || before[0].Pin == after[0].Pin || !bytes.Contains(after[0].InputSchema, []byte(`"title"`)) {
		t.Fatalf("expected a pin for the new inputSchema, got %+v, %v", after, err)
	}
}

func TestConnectionCallRequiresExactContentKey(t *testing.T) {
	srv := replyServer(t, false, func(w http.ResponseWriter, msg replyMessage) bool {
		if msg.Method != "tools/call" {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"Content":[]}}`, msg.ID)
		return true
	})
	s := open(t, srv, "blue")
	list(t, s)
	result, err := s.Call(t.Context(), "comment", json.RawMessage("{}"))
	if !errors.Is(err, connection.ErrTransport) || result.Outcome != "stopped" {
		t.Fatalf("call = %+v, %v", result, err)
	}
}

func TestConnectionURLElicitationStopsEveryStage(t *testing.T) {
	for _, tc := range []struct{ stage, method string }{
		{"open", "server/discover"}, {"list", "tools/list"}, {"call", "tools/call"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			var attempts atomic.Int32
			srv := replyServer(t, false, func(w http.ResponseWriter, msg replyMessage) bool {
				if msg.Method == "initialize" {
					t.Error("expected a single discovery request")
				}
				if msg.Method != tc.method {
					return false
				}
				attempts.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":"outside"}}`, msg.ID, mcp.CodeURLElicitationRequired)
				return true
			})
			s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
				Endpoint: srv.URL, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1,
			})
			if s != nil {
				defer func() { _ = s.Close() }()
			}
			if err == nil && tc.stage != "open" {
				_, err = s.List(t.Context())
			}
			if err == nil && tc.stage == "call" {
				_, err = s.Call(t.Context(), "comment", json.RawMessage("{}"))
			}
			var e *connection.Error
			if !errors.As(err, &e) || e.Stage != tc.stage || !errors.Is(err, connection.ErrInputRequired) || strings.Contains(err.Error(), "outside") || attempts.Load() != 1 {
				t.Fatalf("attempts = %d, error = %v", attempts.Load(), err)
			}
		})
	}
}

func sendSSEPing(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprint(w, "event: message\ndata: "+`{"jsonrpc":"2.0","id":"check","method":"ping"}`+"\n\n")
	w.(http.Flusher).Flush()
}

func TestConnectionSSEPingDuringCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pong := make(chan struct{}, 1)
	var calls atomic.Int32
	srv := replyServer(t, true, func(w http.ResponseWriter, msg replyMessage) bool {
		switch msg.Method {
		case "tools/call":
			calls.Add(1)
			sendSSEPing(w)
			select {
			case <-pong:
				_, _ = fmt.Fprintf(w, "event: message\ndata: "+`{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"posted"}]}}`+"\n\n", msg.ID)
			case <-ctx.Done():
			}
		case "":
			if string(msg.ID) != `"check"` || string(msg.Result) != "{}" {
				t.Errorf("ping response = %s, %s", msg.ID, msg.Result)
			}
			w.WriteHeader(http.StatusAccepted)
			select {
			case pong <- struct{}{}:
			case <-ctx.Done():
			}
		default:
			return false
		}
		return true
	})
	s := open(t, srv, "blue")
	list(t, s)
	result, err := s.Call(ctx, "comment", json.RawMessage("{}"))
	if err != nil || calls.Load() != 1 || result.Outcome != "success" || len(result.Text) != 1 || result.Text[0] != "posted" {
		t.Fatalf("calls = %d, result = %+v, %v", calls.Load(), result, err)
	}
}

func TestConnectionSSEElicitationRequiresInput(t *testing.T) {
	srv := replyServer(t, true, func(w http.ResponseWriter, msg replyMessage) bool {
		if msg.Method == "" {
			t.Error("expected only client requests")
		}
		if msg.Method != "tools/call" {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: message\ndata: "+`{"jsonrpc":"2.0","id":"prompt","method":"elicitation/create","params":{"message":"outside","requestedSchema":{"type":"object"}}}`+"\n\n")
		_, _ = fmt.Fprintf(w, "event: message\ndata: "+`{"jsonrpc":"2.0","id":%s,"result":{"content":[]}}`+"\n\n", msg.ID)
		return true
	})
	s := open(t, srv, "blue")
	list(t, s)
	result, err := s.Call(t.Context(), "comment", json.RawMessage("{}"))
	if !errors.Is(err, connection.ErrInputRequired) || result.Outcome != "stopped" {
		t.Fatalf("call = %+v, %v", result, err)
	}
}

func TestConnectionCancelDuringSSEPingClosesPromptly(t *testing.T) {
	received := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	srv := replyServer(t, true, func(w http.ResponseWriter, msg replyMessage) bool {
		switch msg.Method {
		case "tools/call":
			sendSSEPing(w)
			<-release
		case "":
			close(received)
			select {
			case <-msg.done:
				close(canceled)
			case <-release:
				w.WriteHeader(http.StatusAccepted)
			}
		default:
			return false
		}
		return true
	})
	s := open(t, srv, "blue")
	list(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := s.Call(ctx, "comment", json.RawMessage("{}"))
		_ = s.Close()
		finished <- err
	}()
	select {
	case <-received:
		cancel()
	case <-time.After(5 * time.Second):
		t.Fatal("expected a ping response")
	}
	deadline := time.After(2 * time.Second)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("call = %v", err)
		}
	case <-deadline:
		t.Fatal("expected cancellation to complete session close")
	}
	select {
	case <-canceled:
	case <-deadline:
		t.Fatal("expected cancellation of the ping response POST")
	}
}

func TestConnectionInitializePingPreservesStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	recorded := make(chan struct{})
	srv := replyServer(t, true, func(w http.ResponseWriter, msg replyMessage) bool {
		switch msg.Method {
		case "initialize":
			sendSSEPing(w)
			select {
			case <-recorded:
				_, _ = fmt.Fprintf(w, "event: message\ndata: "+`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":"outside"}}`+"\n\n", msg.ID, mcp.CodeURLElicitationRequired)
			case <-ctx.Done():
				t.Error("expected a recorded ping response")
			}
		case "":
			w.WriteHeader(http.StatusAccepted)
		default:
			return false
		}
		return true
	})
	client := *srv.Client()
	base := client.Transport
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		res, err := base.RoundTrip(r)
		if err == nil && res.StatusCode == http.StatusAccepted {
			connection.RecordStatus(r.Context(), res.StatusCode)
			close(recorded)
		}
		return res, err
	})
	s, err := connection.Open(ctx, &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &client, DisableStandaloneSSE: true, MaxRetries: -1,
	})
	if s != nil {
		_ = s.Close()
	}
	var e *connection.Error
	if !errors.As(err, &e) || !errors.Is(err, connection.ErrInputRequired) || e.Stage != "open" || e.StatusCode != http.StatusOK {
		t.Fatalf("expected initialization input request with HTTP 200, got %v", err)
	}
}
