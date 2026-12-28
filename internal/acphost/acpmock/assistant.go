package acpmock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
)

// maxShown is how much of one text the scripted assistant repeats.
const maxShown = 2 << 10

// bridge is one stdio MCP server a session named, started as Claude Code
// starts it.
type bridge struct {
	name    string
	session *mcp.ClientSession
}

type mcpServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

// ScriptFile is the name LoadScript's file has beside the agent binary.
const ScriptFile = "acp-mock-script.json"

// ScriptEntry gives the lines the scripted assistant runs for a prompt
// that contains Match and has no call, raw, wait or options line of its own.
type ScriptEntry struct {
	Match string   `json:"match"`
	Lines []string `json:"lines"`
}

// LoadScript reads a JSON list of ScriptEntry. A missing file is an empty
// script.
func LoadScript(file string) ([]ScriptEntry, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("acpmock: read script: %w", err)
	}
	var script []ScriptEntry
	if err = json.Unmarshal(b, &script); err != nil {
		return nil, fmt.Errorf("acpmock: decode script %s: %w", file, err)
	}
	return script, nil
}

func (a *Agent) assistantSession(ctx context.Context, params json.RawMessage) *acp.RequestError {
	if !a.fix.Assistant {
		return nil
	}
	var p struct {
		Meta json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	a.mu.Lock()
	a.meta = p.Meta
	a.mu.Unlock()
	if err := a.openBridges(ctx, params); err != nil {
		return acp.NewInternalError(map[string]any{"details": err.Error()})
	}
	return nil
}

// assistantTurn runs text's own lines, or else the lines of the first
// script entry text contains. ran is false when it runs none.
func (a *Agent) assistantTurn(ctx, turn context.Context, text string) (ran bool) {
	if a.script(ctx, turn, text) {
		return true
	}
	for _, e := range a.fix.Script {
		if strings.Contains(text, e.Match) {
			return a.script(ctx, turn, strings.Join(e.Lines, "\n"))
		}
	}
	return false
}

// openBridges replaces the agent's MCP clients with one per stdio server
// params names. Every adapter the assistant starts opens its session with
// the servers again, so new, resume and load all call it.
func (a *Agent) openBridges(ctx context.Context, params json.RawMessage) error {
	var p struct {
		MCPServers []mcpServer `json:"mcpServers"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return fmt.Errorf("acpmock: decode mcpServers: %w", err)
	}
	a.closeBridges()
	var opened []bridge
	socket := path.Join(coordtransport.AssistantMountDir, "assistant.sock")
	for _, s := range p.MCPServers {
		if s.Command == "" {
			continue
		}
		cmd := exec.Command(s.Command, s.Args...)
		cmd.Env = os.Environ()
		for _, e := range s.Env {
			cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
		}
		cmd.Stderr = os.Stderr
		session, err := mcp.NewClient(&mcp.Implementation{Name: "acp-mock"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			for _, b := range opened {
				_ = b.session.Close()
			}
			return fmt.Errorf("acpmock: start MCP server %s: %w", s.Name, err)
		}
		if i := slices.Index(s.Args, "--socket"); len(opened) == 0 && i >= 0 && i+1 < len(s.Args) {
			socket = s.Args[i+1]
		}
		opened = append(opened, bridge{name: s.Name, session: session})
	}
	a.mu.Lock()
	a.bridges, a.socket = opened, socket
	a.mu.Unlock()
	return nil
}

func (a *Agent) closeBridges() {
	a.mu.Lock()
	bridges := a.bridges
	a.bridges = nil
	a.mu.Unlock()
	for _, b := range bridges {
		_ = b.session.Close()
	}
}

// script runs each line of text that is a verb below, in order, and sends
// each line's result as it comes:
// "call <tool> <json>" calls the tool through the first MCP server,
// "raw <method> <json>" calls the tool socket directly, as an agent with a
// shell can, "wait" holds the turn until session/cancel, and "options"
// replies with the _meta of the request that opened the session. A cancel
// ends the turn before the next line. ran is false when text has no such
// line.
func (a *Agent) script(ctx, turn context.Context, text string) (ran bool) {
	for line := range strings.Lines(text) {
		verb, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		if verb != "call" && verb != "raw" && verb != "wait" && verb != "options" {
			continue
		}
		if turn.Err() != nil {
			return true
		}
		ran = true
		name, args, _ := strings.Cut(strings.TrimSpace(rest), " ")
		if args = strings.TrimSpace(args); args == "" {
			args = "{}"
		}
		switch verb {
		case "call":
			a.text(ctx, a.callTool(ctx, turn, name, args))
		case "raw":
			a.text(ctx, a.rawCall(turn, name, args))
		case "wait":
			select {
			case <-turn.Done():
			case <-ctx.Done():
			}
			a.text(ctx, "wait: cancelled\n")
		case "options":
			a.mu.Lock()
			meta := a.meta
			a.mu.Unlock()
			a.text(ctx, "options: "+string(meta)+"\n")
		}
	}
	return ran
}

func (a *Agent) callTool(ctx, turn context.Context, name, args string) string {
	head := "call " + name + ": "
	var input map[string]any
	if err := json.Unmarshal([]byte(args), &input); err != nil {
		return head + "error: arguments: " + err.Error() + "\n"
	}
	a.mu.Lock()
	bridges := a.bridges
	a.mu.Unlock()
	if len(bridges) == 0 {
		return head + "error: the session named no MCP server\n"
	}
	b := bridges[0]
	if a.fix.CodexCalls {
		return a.codexCall(ctx, turn, b, name, input, head)
	}
	id, tool := "mcp-"+rand.Text(), "mcp__"+b.name+"__"+name
	a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": "other", "title": tool,
		"status": "pending", "rawInput": input}, "", tool))
	res, err := b.session.CallTool(turn, &mcp.CallToolParams{Name: name, Arguments: input})
	update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed"}
	out := head + "ok\n"
	switch {
	case err != nil:
		update["status"], out = "failed", head+"error: "+clip(err.Error())+"\n"
	case res.IsError:
		said := failedText(res.Content)
		update["status"], update["rawOutput"] = "failed", said
		update["content"] = []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "```\n" + said + "\n```"}}}
		out = head + "error\n" + describe(res.Content)
	default:
		out += describe(res.Content)
	}
	a.update(ctx, claudeUpdate(update, "", tool))
	return out
}

// codexCall plays callTool as codex-acp 2.13.0 reports an MCP call.
func (a *Agent) codexCall(ctx, turn context.Context, b bridge, name string, input map[string]any, head string) string {
	id, title := "mcp-"+rand.Text(), b.name+": "+name
	raw := map[string]any{"server": b.name, "tool": name, "arguments": input}
	a.update(ctx, claudeUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": "execute", "title": title,
		"status": "in_progress", "rawInput": raw}, "", ""))
	res, err := b.session.CallTool(turn, &mcp.CallToolParams{Name: name, Arguments: input})
	update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "title": title, "status": "completed", "rawInput": raw}
	out := head + "ok\n"
	switch {
	case err != nil:
		update["status"], update["rawOutput"] = "failed", map[string]any{"result": nil, "error": map[string]any{"message": err.Error()}}
		out = head + "error: " + clip(err.Error()) + "\n"
	case res.IsError:
		update["status"], update["rawOutput"] = "failed", map[string]any{"result": res, "error": nil}
		out = head + "error\n" + describe(res.Content)
	default:
		update["rawOutput"] = map[string]any{"result": res, "error": nil}
		out += describe(res.Content)
	}
	a.update(ctx, claudeUpdate(update, "", ""))
	return out
}

// failedText is the text Claude Code gives claude-agent-acp for an MCP
// result with isError: its text blocks joined by a space, or "Unknown
// error". The adapter sends it as rawOutput and, fenced, as content.
func failedText(content []mcp.Content) string {
	var texts []string
	for _, c := range content {
		if t, ok := c.(*mcp.TextContent); ok {
			texts = append(texts, t.Text)
		}
	}
	if len(texts) == 0 {
		return "Unknown error"
	}
	return strings.Join(texts, " ")
}

func (a *Agent) rawCall(turn context.Context, method, params string) string {
	head := "raw " + method + ": "
	if !json.Valid([]byte(params)) {
		return head + "error: params are not JSON\n"
	}
	a.mu.Lock()
	socket := a.socket
	a.mu.Unlock()
	var result json.RawMessage
	if err := coordtransport.Call(turn, socket, method, json.RawMessage(params), &result); err != nil {
		return head + "error: " + clip(err.Error()) + "\n"
	}
	return head + "ok\n" + clip(string(result)) + "\n"
}

// describe lists each content block: its type, a text clipped to maxShown,
// and an image's MIME type, size and sha256.
func describe(content []mcp.Content) string {
	var b strings.Builder
	for _, c := range content {
		switch c := c.(type) {
		case *mcp.TextContent:
			fmt.Fprintf(&b, "- text: %s\n", clip(c.Text))
		case *mcp.ImageContent:
			fmt.Fprintf(&b, "- image: %s %d bytes sha256 %x\n", c.MIMEType, len(c.Data), sha256.Sum256(c.Data))
		default:
			fmt.Fprintf(&b, "- %T\n", c)
		}
	}
	return b.String()
}

func clip(s string) string {
	if len(s) <= maxShown {
		return s
	}
	i := maxShown
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}
