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
			var items []Item
			p := newProjector(func(it Item) { items = append(items, it) }, func() {}, func(string, string) {})
			open := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "other", "status": "pending", "rawInput": map[string]any{}}
			for k, v := range call.open {
				open[k] = v
			}
			for _, u := range []map[string]any{open,
				{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "in_progress", "rawInput": call.input},
				{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "rawOutput": result,
					"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": result}}}},
			} {
				raw, err := json.Marshal(u)
				if err != nil {
					t.Fatal(err)
				}
				p.update("", raw)
			}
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
