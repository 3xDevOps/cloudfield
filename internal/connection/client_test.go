package connection_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func open(t *testing.T, srv *httptest.Server, account string) *connection.Session {
	t.Helper()
	client := *srv.Client()
	base := client.Transport
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("X-Account", account)
		r.Header.Set("Authorization", "Bearer "+account)
		res, err := base.RoundTrip(r)
		if err == nil {
			connection.RecordStatus(r.Context(), res.StatusCode)
			if res.ContentLength > 2<<20 {
				_ = res.Body.Close()
				return nil, connection.ErrLimit
			}
		}
		return res, err
	})
	s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &client, DisableStandaloneSSE: true, MaxRetries: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func list(t *testing.T, s *connection.Session) []connection.Tool {
	t.Helper()
	tools, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func TestConnectionListsJSONAndSSEAcrossProtocols(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		for _, sse := range []bool{false, true} {
			t.Run(fmt.Sprintf("legacy=%t/sse=%t", legacy, sse), func(t *testing.T) {
				tr := connectiontest.NewTracker()
				tr.Legacy, tr.SSE, tr.PageSize = legacy, sse, 2
				srv := httptest.NewTLSServer(tr)
				defer srv.Close()
				s := open(t, srv, "blue")
				if legacy && tr.Count("blue", "notifications/initialized") != 1 {
					t.Fatal("expected initialized notification")
				}
				if tools := list(t, s); len(tools) != 4 || tools[3].Name != "set_status" || tr.Count("blue", "tools/list") != 2 || (tr.Count("blue", "initialize") == 1) != legacy {
					t.Fatalf("tools = %+v", tools)
				}
				result, err := s.Call(t.Context(), "search_issues", json.RawMessage(`{"query":"green"}`))
				if err != nil || result.Outcome != "success" || len(result.Text) != 1 || !json.Valid(result.Structured) {
					t.Fatalf("call = %+v, %v", result, err)
				}
			})
		}
	}
}

func tool(name string) mcp.Tool {
	return mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}

func TestConnectionAccountsAndCatalogsStaySeparate(t *testing.T) {
	tr := connectiontest.NewTracker()
	tr.SetTools("green", []mcp.Tool{tool("comment")})
	a := httptest.NewTLSServer(tr)
	defer a.Close()
	b := httptest.NewTLSServer(connectiontest.NewCatalog())
	defer b.Close()
	if len(list(t, open(t, a, "blue"))) != 4 || len(list(t, open(t, a, "green"))) != 1 || list(t, open(t, b, "blue"))[0].Name == "search_issues" {
		t.Fatal("expected separate catalogs")
	}
}

func TestConnectionCatalogStableSchemaOrder(t *testing.T) {
	tr := connectiontest.NewTracker()
	srv := httptest.NewTLSServer(tr)
	defer srv.Close()
	page := func(schema string) []connection.Tool {
		items := make([]mcp.Tool, 51)
		for i := range items {
			items[i] = tool(fmt.Sprintf("book_%d", i))
			items[i].InputSchema = json.RawMessage(schema)
		}
		tr.SetTools("a", items)
		return list(t, open(t, srv, "a"))
	}
	first := page(`{"type":"object","const":9007199254740993}`)
	next := page(`{"const":9007199254740993,"type":"object"}`)
	if len(first) != 51 || len(next) != 51 || !reflect.DeepEqual(first, next) {
		t.Fatal("expected stable catalog entries across pages")
	}
	if changed := page(`{"type":"object","const":9007199254740992}`); first[50].Pin == changed[50].Pin {
		t.Fatal("expected the new definition to have a distinct pin")
	}
}

func TestConnectionPinCoversReviewedFields(t *testing.T) {
	tr := connectiontest.NewTracker()
	srv := httptest.NewTLSServer(tr)
	defer srv.Close()
	pin := func(x mcp.Tool, first bool) string {
		pair := []mcp.Tool{x, tool("other")}
		if !first {
			pair[0], pair[1] = pair[1], pair[0]
		}
		tr.SetTools("a", pair)
		tools := list(t, open(t, srv, "a"))
		if first {
			return tools[0].Pin
		}
		return tools[1].Pin
	}
	x := tool("read")
	x.InputSchema = json.RawMessage(`{"type":"object","required":["a","b"],"const":9007199254740992}`)
	want := pin(x, true)
	descriptor, err := list(t, open(t, srv, "a"))[0].Descriptor()
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(descriptor)) != want {
		t.Fatal("expected exact descriptor hash")
	}
	x.Meta = mcp.Meta{"key": true}
	x.Icons = []mcp.Icon{{Source: "https://example.invalid/icon"}}
	x.InputSchema = json.RawMessage(`{"const":9007199254740992,"required":["a","b"],"type":"object"}`)
	if len(want) != 64 || pin(x, false) != want {
		t.Fatal("expected stable SHA-256 pin")
	}
	for _, change := range []func(*mcp.Tool){
		func(x *mcp.Tool) { x.Name = "Read" },
		func(x *mcp.Tool) { x.Title = "title" },
		func(x *mcp.Tool) { x.Description = "text" },
		func(x *mcp.Tool) {
			x.InputSchema = json.RawMessage(`{"const":9007199254740992,"required":["b","a"],"type":"object"}`)
		},
		func(x *mcp.Tool) {
			x.InputSchema = json.RawMessage(`{"const":9007199254740993,"required":["a","b"],"type":"object"}`)
		},
		func(x *mcp.Tool) { x.OutputSchema = x.InputSchema },
		func(x *mcp.Tool) { x.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true} },
	} {
		y := x
		change(&y)
		if pin(y, true) == want {
			t.Errorf("pin for %+v", y)
		}
	}
}

func TestConnectionListAllOrError(t *testing.T) {
	for _, tc := range []struct {
		name              string
		n, pageSize, size int
		cause             error
	}{
		{"cursor", 3, 1, 0, connection.ErrInvalidList},
		{"duplicate", 2, 1, 0, connection.ErrInvalidList},
		{"filtered", 2, 2, 0, connection.ErrInvalidList},
		{"schema", 2, 1, 0, connection.ErrInvalidList},
		{"interrupted", 2, 1, 0, connection.ErrTransport},
		{"pages", 33, 1, 0, connection.ErrLimit},
		{"tools", 1025, 256, 0, connection.ErrLimit},
		{"bytes", 8, 1, 1 << 19, connection.ErrLimit},
		{"descriptor", 1, 1, 1 << 20, connection.ErrLimit},
		{"boundary", 1024, 32, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := connectiontest.NewTracker()
			tr.PageSize = tc.pageSize
			var all []mcp.Tool
			for i := range tc.n {
				x := tool(fmt.Sprintf("t%d", i))
				x.Description = strings.Repeat("a", tc.size)
				all = append(all, x)
			}
			switch tc.name {
			case "cursor":
				tr.RepeatCursor = true
			case "duplicate":
				all[1] = all[0]
			case "filtered":
				all[1].InputSchema = json.RawMessage(`{"type":"object","properties":{"x":{"type":"string","x-mcp-header":""}}}`)
			case "schema":
				all[1].InputSchema = nil
			case "interrupted":
				tr.FailPage = 2
			}
			tr.SetTools("a", all)
			srv := httptest.NewTLSServer(tr)
			defer srv.Close()
			s := open(t, srv, "a")
			tools, err := s.List(t.Context())
			if tc.cause == nil && err == nil && len(tools) == tc.n {
				return
			}
			var e *connection.Error
			if tools != nil || !errors.As(err, &e) || !errors.Is(err, tc.cause) || e.Stage != "list" || e.Dispatched || tr.Count("a", "tools/list") > 32 {
				t.Fatalf("tools = %d, error = %+v", len(tools), err)
			}
			if _, err = s.Call(t.Context(), "t0", json.RawMessage("{}")); !errors.Is(err, connection.ErrInvalidCall) {
				t.Fatal(err)
			}
		})
	}
}

func TestConnectionPreviewAndExecutionEachListFresh(t *testing.T) {
	tr := connectiontest.NewTracker()
	tr.CacheTTL = time.Hour
	srv := httptest.NewTLSServer(tr)
	defer srv.Close()
	preview := open(t, srv, "a")
	before := list(t, preview)
	if err := preview.Close(); err != nil {
		t.Fatal(err)
	}
	tr.SetTools("a", []mcp.Tool{tool("search_issues")})
	execute := open(t, srv, "a")
	after := list(t, execute)
	if before[0].Pin == after[0].Pin || tr.Count("a", "tools/list") != 2 {
		t.Fatal("expected a fresh descriptor")
	}
}

func TestConnectionClientOffersOnlyToolRequests(t *testing.T) {
	tr := connectiontest.NewTracker()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var req struct {
			Method string
			Params struct {
				Meta map[string]json.RawMessage `json:"_meta"`
			}
		}
		if err = json.Unmarshal(body, &req); err != nil {
			t.Error(err)
			return
		}
		switch req.Method {
		case "server/discover", "tools/list", "tools/call":
			if string(req.Params.Meta[mcp.MetaKeyClientCapabilities]) != "{}" {
				t.Error("expected empty capabilities")
			}
		default:
			t.Errorf("method %s", req.Method)
		}
		tr.ServeHTTP(w, r)
	}))
	defer srv.Close()
	tr.InputRequired = true
	s := open(t, srv, "a")
	list(t, s)
	_, err := s.Call(t.Context(), "comment", json.RawMessage("{}"))
	if !errors.Is(err, connection.ErrInputRequired) || tr.Count("a", "comment") != 1 {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, args string }{{"Comment", "{}"}, {"comment", "[]"}, {"comment", "null"}, {"comment", "{}{}"}} {
		s := open(t, srv, "a")
		list(t, s)
		if _, err := s.Call(t.Context(), tc.name, json.RawMessage(tc.args)); !errors.Is(err, connection.ErrInvalidCall) {
			t.Fatal(err)
		}
	}
	if tr.Count("a", "tools/call") != 1 {
		t.Fatal("expected one request")
	}
}

func TestConnectionCallReportsLimitAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  int
		delay time.Duration
		cause error
	}{
		{"limit", 2 << 20, 0, connection.ErrLimit},
		{"deadline", 0, time.Second, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := connectiontest.NewTracker()
			tr.ReplyBytes, tr.Delay = tc.size, tc.delay
			srv := httptest.NewTLSServer(tr)
			defer srv.Close()
			s := open(t, srv, "a")
			list(t, s)
			timeout := 5 * time.Second
			if tc.delay > 0 {
				timeout = 250 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			result, err := s.Call(ctx, "create_issue", json.RawMessage("{}"))
			var e *connection.Error
			if !errors.As(err, &e) || !errors.Is(err, tc.cause) || !e.Dispatched || e.Stage != "call" || result.Outcome != "stopped" {
				t.Fatalf("%+v, %v", result, err)
			}
			list(t, open(t, srv, "a"))
		})
	}
}

func TestConnectionWriteSendsOnce(t *testing.T) {
	for _, status := range []int{401, 403, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			tr := connectiontest.NewTracker()
			tr.CallStatus, tr.LostReply = status, status == 0
			srv := httptest.NewTLSServer(tr)
			defer srv.Close()
			s := open(t, srv, "a")
			list(t, s)
			_, err := s.Call(t.Context(), "create_issue", json.RawMessage("{}"))
			var e *connection.Error
			if !errors.As(err, &e) || !e.Dispatched || e.StatusCode != status || e.Stage != "call" || strings.Contains(err.Error(), "outside") || status != 0 && e.Outside != "outside" {
				t.Fatal(err)
			}
			if _, err = s.Call(t.Context(), "create_issue", json.RawMessage("{}")); !errors.Is(err, connection.ErrInvalidCall) || tr.Count("a", "create_issue") != 1 {
				t.Fatal(err)
			}
		})
	}
}

func TestConnectionOAuthAccountsStaySeparate(t *testing.T) {
	auth := connectiontest.NewOAuth()
	tr := connectiontest.NewTracker()
	tr.Account = auth.Authorize
	resource := httptest.NewTLSServer(tr)
	defer resource.Close()
	srv := httptest.NewTLSServer(auth)
	defer srv.Close()
	auth.BaseURL, auth.Resource, auth.Account = srv.URL, resource.URL, "blue"
	client := *srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		resp, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(resp.Status)
		}
	}
	redirect := srv.URL + "/callback"
	resp, err := client.Post(srv.URL+"/register", "application/json", strings.NewReader(`{"redirect_uris":["`+redirect+`"]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var registration struct {
		ID string `json:"client_id"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&registration); err != nil || registration.ID == "" {
		t.Fatal("expected client registration")
	}
	verifier := strings.Repeat("v", 43)
	hash := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "resource": {resource.URL}, "client_id": {registration.ID}, "redirect_uri": {redirect}, "state": {"state"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}}
	signIn := func(account string) string {
		t.Helper()
		q.Set("login_hint", account)
		resp, err := client.Get(srv.URL + "/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		location, err := resp.Location()
		if err != nil || location.Query().Get("state") != "state" {
			t.Fatal("expected callback")
		}
		form := url.Values{"grant_type": {"authorization_code"}, "code": {location.Query().Get("code")}, "client_id": {registration.ID}, "redirect_uri": {redirect}, "resource": {resource.URL}, "code_verifier": {"other"}}
		exchange := func(status int) (string, string) {
			t.Helper()
			resp, err := client.PostForm(srv.URL+"/token", form)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != status {
				t.Fatal(resp.Status)
			}
			var pair struct {
				Access  string `json:"access_token"`
				Refresh string `json:"refresh_token"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&pair); err != nil {
				t.Fatal(err)
			}
			return pair.Access, pair.Refresh
		}
		exchange(400)
		form.Set("code_verifier", verifier)
		form.Set("resource", srv.URL)
		exchange(400)
		form.Set("resource", resource.URL)
		_, refresh := exchange(200)
		exchange(400)
		form = url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {registration.ID}, "resource": {resource.URL}}
		access, next := exchange(200)
		exchange(400)
		if next == "" || refresh == next || auth.Count(account, "refresh_token") != 1 || auth.Count(account, "authorization_code") != 1 {
			t.Fatal("expected one exchange and one rotation")
		}
		return access
	}
	blue, green := signIn("blue"), signIn("green")
	for account, access := range map[string]string{"blue": blue, "green": green} {
		tr.SetTools(account, []mcp.Tool{tool(account)})
		tools := list(t, open(t, resource, access))
		if len(tools) != 1 || tools[0].Name != account || tr.Count(account, "tools/list") != 1 {
			t.Fatalf("expected the %s account's catalog", account)
		}
	}
}

func TestConnectionDiscoveryStopsForInput(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			ID     json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "server/discover" {
			t.Error("expected only discovery")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"resultType":"input_required","inputRequests":{}}}`, req.ID)
	}))
	defer srv.Close()
	s, err := connection.Open(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1})
	if s != nil {
		_ = s.Close()
	}
	var e *connection.Error
	if !errors.As(err, &e) || e.Stage != "open" || !errors.Is(err, connection.ErrInputRequired) {
		t.Fatal(err)
	}
}

func TestConnectionCallKeepsOutsideTextAndStructuredData(t *testing.T) {
	tr := connectiontest.NewTracker()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Error("expected POST")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var req struct {
			Method string
			ID     json.RawMessage
		}
		if err = json.Unmarshal(body, &req); err != nil {
			t.Error(err)
			return
		}
		if req.Method != "tools/call" {
			r.Body = io.NopCloser(bytes.NewReader(body))
			tr.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"<i>outside</i>"},{"type":"resource_link","name":"file","uri":"https://%s/file"},{"type":"text","text":"detail"}],"structuredContent":{"n":9007199254740993}}}`, req.ID, r.Host)
	}))
	defer srv.Close()
	s := open(t, srv, "blue")
	list(t, s)
	result, err := s.Call(t.Context(), "comment", json.RawMessage("{}"))
	if err != nil || result.Outcome != "tool_error" || strings.Join(result.Text, " ") != "<i>outside</i> detail" || string(result.Structured) != `{"n":9007199254740993}` {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestConnectionCancellationKeepsCallStatus(t *testing.T) {
	for _, status := range []int{0, http.StatusOK} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			tr := connectiontest.NewTracker()
			received := make(chan struct{})
			cancelNotice := make(chan struct{}, 1)
			release := make(chan struct{})
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				var req struct{ Method string }
				if err := json.Unmarshal(body, &req); err != nil {
					t.Error(err)
					return
				}
				switch req.Method {
				case "tools/call":
					if status != 0 {
						w.Header().Set("Content-Type", "text/event-stream")
						w.WriteHeader(status)
						w.(http.Flusher).Flush()
					} else {
						close(received)
					}
					<-release
				case "notifications/cancelled":
					cancelNotice <- struct{}{}
					<-release
					w.WriteHeader(http.StatusAccepted)
				default:
					r.Body = io.NopCloser(bytes.NewReader(body))
					tr.ServeHTTP(w, r)
				}
			}))
			defer srv.Close()
			defer close(release)
			client := srv.Client()
			base := client.Transport
			client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				res, err := base.RoundTrip(r)
				if err == nil && res.Header.Get("Content-Type") == "text/event-stream" {
					connection.RecordStatus(r.Context(), res.StatusCode)
					close(received)
				}
				return res, err
			})
			s := open(t, srv, "a")
			list(t, s)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := s.Call(ctx, "create_issue", json.RawMessage("{}"))
				done <- err
			}()
			select {
			case <-received:
				cancel()
			case err := <-done:
				t.Fatalf("expected pending call, got %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("expected request")
			}
			select {
			case <-cancelNotice:
				t.Fatal("expected the operation deadline to end network activity")
			case err := <-done:
				var e *connection.Error
				if !errors.As(err, &e) || !errors.Is(err, context.Canceled) || !e.Dispatched || e.StatusCode != status {
					t.Fatalf("expected canceled call with HTTP status %d, got %v", status, err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("expected immediate cancellation")
			}
		})
	}
}
