package acpmock

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/mcpbridge"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// bridgeEnv makes the test binary serve the real assistant bridge, as
// cloudfield-server mcp --assistant does, on the socket after --socket.
const bridgeEnv = "ACPMOCK_TEST_BRIDGE"

func TestMain(m *testing.M) {
	if os.Getenv(bridgeEnv) == "1" {
		i := slices.Index(os.Args, "--socket")
		if err := mcpbridge.Run(context.Background(), mcpbridge.Config{Assistant: true, Socket: os.Args[i+1]}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// recordingCaller is the member's side of the tool socket.
type recordingCaller struct {
	mu      sync.Mutex
	methods []string
}

func (c *recordingCaller) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.mu.Lock()
	c.methods = append(c.methods, method)
	c.mu.Unlock()
	return json.RawMessage(`{}`), nil
}

func (c *recordingCaller) called() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.methods)
}

// toolSocket serves the real assistant tool socket for caller.
func toolSocket(t *testing.T, caller tools.Caller) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "acpmock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "assistant.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&tools.Server{Caller: caller, Member: "member-a"}).Serve(ctx, ln)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return socket
}

// scripted is one adapter process of the scripted assistant.
type scripted struct {
	t     *testing.T
	in    io.WriteCloser
	lines chan string
	id    int
}

func startScripted(t *testing.T, with ...func(*Fixture)) *scripted {
	t.Helper()
	fix, err := Load("claude")
	if err != nil {
		t.Fatal(err)
	}
	fix.Assistant = true
	for _, f := range with {
		f(&fix)
	}
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		New(fix).Serve(agentIn, agentOut)
	}()
	s := &scripted{t: t, in: hostOut, lines: make(chan string, 64)}
	go func() {
		scan := bufio.NewScanner(hostIn)
		scan.Buffer(nil, 1<<20)
		for scan.Scan() {
			s.lines <- scan.Text()
		}
		close(s.lines)
	}()
	t.Cleanup(func() {
		_ = hostOut.Close()
		<-done
		_ = hostIn.Close()
	})
	return s
}

// request sends method and returns every line through its response.
func (s *scripted) request(method string, params any) []string {
	s.t.Helper()
	s.id++
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": s.id, "method": method, "params": params})
	if err != nil {
		s.t.Fatal(err)
	}
	go func() { _, _ = s.in.Write(append(b, '\n')) }()
	var got []string
	want := fmt.Sprintf(`"id":%d,`, s.id)
	for {
		select {
		case line, ok := <-s.lines:
			if !ok {
				s.t.Fatalf("%s: the agent closed its output after %q", method, got)
			}
			got = append(got, line)
			if strings.Contains(line, want) && !strings.Contains(line, `"method"`) {
				return got
			}
		case <-time.After(20 * time.Second):
			s.t.Fatalf("%s: no response; lines %q", method, got)
		}
	}
}

func bridgeServers(socket string) []map[string]any {
	return []map[string]any{{"name": "aether", "command": os.Args[0], "args": []string{"mcp", "--assistant", "--socket", socket},
		"env": []map[string]string{{"name": bridgeEnv, "value": "1"}}}}
}

// prompt sends text on session and returns what the agent wrote.
func (s *scripted) prompt(session, text string) string {
	s.t.Helper()
	return strings.Join(s.request("session/prompt", map[string]any{"sessionId": session,
		"prompt": []map[string]string{{"type": "text", "text": text}}}), "\n")
}

func TestScriptedAssistantCallsAToolThroughTheBridge(t *testing.T) {
	caller := &recordingCaller{}
	socket := toolSocket(t, caller)
	s := startScripted(t)
	s.request("initialize", map[string]any{"protocolVersion": 1})
	s.request("session/new", map[string]any{"cwd": "/", "mcpServers": bridgeServers(socket)})
	out := s.prompt("s", "call aether_list_workspaces {}\nraw workspace.get {\"workspace_id\":\"w1\"}\nraw files.search {}")
	for _, want := range []string{
		`call aether_list_workspaces: ok`, `- text: `,
		`raw workspace.get: ok`,
		`raw files.search: error`, `method not found: files.search`,
		`"stopReason":"end_turn"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if got, want := caller.called(), []string{protocol.MethodWorkspaceList, protocol.MethodAgentList, protocol.MethodWorkspaceGet}; !slices.Equal(got, want) {
		t.Errorf("the server was called with %q, want %q", got, want)
	}
}

func TestScriptedAssistantKeepsTheBridgeAfterResume(t *testing.T) {
	socket := toolSocket(t, &recordingCaller{})
	for _, method := range []string{"session/resume", "session/load"} {
		t.Run(method, func(t *testing.T) {
			s := startScripted(t)
			s.request("initialize", map[string]any{"protocolVersion": 1})
			s.request(method, map[string]any{"sessionId": "s1", "cwd": "/", "mcpServers": bridgeServers(socket)})
			if out := s.prompt("s1", "call aether_list_workspaces {}"); !strings.Contains(out, "call aether_list_workspaces: ok") {
				t.Fatalf("a turn after %s did not call the tool:\n%s", method, out)
			}
		})
	}
}

func TestScriptedAssistantDescribesAnImage(t *testing.T) {
	long := "a" + strings.Repeat("é", 1500)
	got := describe([]mcp.Content{&mcp.TextContent{Text: long}, &mcp.ImageContent{MIMEType: "image/png", Data: []byte("hello")}})
	want := "- text: " + long[:2047] + "\n- image: image/png 5 bytes sha256 2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// texts joins the text of every agent message chunk in lines.
func texts(t *testing.T, lines []string) string {
	t.Helper()
	var b strings.Builder
	for _, line := range lines {
		var m struct {
			Method string `json:"method"`
			Params struct {
				Update struct {
					Kind    string `json:"sessionUpdate"`
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.Method == "session/update" && m.Params.Update.Kind == "agent_message_chunk" {
			b.WriteString(m.Params.Update.Content.Text)
		}
	}
	return b.String()
}

func TestScriptedAssistantRunsTheLinesForAMatchingPrompt(t *testing.T) {
	file := filepath.Join(t.TempDir(), ScriptFile)
	if err := os.WriteFile(file, []byte(`[{"match":"Wake batch","lines":["call aether_list_workspaces {}","raw workspace.get {\"workspace_id\":\"w1\"}"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	script, err := LoadScript(file)
	if err != nil {
		t.Fatal(err)
	}
	caller := &recordingCaller{}
	socket := toolSocket(t, caller)
	s := startScripted(t, func(f *Fixture) { f.Script = script })
	s.request("initialize", map[string]any{"protocolVersion": 1})
	s.request("session/new", map[string]any{"cwd": "/", "mcpServers": bridgeServers(socket)})
	out := s.prompt("s", "Wake batch wb-1 for member-a: two items changed.")
	for _, want := range []string{`call aether_list_workspaces: ok`, `raw workspace.get: ok`, `"stopReason":"end_turn"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	s.prompt("s", "A prompt no entry matches.")
	if got, want := caller.called(), []string{protocol.MethodWorkspaceList, protocol.MethodAgentList, protocol.MethodWorkspaceGet}; !slices.Equal(got, want) {
		t.Errorf("the server was called with %q, want %q", got, want)
	}
}

func TestLoadScriptWithoutAFileIsEmpty(t *testing.T) {
	script, err := LoadScript(filepath.Join(t.TempDir(), ScriptFile))
	if err != nil || script != nil {
		t.Fatalf("LoadScript of a missing file = %v, %v; want nil, nil", script, err)
	}
	bad := filepath.Join(t.TempDir(), ScriptFile)
	if err = os.WriteFile(bad, []byte(`{"match":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadScript(bad); err == nil {
		t.Fatal("LoadScript of an object, not a list, returned no error")
	}
}

func TestScriptedAssistantWaitsUntilCancelled(t *testing.T) {
	caller := &recordingCaller{}
	socket := toolSocket(t, caller)
	s := startScripted(t)
	s.request("initialize", map[string]any{"protocolVersion": 1})
	s.request("session/new", map[string]any{"cwd": "/", "mcpServers": bridgeServers(socket)})
	done := make(chan []string, 1)
	go func() {
		done <- s.request("session/prompt", map[string]any{"sessionId": "s",
			"prompt": []map[string]string{{"type": "text", "text": "call aether_list_workspaces {}\nwait\ncall aether_list_workspaces {}"}}})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(caller.called(), protocol.MethodWorkspaceList) {
		if time.Now().After(deadline) {
			t.Fatal("the line before wait never ran")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case lines := <-done:
		t.Fatalf("the turn ended before a cancel:\n%s", strings.Join(lines, "\n"))
	case <-time.After(300 * time.Millisecond):
	}
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": "s"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.in.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	var lines []string
	select {
	case lines = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the turn did not end at the cancel")
	}
	out := strings.Join(lines, "\n")
	if !strings.Contains(out, `"stopReason":"cancelled"`) || !strings.Contains(texts(t, lines), "wait: cancelled") {
		t.Fatalf("output after the cancel:\n%s", out)
	}
	if n := len(slices.DeleteFunc(caller.called(), func(m string) bool { return m != protocol.MethodWorkspaceList })); n != 1 {
		t.Fatalf("the server got %d workspace lists, want 1: the line after wait ran after the cancel", n)
	}
}

func TestScriptedAssistantRepliesWithTheSessionMeta(t *testing.T) {
	s := startScripted(t)
	s.request("initialize", map[string]any{"protocolVersion": 1})
	meta := map[string]any{"claudeCode": map[string]any{"options": map[string]any{"tools": []string{}, "strictMcpConfig": true}}}
	s.request("session/new", map[string]any{"cwd": "/", "mcpServers": []any{}, "_meta": meta})
	got := texts(t, s.request("session/prompt", map[string]any{"sessionId": "s",
		"prompt": []map[string]string{{"type": "text", "text": "options"}}}))
	want, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if got != "options: "+string(want)+"\n" {
		t.Fatalf("reply = %q, want options: %s", got, want)
	}
}
