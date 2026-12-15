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

func startScripted(t *testing.T) *scripted {
	t.Helper()
	fix, err := Load("claude")
	if err != nil {
		t.Fatal(err)
	}
	fix.Assistant = true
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

type refusingCaller struct{ message string }

func (c refusingCaller) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return nil, &protocol.Error{Code: protocol.CodeDenied, Message: c.message}
}

// TestScriptedAssistantReportsARefusalAsClaudeAgentACPDoes: a failed MCP
// call updates its tool call with the refusal as rawOutput and, fenced,
// as content, as claude-agent-acp does for a client that is not AIR.
func TestScriptedAssistantReportsARefusalAsClaudeAgentACPDoes(t *testing.T) {
	const refusal = "workspace.list: only you list these"
	s := startScripted(t)
	s.request("initialize", map[string]any{"protocolVersion": 1})
	s.request("session/new", map[string]any{"cwd": "/", "mcpServers": bridgeServers(toolSocket(t, refusingCaller{refusal}))})
	var update map[string]any
	for _, line := range s.request("session/prompt", map[string]any{"sessionId": "s",
		"prompt": []map[string]string{{"type": "text", "text": "call aether_list_workspaces {}"}}}) {
		var msg struct {
			Params struct {
				Update map[string]any `json:"update"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &msg) == nil && msg.Params.Update["sessionUpdate"] == "tool_call_update" {
			update = msg.Params.Update
		}
	}
	content, _ := json.Marshal(update["content"])
	if update["status"] != "failed" || update["rawOutput"] != refusal ||
		string(content) != `[{"content":{"text":"`+"```\\n"+refusal+"\\n```"+`","type":"text"},"type":"content"}]` {
		t.Fatalf("tool_call_update = %+v, content %s", update, content)
	}
}

// answeringCaller answers each method from answers and records the
// parameters it was called with, in order.
type answeringCaller struct {
	answers map[string]string
	mu      sync.Mutex
	calls   []string
}

func (c *answeringCaller) Call(_ context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.mu.Lock()
	c.calls = append(c.calls, method+" "+string(params))
	c.mu.Unlock()
	if a, ok := c.answers[method]; ok {
		return json.RawMessage(a), nil
	}
	return json.RawMessage(`{}`), nil
}

func TestScriptedAssistantCallsANamedTool(t *testing.T) {
	caller := &answeringCaller{answers: map[string]string{
		protocol.MethodRunGet: `{"run":{"id":"run-b1","workspace_id":"ws-shop","title":"Fix the orders test","status":"running"}}`,
	}}
	socket := toolSocket(t, caller)
	s := startScripted(t)
	s.request("initialize", map[string]any{"protocolVersion": 1})
	s.request("session/new", map[string]any{"cwd": "/", "mcpServers": bridgeServers(socket)})
	out := s.prompt("s", "call aether_get_session {\"run_id\":\"run-b1\"}\ncall aether_list_workspaces {}")
	first, second := strings.Index(out, "call aether_get_session: ok"), strings.Index(out, "call aether_list_workspaces: ok")
	if first < 0 || second < first {
		t.Fatalf("the two calls did not reply in order:\n%s", out)
	}
	if !strings.Contains(out, "Fix the orders test") {
		t.Errorf("the reply lacks the tool's text:\n%s", out)
	}
	caller.mu.Lock()
	defer caller.mu.Unlock()
	if len(caller.calls) == 0 || !strings.HasPrefix(caller.calls[0], protocol.MethodRunGet+" ") || !strings.Contains(caller.calls[0], `"run_id":"run-b1"`) {
		t.Errorf("the first call reached the server as %q, want run.get with run_id run-b1", caller.calls)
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
