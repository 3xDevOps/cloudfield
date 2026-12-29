package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const screensTerminal = `{"terminal_id":"shell","incarnation":"inc-1","name":"dev server","started_by":"run_agent","cols":80,"rows":24,"process":{"state":"running"}}`

// screensReplies answer the dev reads the screens op calls.
var screensReplies = map[string]string{
	protocol.MethodDevTerminalList: `{"terminals":[` + screensTerminal + `]}`,
	protocol.MethodDevTerminalOutput: `{"terminal":` + screensTerminal + `,"start":{"epoch":"e1","sequence":0},"next":{"epoch":"e1","sequence":42},` +
		`"position":{"epoch":"e1","sequence":42},"text":"export GH=` + screenToken + ` ` + strings.Repeat("a", 700) + `","data":"c2VjcmV0","more":false}`,
	protocol.MethodDevTerminalScreen: `{"terminal":` + screensTerminal + `,"screen_revision":7,"geometry_revision":1,"cursor":{"x":1,"y":0,"visible":true},` +
		`"text":"$ gh auth token\n` + screenToken + `","lines":[{"text":"$","wrapped":false,"cells":[{"text":"$","width":1}]}],"palette":["#000000"],"truncated":false}`,
	protocol.MethodDevTerminalWait:   `{"terminal":` + screensTerminal + `,"position":{"epoch":"e1","sequence":50},"screen_revision":8,"matched":true}`,
	protocol.MethodDevBrowserStatus:  `{"available":true,"running":true,"state":"running","session_id":"bs-1","selected_page_id":"page-1"}`,
	protocol.MethodDevBrowserPages:   `{"pages":[{"session_id":"bs-1","page_id":"page-1","page_revision":3,"viewport_id":"vp-1","url":"https://shop.test/reset/k9TzQ2xWv7?code=abc","title":"Reset","width":1280,"height":720}],"selected_page_id":"page-1"}`,
	protocol.MethodDevBrowserConsole: `{"entries":[{"sequence":1,"time":"t","level":"error","text":"failed ` + screenToken + `","url":"https://shop.test/app.js"}],"next":1}`,
	protocol.MethodDevBrowserNetwork: `{"entries":[{"sequence":2,"time":"t","url":"https://shop.test/reset/k9TzQ2xWv7","method":"GET","failure":"net::ERR_FAILED"}],"next":2}`,
	protocol.MethodDevControlStatus:  `{"surface":{"kind":"terminal","id":"shell","incarnation":"inc-1"},"controller":{"kind":"member","member_id":"m2","control_session_id":"cs-1","control_generation":4,"connected":true,"acquired_at":"t"}}`,
	protocol.MethodDevPortList:       `{"ports":[{"port":3000,"address":"0.0.0.0","process":"node"}]}`,
}

// screensCaller is fakeCaller, answering the dev reads with
// screensReplies.
type screensCaller struct{ fakeCaller }

func (c *screensCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	result, rpcErr := c.fakeCaller.Call(ctx, method, params)
	if reply, ok := screensReplies[method]; ok {
		return json.RawMessage(reply), nil
	}
	return result, rpcErr
}

// screensSession serves the assistant's ops, with assistant-access on,
// over a socket server whose caller is c, as the bridge does.
func screensSession(t *testing.T, c Caller) *mcp.ClientSession {
	t.Helper()
	s := &Server{Caller: c, Member: "m1", Access: true, AdmitRead: allowReads}
	call := func(ctx context.Context, method string, params, result any) error {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		out, rpcErr := s.dispatch(ctx, protocol.Request{Method: method, Params: raw})
		if rpcErr != nil {
			return rpcErr
		}
		return json.Unmarshal(out, result)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	ops.RegisterAssistant(srv, call, true, false, func(string) bool { return false })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// readScreens calls cloudfield_session_screens and returns its result as
// JSON text, failing the test if the tool failed.
func readScreens(t *testing.T, cs *mcp.ClientSession, args map[string]any) map[string]any {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_session_screens", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || res.StructuredContent == nil {
		t.Fatalf("cloudfield_session_screens %v failed: %v", args, res.Content)
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func untrustedText(t *testing.T, out map[string]any) string {
	t.Helper()
	u, _ := out["untrusted"].(map[string]any)
	text, ok := u["text"].(string)
	if !ok {
		t.Fatalf("no untrusted.text in %v", out)
	}
	return text
}

// TestTerminalTextIsUntrustedClippedAndScreened: terminal output and
// screen text reach the assistant only under untrusted, clipped, with the
// token in them screened.
func TestTerminalTextIsUntrustedClippedAndScreened(t *testing.T) {
	cs := screensSession(t, &screensCaller{})
	for _, action := range []string{"output", "screen"} {
		out := readScreens(t, cs, map[string]any{"action": action, "run_id": "run-1", "terminal_id": "shell"})
		text := untrustedText(t, out)
		if _, plain := out["text"]; plain || strings.Contains(text, "ghp_") || !strings.Contains(text, "[secret]") || utf8.RuneCountInString(text) > 601 {
			t.Fatalf("%s = %v; want its text only under untrusted, screened and at most 600 runes", action, out)
		}
	}
}

// pagedScreenCaller is screensCaller with a screen whose page at each row
// offset is pages' reply, after the terminal and cursor; it refuses any
// other offset.
type pagedScreenCaller struct {
	screensCaller
	terminal, cursor string
	pages            map[int]string
}

func (c *pagedScreenCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method != protocol.MethodDevTerminalScreen {
		return c.screensCaller.Call(ctx, method, params)
	}
	var p protocol.DevTerminalScreenParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	}
	page, ok := c.pages[p.RowOffset]
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("no page at row %d", p.RowOffset)}
	}
	return json.RawMessage(`{"terminal":` + c.terminal + `,"cursor":` + c.cursor + `,"screen_revision":7,"row_offset":` + strconv.Itoa(p.RowOffset) + `,` + page + `}`), nil
}

// TestScreenKeepsItsBottomRows: a screen reads as the rows that end on
// the cursor's row, and as its last 600 runes when longer: the newest
// output and the prompt are there.
func TestScreenKeepsItsBottomRows(t *testing.T) {
	wide := `{"terminal_id":"shell","incarnation":"inc-1","name":"dev server","started_by":"run_agent","cols":200,"rows":50,"process":{"state":"running"}}`
	for _, tc := range []struct {
		name   string
		caller *pagedScreenCaller
	}{
		{"past the limit", &pagedScreenCaller{terminal: screensTerminal, cursor: `{"x":2,"y":13}`, pages: map[int]string{
			0:  `"text":"` + strings.Repeat("old ", 200) + `","next_row":12`,
			12: `"text":"build failed\n$ "`}}},
		{"past the pages", &pagedScreenCaller{terminal: wide, cursor: `{"x":2,"y":49}`, pages: map[int]string{
			0:  `"text":"top","next_row":1`,
			42: `"text":"build failed\n$ "`}}},
	} {
		out := readScreens(t, screensSession(t, tc.caller), map[string]any{"action": "screen", "run_id": "run-1", "terminal_id": "shell"})
		text := untrustedText(t, out)
		if !strings.HasSuffix(text, "build failed\n$") || strings.Contains(text, "top") || utf8.RuneCountInString(text) > 601 || out["truncated"] != true {
			t.Errorf("%s: screen = %q (%d runes), truncated %v; want its bottom rows, cut", tc.name, text, utf8.RuneCountInString(text), out["truncated"])
		}
	}
}

// TestRawOutputAndWaitContainsAreRefusedOnTheSocket: a raw socket call for
// raw terminal bytes, or for a wait that tests text, is refused before it
// reaches the server; the text output and a revision wait pass.
func TestRawOutputAndWaitContainsAreRefusedOnTheSocket(t *testing.T) {
	fc := &screensCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	target := protocol.DevTerminalTarget{DevRunParams: protocol.DevRunParams{RunID: "run-1"}, TerminalID: "shell", Incarnation: "inc-1"}
	refused := []struct {
		method string
		params any
	}{
		{protocol.MethodDevTerminalOutput, protocol.DevTerminalOutputParams{DevTerminalTarget: target, Format: "raw"}},
		{protocol.MethodDevTerminalWait, protocol.DevTerminalWaitParams{DevTerminalTarget: target, Contains: "ghp_A", TimeoutMS: 10}},
	}
	for _, c := range refused {
		if err := coordtransport.Call(t.Context(), sock, c.method, c.params, nil); rpcCode(t, err) != protocol.CodeInvalidParams {
			t.Fatalf("%s %+v = %v, want refused as invalid params", c.method, c.params, err)
		}
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("refused calls reached the server: %v", got)
	}
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodDevTerminalOutput, protocol.DevTerminalOutputParams{DevTerminalTarget: target}, nil); err != nil {
		t.Fatalf("text output = %v", err)
	}
	if err := coordtransport.Call(t.Context(), sock, protocol.MethodDevTerminalWait, protocol.DevTerminalWaitParams{DevTerminalTarget: target, AfterScreenRevision: 7, TimeoutMS: 10}, nil); err != nil {
		t.Fatalf("revision wait = %v", err)
	}
}

// TestScreenReplyCarriesNoCells: a raw socket read of a terminal returns
// its rendered text, never its rows of cells, its palette or its bytes.
func TestScreenReplyCarriesNoCells(t *testing.T) {
	sock := serveServer(t, &Server{Caller: &screensCaller{}, Member: "m1", Access: true, AdmitRead: allowReads})
	target := protocol.DevTerminalTarget{DevRunParams: protocol.DevRunParams{RunID: "run-1"}, TerminalID: "shell", Incarnation: "inc-1"}
	for method, params := range map[string]any{
		protocol.MethodDevTerminalScreen: protocol.DevTerminalScreenParams{DevTerminalTarget: target},
		protocol.MethodDevTerminalOutput: protocol.DevTerminalOutputParams{DevTerminalTarget: target},
	} {
		var out map[string]any
		if err := coordtransport.Call(t.Context(), sock, method, params, &out); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"lines", "palette", "data"} {
			if _, ok := out[field]; ok {
				t.Errorf("%s returned %s: %v", method, field, out)
			}
		}
		if _, ok := out["text"].(string); !ok {
			t.Errorf("%s returned no text: %v", method, out)
		}
	}
}

// TestBrowserURLPathTokenIsScreened: a page at a URL whose path holds a
// token, and a failed request to it, read with that segment as *.
func TestBrowserURLPathTokenIsScreened(t *testing.T) {
	cs := screensSession(t, &screensCaller{})
	for _, action := range []string{"pages", "network"} {
		out := readScreens(t, cs, map[string]any{"action": action, "run_id": "run-1"})
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), "k9TzQ2xWv7") || strings.Contains(string(b), "code=") || !strings.Contains(string(b), "https://shop.test/reset/*") {
			t.Fatalf("%s = %s; want the URL read as https://shop.test/reset/*", action, b)
		}
	}
}

// TestNoBrowserActionOrSnapshotIsReachable: the screens op calls only the
// reads, and no method that types, clicks, navigates, snapshots, takes a
// capture or takes control is served by the socket.
func TestNoBrowserActionOrSnapshotIsReachable(t *testing.T) {
	i := slices.IndexFunc(ops.Ops, func(o ops.Op) bool { return o.Name == "cloudfield_session_screens" })
	if i < 0 {
		t.Fatal("no cloudfield_session_screens op")
	}
	unreached := []string{
		protocol.MethodDevTerminalStart, protocol.MethodDevTerminalInput, protocol.MethodDevTerminalResize, protocol.MethodDevTerminalStop,
		protocol.MethodDevTerminalScreenshot, protocol.MethodDevBrowserOpen, protocol.MethodDevBrowserNavigate, protocol.MethodDevBrowserSnapshot,
		protocol.MethodDevBrowserInspect, protocol.MethodDevBrowserAction, protocol.MethodDevBrowserScreenshot, protocol.MethodDevBrowserViewport,
		protocol.MethodDevBrowserWait, protocol.MethodDevBrowserReset, protocol.MethodDevBrowserClose, protocol.MethodDevControlAcquire,
		protocol.MethodDevControlRelease,
	}
	fc := &screensCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	for _, method := range unreached {
		if slices.Contains(ops.Ops[i].Methods, method) {
			t.Errorf("cloudfield_session_screens calls %s", method)
		}
		if err := coordtransport.Call(t.Context(), sock, method, map[string]any{}, nil); rpcCode(t, err) != protocol.CodeMethodNotFound {
			t.Errorf("%s = %v, want method not found", method, err)
		}
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("calls reached the server: %v", got)
	}
}

// TestScreensOpListsTerminalsOncePerCall: no action lists a session's
// terminals more than once, since each list reattaches to running
// terminals and restores their leases.
func TestScreensOpListsTerminalsOncePerCall(t *testing.T) {
	for _, action := range []string{"terminals", "output", "screen", "wait", "browser", "pages", "console", "network", "control", "ports"} {
		fc := &screensCaller{}
		readScreens(t, screensSession(t, fc), map[string]any{"action": action, "run_id": "run-1", "terminal_id": "shell"})
		lists := 0
		for _, method := range fc.called() {
			if method == protocol.MethodDevTerminalList {
				lists++
			}
		}
		if lists > 1 {
			t.Errorf("%s listed terminals %d times, want at most once", action, lists)
		}
	}
}

// incarnationCaller is screensCaller, refusing a browser read or a
// control status not made at the browser's incarnation bs-1.
type incarnationCaller struct{ screensCaller }

func (c *incarnationCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	var p struct {
		SessionID string `json:"session_id"`
		Surface   struct {
			Incarnation string `json:"incarnation"`
		} `json:"surface"`
	}
	_ = json.Unmarshal(params, &p)
	stale := &protocol.Error{Code: protocol.CodeConflict, Message: "control: stale lease"}
	switch method {
	case protocol.MethodDevBrowserPages, protocol.MethodDevBrowserConsole, protocol.MethodDevBrowserNetwork:
		if p.SessionID != "bs-1" {
			return nil, stale
		}
	case protocol.MethodDevControlStatus:
		if p.Surface.Incarnation != "bs-1" {
			return nil, stale
		}
	}
	return c.screensCaller.Call(ctx, method, params)
}

// TestScreensReadTheBrowserAtItsIncarnation: the browser reads after the
// status are made at the incarnation the status gave.
func TestScreensReadTheBrowserAtItsIncarnation(t *testing.T) {
	cs := screensSession(t, &incarnationCaller{})
	for _, action := range []string{"pages", "console", "network", "control"} {
		readScreens(t, cs, map[string]any{"action": action, "run_id": "run-1"})
	}
}
