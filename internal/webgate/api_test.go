package webgate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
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

	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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

	longest := `{"audio_base64":"` + strings.Repeat("A", 4*(44+3840000+2)/3) + `","hints":["aether"]}`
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

// member.import shares config.import's two admission slots, held through
// the backend call: the server dashboard reaches the server in-process,
// past the SSH large-frame slots.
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
	server := importTestServer(t, backend, time.Second, time.Minute)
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
	release <- struct{}{}
	release <- struct{}{}
	for range 2 {
		if status := <-done; status != http.StatusOK {
			t.Fatalf("admitted member.import = %d", status)
		}
	}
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
	g, err := New(Config{Authorize: admitAll(backend)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()

	server := httptest.NewServer(g)
	defer server.Close()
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

// importTestUnstarted serves the gateway's own http.Server, whose
// connection context lets an overdue import reply close its connection.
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
	t.Cleanup(func() {
		server.Close()
		_ = g.Close()
	})
	return server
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
	server := importTestServer(t, backend, time.Second, time.Minute)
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
			server := importTestServer(t, &importTestBackend{}, tc.idle, tc.total)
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

// stallImports starts two imports with body, whose clients never read the
// reply, and checks that they hold both slots and then free them once the
// stalled reply times out.
func stallImports(t *testing.T, client *http.Client, url string, entered chan struct{}, release func(), start func(body string), body string) {
	t.Helper()
	start(body)
	start(body)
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
// an error, frees its slot once a write stalls past the idle limit.
func TestImportResultWriteDeadline(t *testing.T) {
	for _, c := range importStallCases {
		method, body := c[0], c[1]
		t.Run(method+" "+body, func(t *testing.T) {
			backend, entered, release := stallBackend(t)
			server := importTestServer(t, backend, 2*time.Second, time.Minute)
			start := func(body string) {
				conn, _ := importTestConn(t, server)
				// Without a small receive buffer the kernel may absorb the reply.
				if err := conn.(*net.TCPConn).SetReadBuffer(4 << 10); err != nil {
					t.Fatal(err)
				}
				if _, err := fmt.Fprintf(conn, "POST /api/v1/%s HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", method, len(body), body); err != nil {
					t.Fatal(err)
				}
			}
			stallImports(t, server.Client(), server.URL, entered, release, start, body)
		})
	}
}

// Over HTTP/2 a client that grants a huge flow-control window and then
// stops reading its TLS socket blocks the connection's frame writer, which
// a stream's write deadline cannot unblock; closing the connection must.
func TestImportResultWriteDeadlineOverHTTP2(t *testing.T) {
	for _, c := range importStallCases {
		method, body := c[0], c[1]
		t.Run(method+" "+body, func(t *testing.T) {
			backend, entered, release := stallBackend(t)
			server := importTestUnstarted(t, backend, 2*time.Second, time.Minute)
			server.EnableHTTP2 = true
			server.StartTLS()
			tlsConfig := server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			tlsConfig.NextProtos = []string{"h2"}
			tlsConfig.ServerName = "127.0.0.1"
			start := func(body string) {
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
				if err := framer.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 1 << 30}); err != nil {
					t.Fatal(err)
				}
				if err := framer.WriteWindowUpdate(0, 1<<30); err != nil {
					t.Fatal(err)
				}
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
				if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, BlockFragment: block.Bytes(), EndHeaders: true}); err != nil {
					t.Fatal(err)
				}
				if err := framer.WriteData(1, true, []byte(body)); err != nil {
					t.Fatal(err)
				}
			}
			stallImports(t, server.Client(), server.URL, entered, release, start, body)
		})
	}
}

// stallListener's connections block every write that stall matches until
// the write deadline, as a socket whose peer stopped reading would, or
// until the test ends. entered receives one value per such write as it
// blocks; once its deadline has passed and probed is closed, the write
// fails and expired receives one. stale is set when the connection starts
// a read whose write deadline lags behind its read deadline.
type stallListener struct {
	net.Listener
	stall            func([]byte) bool
	entered, expired chan struct{}
	probed           chan struct{}
	stale            *atomic.Bool
	done             chan struct{}
}

func newStallListener(t *testing.T, inner net.Listener, stall func([]byte) bool) stallListener {
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	return stallListener{Listener: inner, stall: stall, entered: make(chan struct{}, 8), expired: make(chan struct{}, 8),
		probed: make(chan struct{}), stale: new(atomic.Bool), done: done}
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
	l           stallListener
	mu          sync.Mutex
	read, write time.Time
}

func (c *stallConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.read = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *stallConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.write = t
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(t)
}

func (c *stallConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.read, c.write = t, t
	c.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

func (c *stallConn) writeDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.write
}

// Read compares the deadlines' order, not the clock, so a slow machine
// cannot make a current deadline look stale.
func (c *stallConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if !c.write.IsZero() && c.write.Before(c.read) {
		c.l.stale.Store(true)
	}
	c.mu.Unlock()
	return c.Conn.Read(p)
}

func (c *stallConn) Write(p []byte) (int, error) {
	if !c.l.stall(p) {
		return c.Conn.Write(p)
	}
	c.l.entered <- struct{}{}
	var expired <-chan time.Time
	if d := c.writeDeadline(); !d.IsZero() {
		expired = time.After(time.Until(d))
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
// blocks that write, which happens inside the first body read.
func TestImportContinueWriteDeadline(t *testing.T) {
	server := importTestUnstarted(t, &importTestBackend{}, 2*time.Second, time.Minute)
	l := newStallListener(t, server.Listener, func(p []byte) bool { return bytes.HasPrefix(p, []byte("HTTP/1.1 100 Continue")) })
	server.Listener = l
	server.Start()
	stallTwo(t, server, l, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\n")
}

// A malformed chunked trailer fails the body read with an error quoting
// the trailer line, escaped to more than net/http buffers; its reply is
// bounded like any other while the slot is held.
func TestImportReadErrorReplyWriteDeadline(t *testing.T) {
	server := importTestUnstarted(t, &importTestBackend{}, 2*time.Second, time.Minute)
	l := newStallListener(t, server.Listener, func(p []byte) bool { return bytes.HasPrefix(p, []byte("HTTP/1.1 400")) })
	server.Listener = l
	server.Start()
	stallTwo(t, server, l, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\nX: "+strings.Repeat("\x01", 3000)+"\r\n\r\n")
}

// A body read over HTTP/1 can write (a TLS 1.3 KeyUpdate acknowledgement;
// Go's client cannot be made to ask for one), and an expired TLS write
// fails every later one, so a slow, live upload must never read under a
// write deadline that has passed. Each read must carry the write deadline
// forward with the read deadline; the idle limit is long so that no step
// depends on timing.
func TestImportBodyReadKeepsWriteDeadlineCurrent(t *testing.T) {
	server := importTestUnstarted(t, &importTestBackend{}, 30*time.Second, time.Minute)
	l := newStallListener(t, server.Listener, func([]byte) bool { return false })
	server.Listener = l
	server.Start()
	conn, reader := importTestConn(t, server)
	if _, err := fmt.Fprint(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 8\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []byte("      {}") {
		time.Sleep(10 * time.Millisecond)
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	importTestResponse(t, reader, http.StatusOK)
	if l.stale.Load() {
		t.Fatal("a body read started under a write deadline older than its read deadline")
	}
}

type closeCounter struct {
	net.Conn
	closes atomic.Int32
}

func (c *closeCounter) Close() error {
	c.closes.Add(1)
	return nil
}

// A timer callback can start just as the write it guards is re-armed or
// finishes; it must then leave the connection and its other requests be.
func TestOverdueCloserIgnoresALateCallback(t *testing.T) {
	conn := &closeCounter{}
	c := &overdueCloser{conn: conn, timer: time.AfterFunc(time.Hour, func() {})}
	defer c.timer.Stop()
	c.arm(time.Now().Add(time.Hour))
	c.fire()
	c.disarm()
	c.fire()
	if n := conn.closes.Load(); n != 0 {
		t.Fatalf("a late callback closed the connection %d times", n)
	}
	c.arm(time.Now().Add(-time.Millisecond))
	c.fire()
	if n := conn.closes.Load(); n != 1 {
		t.Fatalf("an overdue write closed the connection %d times, want 1", n)
	}
}

func TestConfigImportProgressAndKeepalive(t *testing.T) {
	idle := 200 * time.Millisecond
	server := importTestServer(t, &importTestBackend{}, idle, 3*time.Second)
	conn, reader := importTestConn(t, server)
	if _, err := fmt.Fprint(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 8\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	// Total transfer exceeds idle, but each byte makes timely progress.
	for _, b := range []byte("      {}") {
		if _, err := conn.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	importTestResponse(t, reader, http.StatusOK)
	// The final body's read deadline must not leak into a later request
	// on the same TCP connection.
	time.Sleep(2 * idle)
	if _, err := fmt.Fprint(conn, "POST /api/v1/run.list HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
		t.Fatal(err)
	}
	importTestResponse(t, reader, http.StatusOK)
}

func TestConfigImportAdmissionReleasedOnErrorAndDisconnect(t *testing.T) {
	backend := &importTestBackend{call: func(_ context.Context, _ string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
		if string(params) == `{"fail":true}` {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "import denied"}
		}
		return nil, nil
	}}
	server := importTestServer(t, backend, time.Second, time.Minute)
	for range 3 {
		if status := importTestPost(t, server, "config.import", "{"); status != http.StatusBadRequest {
			t.Fatalf("malformed import = %d", status)
		}
		if status := importTestPost(t, server, "config.import", `{"fail":true}`); status != http.StatusForbidden {
			t.Fatalf("backend-denied import = %d", status)
		}
	}
	for range 2 {
		conn, reader := importTestConn(t, server)
		if _, err := fmt.Fprint(conn, "POST /api/v1/config.import HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000000\r\nExpect: 100-continue\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		importTestResponse(t, reader, http.StatusContinue)
		_ = conn.Close()
	}
	until := time.Now().Add(3 * time.Second)
	for {
		status := importTestPost(t, server, "config.import", "{}")
		if status == http.StatusOK {
			break
		}
		if status != http.StatusServiceUnavailable || time.Now().After(until) {
			t.Fatalf("import after disconnect = %d", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConfigImportCancellationInterruptsRead(t *testing.T) {
	g, err := New(Config{Authorize: admitAll(&importTestBackend{})})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	cancels := make(chan context.CancelFunc, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		cancels <- cancel
		g.ServeHTTP(w, r.WithContext(ctx))
	}))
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

func TestCapabilitiesAdvertiseRunReposOnlyForAServerWithTheFeature(t *testing.T) {
	for features, want := range map[string][]string{
		"":                        {"*"},
		protocol.FeatureMultiRepo: {"*", protocol.CapabilityRunRepos},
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
