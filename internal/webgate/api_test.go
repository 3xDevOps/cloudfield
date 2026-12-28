package webgate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// stubBackend records control calls; the streaming surfaces are never
// reached by the handlers under test here.
type stubBackend struct {
	calls    []string
	features []string
}

func (b *stubBackend) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	b.calls = append(b.calls, method)
	if method == protocol.MethodServerInfo {
		raw, _ := json.Marshal(protocol.ServerInfoResult{Features: b.features})
		return raw, nil
	}
	return nil, nil
}

func (b *stubBackend) Events(context.Context, protocol.SubscribeRequest) (io.ReadCloser, error) {
	panic("not reached")
}

func (b *stubBackend) Attach(context.Context, protocol.AttachRequest) (Terminal, protocol.AttachResponse, error) {
	panic("not reached")
}

func (b *stubBackend) Terminal(context.Context, protocol.TerminalRequest) (Terminal, protocol.TerminalResponse, error) {
	panic("not reached")
}

// admitAll is an authorizer that hands every request the same backend.
func admitAll(b Backend) Authorizer {
	return func(*http.Request, bool) (Backend, *Refusal) { return b, nil }
}

func post(g *Gateway, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec
}

func TestTerminalUploadAPIsHaveDedicatedBodyLimits(t *testing.T) {
	backend := &stubBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()

	ordinary := `{"padding":"` + strings.Repeat("x", MaxRequestBody) + `"}`
	if rec := post(g, "/api/v1/run.list", ordinary); rec.Code != http.StatusBadRequest {
		t.Fatalf("ordinary oversized body = %d, want 400", rec.Code)
	}
	if len(backend.calls) != 0 {
		t.Fatalf("ordinary oversized body reached backend: %+v", backend.calls)
	}

	imageBody := `{"content":"` + strings.Repeat("A", MaxRequestBody+1) + `"}`
	rec := post(g, "/api/v1/terminal.image", imageBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal.image body over ordinary cap = %d, want 200: %s", rec.Code, rec.Body)
	}
	if len(backend.calls) != 1 || backend.calls[0] != protocol.MethodTerminalImage {
		t.Fatalf("terminal.image calls = %+v", backend.calls)
	}

	overImageCap := `{"content":"` + strings.Repeat("A", maxTerminalImageRequestBody) + `"}`
	if rec := post(g, "/api/v1/terminal.image", overImageCap); rec.Code != http.StatusBadRequest {
		t.Fatalf("terminal.image body over image cap = %d, want 400", rec.Code)
	}
	if len(backend.calls) != 1 {
		t.Fatalf("over-cap image reached backend: %+v", backend.calls)
	}
	if rec := post(g, "/api/v1/terminal.file", overImageCap); rec.Code != http.StatusOK {
		t.Fatalf("terminal.file body over image cap = %d, want 200: %s", rec.Code, rec.Body)
	}
}

// The longest clip dictation takes, 120 s of 16 kHz PCM16 in base64, fits
// its body limit; a larger body never reaches the server.
func TestDictationAPIFitsTheLongestClip(t *testing.T) {
	backend := &stubBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()

	longest := `{"audio_base64":"` + strings.Repeat("A", 4*(44+3840000+2)/3) + `","hints":["cloudfield"]}`
	if rec := post(g, "/api/v1/"+protocol.MethodDictationTranscribe, longest); rec.Code != http.StatusOK {
		t.Fatalf("120 s clip = %d: %s", rec.Code, rec.Body)
	}
	over := `{"audio_base64":"` + strings.Repeat("A", maxDictationRequestBody) + `"}`
	if rec := post(g, "/api/v1/"+protocol.MethodDictationTranscribe, over); rec.Code != http.StatusBadRequest {
		t.Fatalf("body over the dictation cap = %d, want 400", rec.Code)
	}
	if len(backend.calls) != 1 {
		t.Fatalf("calls = %+v, want only the 120 s clip", backend.calls)
	}
}

// switchBackend answers workspace.get with the knowledge switch on for
// workspace "on" only, and records every call.
type switchBackend struct{ stubBackend }

func (b *switchBackend) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method != protocol.MethodWorkspaceGet {
		return b.stubBackend.Call(ctx, method, params)
	}
	b.calls = append(b.calls, method)
	var p protocol.WorkspaceGetParams
	_ = json.Unmarshal(params, &p)
	raw, _ := json.Marshal(protocol.WorkspaceGetResult{Workspace: protocol.Workspace{ID: p.WorkspaceID, Knowledge: p.WorkspaceID == "on"}})
	return raw, nil
}

// The dashboard API passes the Rules tab's knowledge methods to the server
// for a workspace with the switch on, and refuses the rest before the
// server sees them.
func TestDashboardKnowledgeIsTheRulesTabOnASwitchedOnWorkspace(t *testing.T) {
	backend := &switchBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()

	served := []string{protocol.MethodKnowledgeList, protocol.MethodKnowledgeShow, protocol.MethodKnowledgeWrite, protocol.MethodKnowledgePropose,
		protocol.MethodKnowledgeActivate, protocol.MethodKnowledgeSupersede, protocol.MethodKnowledgeInvalidate}
	var want []string
	for _, method := range served {
		if rec := post(g, "/api/v1/"+method, `{"workspace_id":"on","type":"rule","text":"Hold merges"}`); rec.Code != http.StatusOK {
			t.Errorf("%s on a switched-on workspace = %d %s; want it passed to the server", method, rec.Code, rec.Body)
		}
		want = append(want, protocol.MethodWorkspaceGet, method)
	}
	if !slices.Equal(backend.calls, want) {
		t.Fatalf("calls = %+v, want %+v", backend.calls, want)
	}

	backend.calls = nil
	rec := post(g, "/api/v1/"+protocol.MethodKnowledgeWrite, `{"workspace_id":"off","type":"rule","text":"Hold merges"}`)
	if rec.Code != StatusFor(protocol.CodeInvalidState) || !strings.Contains(rec.Body.String(), "knowledge.write: knowledge is not switched on in this workspace") {
		t.Errorf("knowledge.write on a switched-off workspace = %d %s; want the switch refusal", rec.Code, rec.Body)
	}
	for _, method := range []string{protocol.MethodKnowledgeContext, protocol.MethodKnowledgeRestore, protocol.MethodKnowledgeSearch} {
		if rec := post(g, "/api/v1/"+method, `{"workspace_id":"on","run_id":"r1","id":"kn-1"}`); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "method not found: "+method) {
			t.Errorf("%s over the dashboard API = %d %s; want 404 method not found", method, rec.Code, rec.Body)
		}
	}
	if !slices.Equal(backend.calls, []string{protocol.MethodWorkspaceGet}) {
		t.Fatalf("calls = %+v, want only the switch read", backend.calls)
	}
}

// The Context section's knowledge.delivery names only a session, and the
// server answers it with the switch, so the gateway passes it on as is.
func TestDashboardServesKnowledgeDeliveryByRunAlone(t *testing.T) {
	backend := &switchBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	if rec := post(g, "/api/v1/"+protocol.MethodKnowledgeDelivery, `{"run_id":"r1"}`); rec.Code != http.StatusOK {
		t.Errorf("knowledge.delivery with only run_id = %d %s; want it served", rec.Code, rec.Body)
	}
	if !slices.Equal(backend.calls, []string{protocol.MethodKnowledgeDelivery}) {
		t.Fatalf("calls = %+v, want only knowledge.delivery", backend.calls)
	}
}

// An import request carrying a 4 MiB export file in base64 reaches the
// server; a larger body does not.
func TestMemberImportAPIFitsTheLargestFile(t *testing.T) {
	var calls atomic.Int32
	backend := &importTestBackend{call: func(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
		calls.Add(1)
		return nil, nil
	}}
	server := importTestServer(t, backend, time.Second, time.Minute)
	largest := `{"content_base64":"` + strings.Repeat("A", 4*((4<<20)+2)/3) + `","workspaces":{"api":"backend"},"dry_run":true}`
	if status := importTestPost(t, server, protocol.MethodMemberImport, largest); status != http.StatusOK {
		t.Fatalf("4 MiB file = %d", status)
	}
	over := `{"content_base64":"` + strings.Repeat("A", maxMemberImportRequestBody) + `"}`
	if status := importTestPost(t, server, protocol.MethodMemberImport, over); status != http.StatusBadRequest {
		t.Fatalf("body over the import cap = %d, want 400", status)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("calls = %d, want only the 4 MiB file", n)
	}
}

// A sign-ins import carrying a 1 MiB file in base64, over the ordinary
// cap, reaches the server; a larger body does not.
func TestSignInsImportAPIFitsTheLargestFile(t *testing.T) {
	var calls atomic.Int32
	backend := &importTestBackend{call: func(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
		calls.Add(1)
		return nil, nil
	}}
	server := importTestServer(t, backend, time.Second, time.Minute)
	largest := `{"content_base64":"` + base64.StdEncoding.EncodeToString(make([]byte, 1<<20)) + `","passphrase":"` + strings.Repeat("p", 1024) + `","plan":"` + strings.Repeat("f", 64) + `"}`
	if len(largest) <= MaxRequestBody {
		t.Fatalf("the largest request is %d bytes, within the ordinary cap", len(largest))
	}
	if status := importTestPost(t, server, protocol.MethodMemberSignInsImport, largest); status != http.StatusOK {
		t.Fatalf("1 MiB sign-ins file = %d", status)
	}
	over := `{"content_base64":"` + strings.Repeat("A", maxSignInsImportRequestBody) + `"}`
	if status := importTestPost(t, server, protocol.MethodMemberSignInsImport, over); status != http.StatusBadRequest {
		t.Fatalf("body over the sign-ins import cap = %d, want 400", status)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("calls = %d, want only the 1 MiB file", n)
	}
}

// member.import and member.signins.import share config.import's two
// admission slots, held through the backend call: the server dashboard
// reaches the server in-process, past the SSH large-frame slots.
func TestMemberImportSharesTheImportAdmission(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{}, 2)
	defer close(release)
	var admitted atomic.Int32
	backend := &importTestBackend{call: func(ctx context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
		if method != protocol.MethodMemberImport {
			return nil, nil
		}
		if admitted.Add(1) > 2 {
			return nil, nil
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	}}
	server := importTestUnstarted(t, backend, time.Second, time.Minute)
	// Refusals close their connections without going idle.
	served := importTestServed(t, server, http.StateIdle)
	server.Start()
	done := make(chan int, 2)
	for range 2 {
		go func() {
			res, err := server.Client().Post(server.URL+"/api/v1/"+protocol.MethodMemberImport, "application/json", strings.NewReader("{}"))
			if err != nil {
				done <- 0
				return
			}
			_ = res.Body.Close()
			done <- res.StatusCode
		}()
		<-entered
	}
	if status := importTestPost(t, server, protocol.MethodMemberImport, "{}"); status != http.StatusServiceUnavailable {
		t.Fatalf("third concurrent member.import = %d, want 503", status)
	}
	if status := importTestPost(t, server, protocol.MethodConfigImport, "{}"); status != http.StatusServiceUnavailable {
		t.Fatalf("config.import while two member imports run = %d, want 503", status)
	}
	if status := importTestPost(t, server, protocol.MethodMemberSignInsImport, "{}"); status != http.StatusServiceUnavailable {
		t.Fatalf("member.signins.import while two member imports run = %d, want 503", status)
	}
	release <- struct{}{}
	release <- struct{}{}
	for range 2 {
		if status := <-done; status != http.StatusOK {
			t.Fatalf("admitted member.import = %d", status)
		}
		served()
	}
	importTestSlotsFree(t, server.Config.Handler.(*Gateway))
	if status := importTestPost(t, server, protocol.MethodMemberImport, "{}"); status != http.StatusOK {
		t.Fatalf("member.import after the others finished = %d", status)
	}
}

func TestFileWriteAPIAcceptsLargeEditorBodies(t *testing.T) {
	backend := &stubBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()

	body := `{"content":"` + strings.Repeat("x", 5<<20) + `"}`
	methods := []string{protocol.MethodConfigWrite, protocol.MethodHomeWrite, protocol.MethodHomeUpload}
	for _, method := range methods {
		if rec := post(g, "/api/v1/"+method, body); rec.Code != http.StatusOK {
			t.Fatalf("large %s body = %d: %s", method, rec.Code, rec.Body)
		}
	}
	if !slices.Equal(backend.calls, methods) {
		t.Fatalf("large body calls = %+v", backend.calls)
	}
}

func TestConfigImportAPIBoundsEncodedRequest(t *testing.T) {
	calls := make(chan string, 2)
	backend := &importTestBackend{call: func(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
		calls <- method
		return nil, nil
	}}
	server := importTestServer(t, backend, 30*time.Second, 15*time.Minute)
	send := func(body io.Reader) int {
		t.Helper()
		res, err := server.Client().Post(server.URL+"/api/v1/config.import", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if _, err := io.Copy(io.Discard, res.Body); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	// Generate the base64 form of one maximum-size file. Keeping a giant
	// source string as well as the handler's body buffer is unnecessary.
	encodedBytes := base64.StdEncoding.EncodedLen(memberhome.ConfigMaxFileBytes)
	body := io.MultiReader(
		strings.NewReader(`{"harness":"claude","files":[{"path":"plugin.bin","content_base64":"`),
		io.LimitReader(importBodyBytes{}, int64(encodedBytes-2)),
		strings.NewReader(`==","mode":420}]}`),
	)
	if status := send(body); status != http.StatusOK {
		t.Fatalf("maximum decoded import body = %d", status)
	}
	if method := <-calls; method != protocol.MethodConfigImport {
		t.Fatalf("maximum decoded import method = %s", method)
	}
	overLimit := io.MultiReader(
		strings.NewReader(`{"padding":"`),
		io.LimitReader(importBodyBytes{}, maxConfigImportRequestBody),
		strings.NewReader(`"}`),
	)
	if status := send(overLimit); status != http.StatusBadRequest {
		t.Fatalf("over-limit import body = %d", status)
	}
	select {
	case method := <-calls:
		t.Fatalf("over-limit import reached backend: %s", method)
	default:
	}
}

type importBodyBytes struct{}

func (importBodyBytes) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	return len(p), nil
}

type importTestBackend struct {
	stubBackend
	call func(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error)
}

func (b *importTestBackend) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if b.call != nil {
		return b.call(ctx, method, params)
	}
	return nil, nil
}

func importTestServer(t *testing.T, backend Backend, idle, total time.Duration) *httptest.Server {
	t.Helper()
	server := importTestUnstarted(t, backend, idle, total)
	server.Start()
	return server
}

// importTestUnstarted serves the gateway's own http.Server through its
// listener wrapper, as Serve does.
func importTestUnstarted(t *testing.T, backend Backend, idle, total time.Duration) *httptest.Server {
	t.Helper()
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	g.configImportIdle = idle
	g.configImportDuration = total
	server := httptest.NewUnstartedServer(nil)
	server.Config = g.srv
	server.Listener = importListener{Listener: server.Listener, idle: idle}
	t.Cleanup(func() {
		server.Close()
		_ = g.Close()
	})
	return server
}

// importTestServed returns a function that waits until server, not yet
// started, moves one more connection into one of states. net/http moves a
// connection to idle or closed only after its handler, and so the slot
// release, has returned.
func importTestServed(t *testing.T, server *httptest.Server, states ...http.ConnState) func() {
	done := make(chan struct{}, 16)
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if slices.Contains(states, state) {
			done <- struct{}{}
		}
	}
	return func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the server did not finish the request")
		}
	}
}

func importTestSlotsFree(t *testing.T, g *Gateway) {
	t.Helper()
	if n := len(g.configImports); n != 0 {
		t.Fatalf("%d import slots still held with no import in flight", n)
	}
}

func importTestConn(t *testing.T, server *httptest.Server) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn, bufio.NewReader(conn)
}

func importTestResponse(t *testing.T, reader *bufio.Reader, want int) []byte {
	t.Helper()
	res, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != want {
		t.Fatalf("status = %d, want %d: %s", res.StatusCode, want, body)
	}
	return body
}

func importTestPost(t *testing.T, server *httptest.Server, method, body string) int {
	t.Helper()
	res, err := server.Client().Post(server.URL+"/api/v1/"+method, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode
}

func TestConfigImportAdmissionCoversBodyAndBackend(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{}, 2)
	defer close(release)
	backend := &importTestBackend{call: func(ctx context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
		if method == protocol.MethodConfigImport {
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil, nil
	}}
	server := importTestUnstarted(t, backend, time.Second, time.Minute)
	served := importTestServed(t, server, http.StateIdle, http.StateClosed)
	server.Start()
	conns := make([]net.Conn, 2)
	readers := make([]*bufio.Reader, 2)
	for i := range conns {
		conns[i], readers[i] = importTestConn(t, server)
		_, err := fmt.Fprint(conns[i], "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\n")
		if err != nil {
			t.Fatal(err)
		}
		// 100 Continue proves the handler has admitted the body and
		// entered a real blocked read, without filling a huge buffer.
		importTestResponse(t, readers[i], http.StatusContinue)
	}
	reject := func() {
		t.Helper()
		conn, reader := importTestConn(t, server)
		defer func() { _ = conn.Close() }()
		if _, err := fmt.Fprint(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000000\r\nExpect: 100-continue\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		// A 100 response here would mean the rejected body was read.
		body := importTestResponse(t, reader, http.StatusServiceUnavailable)
		var response struct {
			Error struct {
				Data struct {
					NotStarted bool `json:"config_import_not_started"`
				} `json:"data"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &response); err != nil || !response.Error.Data.NotStarted {
			t.Fatalf("admission refusal lacks no-write evidence: %s, %v", body, err)
		}
	}
	reject()
	if status := importTestPost(t, server, "run.list", "{}"); status != http.StatusOK {
		t.Fatalf("ordinary API while imports blocked = %d", status)
	}
	for i, conn := range conns {
		if _, err := io.WriteString(conn, "{}"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatalf("import %d did not reach backend", i)
		}
	}
	reject()
	for range conns {
		release <- struct{}{}
	}
	for _, reader := range readers {
		importTestResponse(t, reader, http.StatusOK)
	}
	// net/http closes a refusal's connection only after a 500 ms pause;
	// waiting for it earlier would spend the admitted bodies' one-second
	// idle limit. The five are both refusals, run.list and both imports.
	for range 5 {
		served()
	}
	importTestSlotsFree(t, server.Config.Handler.(*Gateway))
	// A third admitted request demonstrates release after completion.
	release <- struct{}{}
	if status := importTestPost(t, server, "config.import", "{}"); status != http.StatusOK {
		t.Fatalf("import after completion = %d", status)
	}
}

func TestConfigImportRefusalDoesNotMarkBackendFailuresUnstarted(t *testing.T) {
	calls := make(chan struct{}, 1)
	server := importTestServer(t, &importTestBackend{call: func(_ context.Context, _ string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
		calls <- struct{}{}
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "lost acknowledgement"}
	}}, time.Second, time.Minute)
	for _, body := range []string{"{", "{}"} {
		response, err := server.Client().Post(server.URL+"/api/v1/config.import", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Error protocol.Error `json:"error"`
		}
		err = json.NewDecoder(response.Body).Decode(&result)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if body == "{" {
			var data struct {
				NotStarted bool `json:"config_import_not_started"`
			}
			if err := json.Unmarshal(result.Error.Data, &data); err != nil || !data.NotStarted {
				t.Fatalf("invalid body outcome = %+v, err=%v", result, err)
			}
			select {
			case <-calls:
				t.Fatal("invalid body reached backend")
			default:
			}
		} else {
			select {
			case <-calls:
			default:
				t.Fatal("valid body did not reach backend")
			}
			if len(result.Error.Data) != 0 || result.Error.Message != "lost acknowledgement" {
				t.Fatalf("backend failure lost uncertainty: %+v", result)
			}
		}
	}
}

// Only the limit under test can answer before the client's two-second
// read deadline: the other one is set far past it. member.import shares
// config.import's slots, so its stalled bodies must expire the same way.
func TestConfigImportBodyDeadlines(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		idle   time.Duration
		total  time.Duration
	}{
		{name: "idle", method: protocol.MethodConfigImport, idle: 80 * time.Millisecond, total: time.Minute},
		{name: "whole body", method: protocol.MethodConfigImport, idle: time.Minute, total: 500 * time.Millisecond},
		{name: "member idle", method: protocol.MethodMemberImport, idle: 80 * time.Millisecond, total: time.Minute},
		{name: "member whole body", method: protocol.MethodMemberImport, idle: time.Minute, total: 500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := importTestUnstarted(t, &importTestBackend{}, tc.idle, tc.total)
			served := importTestServed(t, server, http.StateIdle, http.StateClosed)
			server.Start()
			readers := make([]*bufio.Reader, 2)
			for i := range readers {
				var conn net.Conn
				conn, readers[i] = importTestConn(t, server)
				if _, err := fmt.Fprintf(conn, "POST /api/v1/%s HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000000\r\nExpect: 100-continue\r\n\r\n", tc.method); err != nil {
					t.Fatal(err)
				}
				importTestResponse(t, readers[i], http.StatusContinue)
				if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			for _, reader := range readers {
				importTestResponse(t, reader, http.StatusRequestTimeout)
			}
			// Waited for only now: each closes after a 500 ms pause, which
			// would spend the next read's deadline.
			served()
			served()
			importTestSlotsFree(t, server.Config.Handler.(*Gateway))
			if status := importTestPost(t, server, "config.import", "{}"); status != http.StatusOK {
				t.Fatalf("import after timed-out bodies = %d", status)
			}
		})
	}
}

// stallBackend answers an import whose params ask for it with a result or
// an error far larger than the socket buffers, once the test calls release
// or the test ends; entered receives one value per such call, after its
// admission.
func stallBackend(t *testing.T) (backend *importTestBackend, entered chan struct{}, release func()) {
	large := strings.Repeat("x", 8<<20)
	entered, released := make(chan struct{}, 2), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(released) }) }
	t.Cleanup(release)
	wait := func(ctx context.Context) bool {
		entered <- struct{}{}
		select {
		case <-released:
			return true
		case <-ctx.Done():
			return false
		}
	}
	return &importTestBackend{call: func(ctx context.Context, _ string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
		switch string(params) {
		case `{"large":"result"}`:
			if wait(ctx) {
				return json.RawMessage(`"` + large + `"`), nil
			}
		case `{"large":"error"}`:
			if wait(ctx) {
				return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: large}
			}
		}
		return nil, nil
	}}, entered, release
}

// stallImports runs start, which sends two imports whose clients never
// read the reply, and checks that they hold both slots and then free them
// once the stalled replies time out.
func stallImports(t *testing.T, client *http.Client, url string, entered chan struct{}, release func(), start func()) {
	t.Helper()
	start()
	for range 2 {
		select {
		case <-entered:
		case <-time.After(30 * time.Second):
			t.Fatal("stalled import never reached the backend")
		}
	}
	if status := postImport(t, client, url); status != http.StatusServiceUnavailable {
		t.Fatalf("config.import while two imports are admitted = %d, want 503", status)
	}
	release()
	// The replies time out after two seconds; the rest is slack for a
	// loaded machine.
	within := 30 * time.Second
	for end := time.Now().Add(within); postImport(t, client, url) != http.StatusOK; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("slots still held %s after the stalled replies started", within)
		}
	}
}

func postImport(t *testing.T, client *http.Client, url string) int {
	t.Helper()
	res, err := client.Post(url+"/api/v1/config.import", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res.StatusCode
}

// importStallCases are the admitted methods, each with a large result and
// a large error reply.
var importStallCases = [][2]string{
	{protocol.MethodConfigImport, `{"large":"result"}`}, {protocol.MethodConfigImport, `{"large":"error"}`},
	{protocol.MethodMemberImport, `{"large":"result"}`}, {protocol.MethodMemberImport, `{"large":"error"}`},
}

// An admitted import whose client stops reading a large reply, a result or
// an error, frees its slot once a socket write stalls past the idle limit.
func TestImportResultWriteDeadline(t *testing.T) {
	for _, c := range importStallCases {
		method, body := c[0], c[1]
		t.Run(method+" "+body, func(t *testing.T) {
			backend, entered, release := stallBackend(t)
			server := importTestServer(t, backend, 2*time.Second, time.Minute)
			start := func() {
				for range 2 {
					conn, _ := importTestConn(t, server)
					// Without a small receive buffer the kernel may absorb the reply.
					if err := conn.(*net.TCPConn).SetReadBuffer(4 << 10); err != nil {
						t.Fatal(err)
					}
					if _, err := fmt.Fprintf(conn, "POST /api/v1/%s HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", method, len(body), body); err != nil {
						t.Fatal(err)
					}
				}
			}
			stallImports(t, server.Client(), server.URL, entered, release, start)
		})
	}
}

// importTestH2 opens a raw HTTP/2 connection to server that grants each
// stream window bytes of flow-control credit, sends body to method on
// each of streams streams, and then never reads.
func importTestH2(t *testing.T, server *httptest.Server, window uint32, streams int, method, body string) {
	t.Helper()
	framer := importTestH2Conn(t, server, window)
	for i := range streams {
		importTestH2Request(t, server, framer, uint32(2*i+1), method, body)
	}
}

func importTestH2Conn(t *testing.T, server *httptest.Server, window uint32) *http2.Framer {
	t.Helper()
	tlsConfig := server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsConfig.NextProtos = []string{"h2"}
	tlsConfig.ServerName = "127.0.0.1"
	tcp, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tcp.Close() })
	conn := tls.Client(tcp, tlsConfig)
	if err := conn.Handshake(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, http2.ClientPreface); err != nil {
		t.Fatal(err)
	}
	framer := http2.NewFramer(conn, conn)
	if err := framer.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: window}); err != nil {
		t.Fatal(err)
	}
	if err := framer.WriteWindowUpdate(0, 1<<30); err != nil {
		t.Fatal(err)
	}
	return framer
}

func importTestH2Request(t *testing.T, server *httptest.Server, framer *http2.Framer, id uint32, method, body string) {
	t.Helper()
	var block bytes.Buffer
	enc := hpack.NewEncoder(&block)
	for _, f := range [][2]string{
		{":method", "POST"}, {":scheme", "https"}, {":authority", server.Listener.Addr().String()},
		{":path", "/api/v1/" + method}, {"content-type", "application/json"}, {"content-length", strconv.Itoa(len(body))},
	} {
		if err := enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: block.Bytes(), EndHeaders: true}); err != nil {
		t.Fatal(err)
	}
	if err := framer.WriteData(id, true, []byte(body)); err != nil {
		t.Fatal(err)
	}
}

// importTestH2Read reads frames until stream id ends or is reset, returning
// how many body bytes it carried.
func importTestH2Read(t *testing.T, framer *http2.Framer, id uint32) int {
	t.Helper()
	n := 0
	for {
		f, err := framer.ReadFrame()
		if err != nil {
			t.Fatalf("stream %d after %d bytes: %v", id, n, err)
		}
		if f.Header().StreamID != id {
			continue
		}
		if _, ok := f.(*http2.RSTStreamFrame); ok {
			return n
		}
		if d, ok := f.(*http2.DataFrame); ok {
			n += len(d.Data())
		}
		if f.Header().Flags.Has(http2.FlagDataEndStream) {
			return n
		}
	}
}

// Over HTTP/2 a client that grants a huge flow-control window and then
// stops reading its TLS socket blocks the connection's frame writer, which
// a stream's write deadline cannot unblock; the socket write deadline
// does, for two imports on two connections or on one.
func TestImportResultWriteDeadlineOverHTTP2(t *testing.T) {
	for _, c := range importStallCases {
		method, body := c[0], c[1]
		for _, conns := range []int{2, 1} {
			t.Run(fmt.Sprintf("%s %s on %d connections", method, body, conns), func(t *testing.T) {
				backend, entered, release := stallBackend(t)
				server := importTestUnstarted(t, backend, 2*time.Second, time.Minute)
				server.EnableHTTP2 = true
				server.StartTLS()
				start := func() {
					for range conns {
						importTestH2(t, server, 1<<30, 2/conns, method, body)
					}
				}
				stallImports(t, server.Client(), server.URL, entered, release, start)
			})
		}
	}
}

// Over HTTP/2 a reply can wait for the client's flow-control credit with
// no socket write pending; the stream's write deadline frees its slot.
func TestImportReplyWaitingForCreditOverHTTP2(t *testing.T) {
	backend, entered, release := stallBackend(t)
	server := importTestUnstarted(t, backend, 2*time.Second, time.Minute)
	server.EnableHTTP2 = true
	server.StartTLS()
	start := func() {
		for range 2 {
			importTestH2(t, server, 0, 1, protocol.MethodConfigImport, `{"large":"result"}`)
		}
	}
	stallImports(t, server.Client(), server.URL, entered, release, start)
}

// An import admitted while another reply on its HTTP/2 connection is
// already blocked writing to a client that stopped reading frees its slot:
// admission bounds the write in progress.
func TestImportBoundsAWritePendingAtAdmission(t *testing.T) {
	backend, entered, release := stallBackend(t)
	stall := backend.call
	backend.call = func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
		if method == "large.result" {
			return json.RawMessage(`"` + strings.Repeat("x", 8<<20) + `"`), nil
		}
		return stall(ctx, method, params)
	}
	// Longer than the other stall tests: the bound starts at admission,
	// before the 503 probe.
	server := importTestUnstarted(t, backend, 5*time.Second, time.Minute)
	server.EnableHTTP2 = true
	server.StartTLS()
	start := func() {
		framer := importTestH2Conn(t, server, 1<<30)
		importTestH2Request(t, server, framer, 1, "large.result", "{}")
		// On loopback the 8 MiB reply fills the socket buffers within
		// milliseconds and blocks the frame writer.
		time.Sleep(time.Second)
		importTestH2Request(t, server, framer, 3, "config.import", `{"large":"result"}`)
		importTestH2Request(t, server, framer, 5, "config.import", `{"large":"result"}`)
	}
	stallImports(t, server.Client(), server.URL, entered, release, start)
}

// An import whose server takes longer than the idle limit still gets its
// reply: the deadline set at admission is renewed by each write.
func TestImportReplyAfterASlowBackend(t *testing.T) {
	idle := 200 * time.Millisecond
	server := importTestServer(t, &importTestBackend{call: func(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
		time.Sleep(3 * idle)
		return json.RawMessage(`{"imported":true}`), nil
	}}, idle, time.Minute)
	res, err := server.Client().Post(server.URL+"/api/v1/config.import", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || err != nil || string(body) != `{"imported":true}` {
		t.Fatalf("reply after a slow import = %d %q, %v", res.StatusCode, body, err)
	}
}

// A reply cut short at the import's total limit ends as a truncated body,
// not as a complete response carrying only a prefix of the JSON.
func TestImportReplyCutAtTotalLimitIsTruncated(t *testing.T) {
	server := importTestUnstarted(t, &importTestBackend{call: func(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
		return json.RawMessage(`"` + strings.Repeat("x", 8<<20) + `"`), nil
	}}, 30*time.Second, 300*time.Millisecond)
	// Without small buffers on both ends the kernel may absorb the reply.
	server.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			if err := c.(*importConn).Conn.(*net.TCPConn).SetWriteBuffer(128 << 10); err != nil {
				t.Error(err)
			}
		}
	}
	server.Start()
	conn, reader := importTestConn(t, server)
	if err := conn.(*net.TCPConn).SetReadBuffer(128 << 10); err != nil {
		t.Fatal(err)
	}
	// The server's idle limit, not a load-dependent client deadline, ends
	// a stuck reply.
	if err := conn.SetDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The reply has started, so its total limit is running; it passes
	// while the next piece waits for the full socket buffers.
	time.Sleep(time.Second)
	body, err := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("reply cut at the total limit: status %d, %d of %d bytes, error %v", res.StatusCode, len(body), 8<<20+2, err)
	}
}

// pieceRecorder records an import reply's writes and the write deadlines
// set through http.ResponseController, in order.
type pieceRecorder struct {
	header http.Header
	events []pieceEvent
}

type pieceEvent struct {
	deadline, at time.Time
	write        []byte
}

func (p *pieceRecorder) Header() http.Header { return p.header }

func (p *pieceRecorder) WriteHeader(int) {}

func (p *pieceRecorder) Write(b []byte) (int, error) {
	p.events = append(p.events, pieceEvent{write: bytes.Clone(b), at: time.Now()})
	return len(b), nil
}

func (p *pieceRecorder) SetWriteDeadline(deadline time.Time) error {
	p.events = append(p.events, pieceEvent{deadline: deadline})
	return nil
}

func (p *pieceRecorder) FlushError() error { return nil }

// Over HTTP/2 an import reply goes out in pieces of at most one TLS record,
// each after a fresh stream write deadline, so a reader granting about a
// record per idle limit keeps its reply.
func TestImportReplyPiecesOverHTTP2(t *testing.T) {
	reply := []byte(`"` + strings.Repeat("x", 80<<10-2) + `"`)
	g := &Gateway{configImportIdle: time.Minute, configImportDuration: time.Hour}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/config.import", nil)
	r.ProtoMajor, r.ProtoMinor = 2, 0
	w := &pieceRecorder{header: http.Header{}}
	start := time.Now()
	g.writeImportReply(w, r, http.StatusOK, reply)
	if got := w.header.Get("Content-Length"); got != strconv.Itoa(len(reply)) {
		t.Fatalf("Content-Length = %q, want %d", got, len(reply))
	}
	var sent []byte
	last := start
	for i, e := range w.events {
		if e.write == nil {
			continue
		}
		if len(e.write) > 16<<10 {
			t.Fatalf("piece of %d bytes is larger than a TLS record", len(e.write))
		}
		if i == 0 || w.events[i-1].write != nil || w.events[i-1].deadline.Before(last.Add(g.configImportIdle)) {
			t.Fatalf("piece %d bytes into the reply was written without a fresh write deadline", len(sent))
		}
		sent, last = append(sent, e.write...), e.at
	}
	if !bytes.Equal(sent, reply) {
		t.Fatalf("pieces carry %d bytes that differ from the %d-byte reply", len(sent), len(reply))
	}
}

// stallListener's connections block every write that stall matches until
// the write deadline, as a socket whose peer stopped reading would, or
// until the test ends. entered receives one value per such write as it
// blocks; once its deadline has passed and probed is closed, the write
// fails and expired receives one.
type stallListener struct {
	net.Listener
	stall            func([]byte) bool
	entered, expired chan struct{}
	probed           chan struct{}
	done             chan struct{}
}

func (l stallListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &stallConn{Conn: conn, l: l}, nil
}

type stallConn struct {
	net.Conn
	l        stallListener
	mu       sync.Mutex
	deadline time.Time
}

func (c *stallConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *stallConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

func (c *stallConn) Write(p []byte) (int, error) {
	if !c.l.stall(p) {
		return c.Conn.Write(p)
	}
	c.l.entered <- struct{}{}
	c.mu.Lock()
	deadline := c.deadline
	c.mu.Unlock()
	var expired <-chan time.Time
	if !deadline.IsZero() {
		expired = time.After(time.Until(deadline))
	}
	select {
	case <-expired:
	case <-c.l.done:
		return 0, net.ErrClosed
	}
	// Holding the slot until the test has probed it keeps the 503 check
	// independent of how long the probe takes.
	select {
	case <-c.l.probed:
		c.l.expired <- struct{}{}
		return 0, os.ErrDeadlineExceeded
	case <-c.l.done:
		return 0, net.ErrClosed
	}
}

// importTestStall serves the gateway with a stallListener below its
// listener wrapper, where the socket would be.
func importTestStall(t *testing.T, idle time.Duration, stall func([]byte) bool) (*httptest.Server, stallListener) {
	t.Helper()
	server := importTestUnstarted(t, &importTestBackend{}, idle, time.Minute)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	wrapper := server.Listener.(importListener)
	l := stallListener{Listener: wrapper.Listener, stall: stall, entered: make(chan struct{}, 8), expired: make(chan struct{}, 8),
		probed: make(chan struct{}), done: done}
	wrapper.Listener = l
	server.Listener = wrapper
	server.Start()
	return server, l
}

// stallTwo sends request on two connections whose replies stall, waits
// until both stalled writes have begun, checks that the two imports hold
// both slots, then that each write's deadline passes and a slot comes free.
func stallTwo(t *testing.T, server *httptest.Server, l stallListener, request string) {
	t.Helper()
	for range 2 {
		conn, _ := importTestConn(t, server)
		if _, err := io.WriteString(conn, request); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(ch chan struct{}, what string) {
		t.Helper()
		for range 2 {
			select {
			case <-ch:
			case <-time.After(30 * time.Second):
				t.Fatalf("a stalled write never %s", what)
			}
		}
	}
	wait(l.entered, "began")
	if status := postImport(t, server.Client(), server.URL); status != http.StatusServiceUnavailable {
		t.Fatalf("config.import while two imports are admitted = %d, want 503", status)
	}
	close(l.probed)
	wait(l.expired, "reached its deadline")
	within := 30 * time.Second
	for end := time.Now().Add(within); postImport(t, server.Client(), server.URL) != http.StatusOK; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("slots still held %s after the stalled writes expired", within)
		}
	}
}

// An HTTP/1 client that asks for 100 Continue and then stops reading
// blocks that write, which net/http makes inside the first body read.
func TestImportContinueWriteDeadline(t *testing.T) {
	server, l := importTestStall(t, 2*time.Second, func(p []byte) bool { return bytes.HasPrefix(p, []byte("HTTP/1.1 100 Continue")) })
	stallTwo(t, server, l, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\n")
}

// A malformed chunked trailer fails the body read with an error quoting
// the trailer line, escaped to more than net/http buffers; its reply is
// bounded like any other while the slot is held.
func TestImportReadErrorReplyWriteDeadline(t *testing.T) {
	server, l := importTestStall(t, 2*time.Second, func(p []byte) bool { return bytes.HasPrefix(p, []byte("HTTP/1.1 400")) })
	stallTwo(t, server, l, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\nX: "+strings.Repeat("\x01", 3000)+"\r\n\r\n")
}

// Once the imports on a connection are done, its writes are as on any
// other route: a large reply on the same HTTP/2 connection to a reader
// that pauses past the idle limit is not cut.
func TestImportLeavesOtherWritesUnbounded(t *testing.T) {
	idle := 200 * time.Millisecond
	server := importTestUnstarted(t, &importTestBackend{call: func(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
		if method == "large.result" {
			return json.RawMessage(`"` + strings.Repeat("x", 8<<20) + `"`), nil
		}
		return nil, nil
	}}, idle, time.Minute)
	server.EnableHTTP2 = true
	server.StartTLS()
	framer := importTestH2Conn(t, server, 1<<30)
	importTestH2Request(t, server, framer, 1, "config.import", "{}")
	importTestH2Read(t, framer, 1)
	importTestH2Request(t, server, framer, 3, "large.result", "{}")
	time.Sleep(5 * idle)
	if n := importTestH2Read(t, framer, 3); n < 8<<20 {
		t.Fatalf("a reply on a connection with no import in flight carried %d bytes", n)
	}
}

// captureListener hands every connection it accepts to conns.
type captureListener struct {
	net.Listener
	conns chan net.Conn
}

func (l captureListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil {
		l.conns <- conn
	}
	return conn, err
}

// Every way an admitted import ends, a panic included, lowers its
// connection's count back to zero.
func TestImportCountReturnsToZero(t *testing.T) {
	server := importTestUnstarted(t, &importTestBackend{call: func(_ context.Context, _ string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
		switch string(params) {
		case `{"panic":true}`:
			panic("test panic")
		case `{"fail":true}`:
			return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "refused"}
		}
		return nil, nil
	}}, 2*time.Second, time.Minute)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	conns := make(chan net.Conn, 16)
	server.Listener = captureListener{Listener: server.Listener, conns: conns}
	server.Start()
	for _, request := range []string{
		"Content-Length: 2\r\n\r\n{}",
		"Content-Length: 13\r\n\r\n{\"fail\":true}",
		"Content-Length: 1\r\n\r\n{",
		"Transfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\nX: \x01\r\n\r\n",
		"Content-Length: 14\r\n\r\n{\"panic\":true}",
	} {
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\nContent-Type: application/json\r\n"+request); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.Copy(io.Discard, conn)
		_ = conn.Close()
		ic := (<-conns).(*importConn)
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			ic.mu.Lock()
			n := ic.imports
			ic.mu.Unlock()
			if n == 0 {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("after %q the connection still counts %d imports", request, n)
			}
		}
	}
}

type deadlineConn struct {
	net.Conn
	mu        sync.Mutex
	read      int
	bodyStart int
	bodyEnd   int
	deadline  time.Time
	pending   time.Time
	fault     error
	reads     chan struct{}
}

func (c *deadlineConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if !c.pending.IsZero() && c.fault == nil {
		c.fault = fmt.Errorf("read blocked on a deadline not refreshed after the read that returned at %v", c.pending)
	}
	if c.read >= c.bodyEnd && c.deadline.After(time.Now().Add(httpReadHeaderTimeout)) && c.fault == nil {
		c.fault = fmt.Errorf("read after the import body blocked on deadline %v", c.deadline)
	}
	c.mu.Unlock()
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.mu.Lock()
		c.read += n
		headerRead := c.read >= c.bodyStart
		if headerRead && c.read < c.bodyEnd {
			c.pending = time.Now()
		}
		c.mu.Unlock()
		if headerRead {
			select {
			case c.reads <- struct{}{}:
			default:
			}
		}
	}
	return n, err
}

func (c *deadlineConn) SetReadDeadline(deadline time.Time) error {
	c.mu.Lock()
	outstanding := c.read > c.bodyStart && c.read < c.bodyEnd
	switch {
	case c.fault != nil:
	case deadline.IsZero() && outstanding:
		c.fault = fmt.Errorf("read deadline cleared after %d of %d request bytes", c.read, c.bodyEnd)
	case deadline.After(time.Now().Add(configImportTestIdle)):
		c.fault = fmt.Errorf("read deadline %v is further out than the idle limit", deadline)
	}
	if (deadline.IsZero() && !outstanding) || !deadline.Before(c.pending.Add(configImportTestIdle)) {
		c.pending = time.Time{}
	}
	c.deadline = deadline
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(deadline)
}

type deadlineListener struct {
	net.Listener
	conns chan *deadlineConn
}

func (l deadlineListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	wrapped := &deadlineConn{Conn: conn, reads: make(chan struct{}, 1)}
	l.conns <- wrapped
	return wrapped, nil
}

const configImportTestIdle = time.Minute

func TestConfigImportProgressAndKeepalive(t *testing.T) {
	server := importTestUnstarted(t, &importTestBackend{}, configImportTestIdle, time.Hour)
	wrapper := server.Listener.(importListener)
	listener := deadlineListener{Listener: wrapper.Listener, conns: make(chan *deadlineConn, 1)}
	wrapper.Listener = listener
	server.Listener = wrapper
	server.Start()
	conn, reader := importTestConn(t, server)
	serverConn := <-listener.conns
	const header = "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 8\r\n\r\n"
	serverConn.mu.Lock()
	serverConn.bodyStart = len(header)
	serverConn.bodyEnd = len(header) + 8
	serverConn.mu.Unlock()
	if _, err := io.WriteString(conn, header); err != nil {
		t.Fatal(err)
	}
	// Write each byte after the server has read the one before, so every
	// byte is its own socket read and must push the idle deadline out
	// again before the next read blocks.
	for _, b := range []byte("      {}") {
		select {
		case <-serverConn.reads:
		case <-time.After(5 * time.Second):
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			importTestResponse(t, reader, http.StatusOK)
			t.Fatal("the server stopped reading the body")
		}
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	importTestResponse(t, reader, http.StatusOK)
	if _, err := fmt.Fprint(conn, "POST /api/v1/run.list HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
		t.Fatal(err)
	}
	importTestResponse(t, reader, http.StatusOK)
	serverConn.mu.Lock()
	defer serverConn.mu.Unlock()
	if serverConn.fault != nil {
		t.Fatal(serverConn.fault)
	}
}

func TestConfigImportAdmissionReleasedOnErrorAndDisconnect(t *testing.T) {
	backend := &importTestBackend{call: func(_ context.Context, _ string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
		if string(params) == `{"fail":true}` {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "import denied"}
		}
		return nil, nil
	}}
	server := importTestUnstarted(t, backend, time.Second, time.Minute)
	// With one slot, a single leak refuses every later import.
	server.Config.Handler.(*Gateway).configImports = make(chan struct{}, 1)
	served := importTestServed(t, server, http.StateIdle, http.StateClosed)
	server.Start()
	for range 3 {
		if status := importTestPost(t, server, "config.import", "{"); status != http.StatusBadRequest {
			t.Fatalf("malformed import = %d", status)
		}
		served()
		if status := importTestPost(t, server, "config.import", `{"fail":true}`); status != http.StatusForbidden {
			t.Fatalf("backend-denied import = %d", status)
		}
		served()
	}
	for range 2 {
		conn, reader := importTestConn(t, server)
		if _, err := fmt.Fprint(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000000\r\nExpect: 100-continue\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		importTestResponse(t, reader, http.StatusContinue)
		_ = conn.Close()
		served()
	}
	if status := importTestPost(t, server, "config.import", "{}"); status != http.StatusOK {
		t.Fatalf("import after disconnect = %d", status)
	}
}

func TestConfigImportCancellationInterruptsRead(t *testing.T) {
	g, err := New(Config{Authorize: admitAll(&importTestBackend{})})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	cancels := make(chan context.CancelFunc, 2)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		cancels <- cancel
		g.ServeHTTP(w, r.WithContext(ctx))
	}))
	server.Config.ConnContext = g.srv.ConnContext
	server.Listener = importListener{Listener: server.Listener, idle: g.configImportIdle}
	served := importTestServed(t, server, http.StateIdle, http.StateClosed)
	server.Start()
	defer server.Close()
	for range 3 {
		conn, reader := importTestConn(t, server)
		if _, err := fmt.Fprint(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000000\r\nExpect: 100-continue\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		importTestResponse(t, reader, http.StatusContinue)
		// Cancel the request without disconnecting the peer. Its socket
		// read must wake now, not retain admission until the idle timeout.
		cancel := <-cancels
		cancel()
		importTestResponse(t, reader, http.StatusRequestTimeout)
		_ = conn.Close()
		served()
		importTestSlotsFree(t, g)
	}
}

func TestConfigImportRequiresReadDeadlineSupport(t *testing.T) {
	backend := &stubBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	for range 3 {
		// ResponseRecorder cannot enforce socket deadlines: fail closed,
		// rather than silently disabling protection in this environment.
		if rec := post(g, "/api/v1/config.import", "{}"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("unsupported deadline writer = %d", rec.Code)
		}
	}
	if len(backend.calls) != 0 {
		t.Fatalf("unsupported writer reached backend: %v", backend.calls)
	}
}

func TestCapabilitiesAdvertiseOnlyTheServersFeatures(t *testing.T) {
	for features, want := range map[string][]string{
		"":                         {"*"},
		protocol.FeatureMultiRepo:  {"*", protocol.CapabilityRunRepos},
		protocol.FeatureFileOps:    {"*", protocol.CapabilityFileOps},
		protocol.FeatureFileSearch: {"*", protocol.CapabilityFileSearch},
	} {
		backend := &stubBackend{}
		if features != "" {
			backend.features = []string{features}
		}
		g, err := New(Config{Authorize: admitAll(backend)})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/capabilities", nil))
		var caps protocol.GatewayCapabilities
		if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil || !reflect.DeepEqual(caps.Methods, want) {
			t.Errorf("server features %q: methods = %v, %v; want %v", features, caps.Methods, err, want)
		}
		_ = g.Close()
	}
}

func TestCapabilitiesFillTheSharedFields(t *testing.T) {
	g, err := New(Config{
		Authorize:    admitAll(&stubBackend{features: []string{protocol.FeatureMultiRepo}}),
		Capabilities: protocol.GatewayCapabilities{Gateway: "server", WS: []string{"events"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities = %d: %s", rec.Code, rec.Body)
	}
	var caps protocol.GatewayCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if caps.Gateway != "server" || !reflect.DeepEqual(caps.Methods, []string{"*", protocol.CapabilityRunRepos}) || caps.Local != nil {
		t.Fatalf("capabilities = %+v", caps)
	}
	if !strings.Contains(rec.Body.String(), `"version"`) {
		t.Fatalf("capabilities carry no version: %s", rec.Body)
	}
}

// A cross-site page can post without a CORS preflight only with a simple
// content type, and it always carries its own Origin; both are refused
// before the backend is reached, so a browser's ambient credential on the
// server gateway cannot be borrowed.
func TestAPIRefusesCrossSiteRequests(t *testing.T) {
	backend := &stubBackend{}
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()

	plain := httptest.NewRequest(http.MethodPost, "/api/v1/run.kill", strings.NewReader(`{"run_id":"run_1"}`))
	plain.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, plain)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain POST = %d, want 415: %s", rec.Code, rec.Body)
	}

	foreign := httptest.NewRequest(http.MethodPost, "/api/v1/run.kill", strings.NewReader(`{"run_id":"run_1"}`))
	foreign.Header.Set("Content-Type", "application/json")
	foreign.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	g.ServeHTTP(rec, foreign)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign Origin POST = %d, want 403: %s", rec.Code, rec.Body)
	}
	var body ErrorBody
	if json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Error == nil || body.Error.Code != protocol.CodeDenied {
		t.Fatalf("foreign Origin body = %s", rec.Body)
	}
	if len(backend.calls) != 0 {
		t.Fatalf("cross-site requests reached the backend: %v", backend.calls)
	}

	own := httptest.NewRequest(http.MethodPost, "/api/v1/run.list", strings.NewReader(`{}`))
	own.Header.Set("Content-Type", "application/json; charset=utf-8")
	own.Header.Set("Origin", "http://"+own.Host)
	rec = httptest.NewRecorder()
	g.ServeHTTP(rec, own)
	if rec.Code != http.StatusOK || len(backend.calls) != 1 {
		t.Fatalf("same-origin JSON POST = %d (calls %v), want 200", rec.Code, backend.calls)
	}
}

func TestLocalVerbsAreNotFoundWithoutTheLocalGateway(t *testing.T) {
	g, err := New(Config{Authorize: admitAll(&stubBackend{})})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	if rec := post(g, "/local/v1/link.status", "{}"); rec.Code != http.StatusNotFound {
		t.Fatalf("/local/v1 on a gateway without local verbs = %d, want 404", rec.Code)
	}
}
