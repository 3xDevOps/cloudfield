package acphost

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPresentCallKeepsOnlyItsKind: an aether_present call's items keep its
// kind and version, and none of the text the agent sent or got back, as
// Claude Code and Codex report the call.
func TestPresentCallKeepsOnlyItsKind(t *testing.T) {
	const words = "ask me before you touch the checkout page"
	input := map[string]any{"v": 1, "kind": "rule", "key": words, "subject": map[string]any{"workspace": "ws-shop"},
		"reason": "member-a said " + words, "body": map[string]any{"words": words}}
	result := `{"request":{"request_id":"pr-1","state":"parked","rule":{"state":"parked","sentence":"` + words + `"}}}`
	for name, call := range map[string]struct {
		open  map[string]any
		input any
	}{
		"claude": {map[string]any{"title": "mcp__aether__aether_present", "_meta": map[string]any{"claudeCode": map[string]any{"toolName": "mcp__aether__aether_present"}}}, input},
		"codex":  {map[string]any{"title": "mcp.aether.aether_present"}, map[string]any{"server": "aether", "tool": "aether_present", "arguments": input}},
	} {
		t.Run(name, func(t *testing.T) {
			open := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "other", "status": "pending", "rawInput": map[string]any{}}
			for k, v := range call.open {
				open[k] = v
			}
			items := projectCall(t, open,
				map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "in_progress", "rawInput": call.input},
				map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "rawOutput": result,
					"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": result}}}})
			stored, err := json.Marshal(items)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(stored), words) || strings.Contains(string(stored), "ws-shop") {
				t.Fatalf("the item log holds the call's text: %s", stored)
			}
			last := items[len(items)-1].ToolCall
			if last == nil || string(last.RawInput) != `{"kind":"rule","v":1}` || last.RawOutput != nil || last.Content != nil || last.Status != "completed" {
				t.Fatalf("last item = %s; want the completed call with only its kind and version", stored)
			}
		})
	}
}

func projectCall(t *testing.T, updates ...map[string]any) []Item {
	t.Helper()
	var items []Item
	p := newProjector(func(it Item) { items = append(items, it) }, func() {}, func(string, string) {})
	for _, u := range updates {
		raw, err := json.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		p.update("", raw)
	}
	return items
}

// TestOnlyThePresentToolLosesItsText: a call of another tool whose title
// ends in aether_present keeps its input, output and content.
func TestOnlyThePresentToolLosesItsText(t *testing.T) {
	meta := map[string]any{"claudeCode": map[string]any{"toolName": "Bash"}}
	items := projectCall(t,
		map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "execute", "title": "rg aether_present", "status": "pending",
			"rawInput": map[string]any{"command": "rg aether_present"}, "_meta": meta},
		map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "rawOutput": "internal/ops/present.go",
			"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "internal/ops/present.go"}}}, "_meta": meta})
	last := items[len(items)-1].ToolCall
	if last == nil || string(last.RawInput) != `{"command":"rg aether_present"}` || string(last.RawOutput) != `"internal/ops/present.go"` || len(last.Content) != 1 {
		t.Fatalf("last item = %+v; want the call with its input, output and content", last)
	}
}

// TestFailedPresentCallKeepsItsError: a failed aether_present call, or one
// whose request was refused, keeps the error it got, unless the error
// quotes the words or the reason.
func TestFailedPresentCallKeepsItsError(t *testing.T) {
	const words, reason = "words-marker-7f3a", "reason-marker-9c2e"
	meta := map[string]any{"claudeCode": map[string]any{"toolName": "mcp__aether__aether_present"}}
	input := map[string]any{"v": 1, "kind": "rule", "key": "k1", "subject": map[string]any{"workspace": "ws-shop"}, "reason": reason, "body": map[string]any{"words": words}}
	refused := func(why string) string {
		return `{"request":{"request_id":"pr-1","state":"refused","reason":"` + why + `"},"write":"done"}`
	}
	for name, tc := range map[string]struct {
		status, said string
		kept         bool
	}{
		"failed":                {"failed", "present: workspace ws-shop not found", true},
		"failed, quotes words":  {"failed", "present: " + words + " is not allowed", false},
		"failed, quotes reason": {"failed", "present: " + reason + " is not allowed", false},
		"refused":               {"completed", refused("present: at most 20 requests an hour"), true},
		"refused, quotes words": {"completed", refused("rule refused: " + words), false},
	} {
		t.Run(name, func(t *testing.T) {
			items := projectCall(t,
				map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "other", "title": "mcp__aether__aether_present", "status": "pending", "rawInput": input, "_meta": meta},
				map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": tc.status, "rawOutput": tc.said,
					"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "```\n" + tc.said + "\n```"}}}, "_meta": meta})
			stored, _ := json.Marshal(items)
			if strings.Contains(string(stored), words) || strings.Contains(string(stored), reason) {
				t.Fatalf("the item log holds the words or the reason: %s", stored)
			}
			last := items[len(items)-1].ToolCall
			if kept := last.RawOutput != nil && len(last.Content) == 1; kept != tc.kept || last.Status != tc.status {
				t.Fatalf("last item = %s; want the error kept = %v", stored, tc.kept)
			}
		})
	}
}
