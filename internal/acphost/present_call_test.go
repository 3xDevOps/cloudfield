package acphost

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPresentCallKeepsOnlyItsKind: an cloudfield_present call's items keep its
// kind and version, and none of the text the agent sent or got back, as
// claude-agent-acp 0.86.0 and codex-acp 2.13.0 report the call.
func TestPresentCallKeepsOnlyItsKind(t *testing.T) {
	const words = "ask me before you touch the checkout page"
	input := map[string]any{"v": 1, "kind": "rule", "key": words, "subject": map[string]any{"workspace": "ws-shop"},
		"reason": "member-a said " + words, "body": map[string]any{"words": words}}
	result := `{"request":{"request_id":"pr-1","state":"parked","rule":{"state":"parked","sentence":"` + words + `"}},"write":"pending"}`
	claudeMeta := map[string]any{"claudeCode": map[string]any{"toolName": "mcp__cloudfield__cloudfield_present"}}
	codexInput := map[string]any{"server": "cloudfield", "tool": "cloudfield_present", "arguments": input}
	codexOutput := map[string]any{"result": map[string]any{"content": []any{map[string]any{"type": "text", "text": result}}}, "error": nil}
	update := func(fields map[string]any) map[string]any {
		u := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1"}
		for k, v := range fields {
			u[k] = v
		}
		return u
	}
	for name, updates := range map[string][]map[string]any{
		"claude": {
			{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "other", "title": "mcp__cloudfield__cloudfield_present", "status": "pending", "rawInput": map[string]any{}, "_meta": claudeMeta},
			update(map[string]any{"rawInput": input, "_meta": claudeMeta}),
			update(map[string]any{"status": "completed", "_meta": claudeMeta,
				"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": result}}}}),
		},
		"codex": {
			{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "execute", "title": "cloudfield: cloudfield_present", "status": "in_progress", "rawInput": codexInput},
			update(map[string]any{"title": "cloudfield: cloudfield_present", "status": "completed", "rawInput": codexInput, "rawOutput": codexOutput}),
		},
		"codex, title first": {
			{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "execute", "title": "cloudfield: cloudfield_present", "status": "in_progress"},
			update(map[string]any{"rawInput": codexInput}),
			update(map[string]any{"status": "completed", "rawInput": codexInput, "rawOutput": codexOutput}),
		},
		"codex, input first": {
			{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "execute", "status": "in_progress", "rawInput": codexInput},
			update(map[string]any{"status": "completed", "rawOutput": codexOutput}),
		},
	} {
		t.Run(name, func(t *testing.T) {
			items := projectCall(t, updates...)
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
// ends in cloudfield_present keeps its input, output and content.
func TestOnlyThePresentToolLosesItsText(t *testing.T) {
	for name, meta := range map[string]map[string]any{
		"claude": {"claudeCode": map[string]any{"toolName": "Bash"}},
		"codex":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			items := projectCall(t,
				map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "execute", "title": "rg cloudfield_present", "status": "pending",
					"rawInput": map[string]any{"command": "rg cloudfield_present"}, "_meta": meta},
				map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "rawOutput": "internal/ops/present.go",
					"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "internal/ops/present.go"}}}, "_meta": meta})
			last := items[len(items)-1].ToolCall
			if last == nil || string(last.RawInput) != `{"command":"rg cloudfield_present"}` || string(last.RawOutput) != `"internal/ops/present.go"` || len(last.Content) != 1 {
				t.Fatalf("last item = %+v; want the call with its input, output and content", last)
			}
		})
	}
}

// TestFailedPresentCallKeepsItsError: a failed cloudfield_present call, or one
// whose request was refused, keeps the error it got, unless the error
// quotes the words or the reason, as both adapters report the call.
func TestFailedPresentCallKeepsItsError(t *testing.T) {
	const words, reason = "words-marker-7f3a", "reason-marker-9c2e"
	input := map[string]any{"v": 1, "kind": "rule", "key": "k1", "subject": map[string]any{"workspace": "ws-shop"}, "reason": reason, "body": map[string]any{"words": words}}
	refused := func(why string) string {
		return `{"request":{"request_id":"pr-1","state":"refused","reason":"` + why + `"},"write":"done"}`
	}
	meta := map[string]any{"claudeCode": map[string]any{"toolName": "mcp__cloudfield__cloudfield_present"}}
	shapes := map[string]func(status, said string) []map[string]any{
		"claude": func(status, said string) []map[string]any {
			if status == "completed" {
				return []map[string]any{{"status": status, "_meta": meta, "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": said}}}}}
			}
			return []map[string]any{{"status": status, "rawOutput": said, "_meta": meta,
				"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "```\n" + said + "\n```"}}}}}
		},
		"codex": func(status, said string) []map[string]any {
			out := map[string]any{"result": map[string]any{"content": []any{map[string]any{"type": "text", "text": said}}}, "error": nil}
			if status == "failed" {
				out = map[string]any{"result": nil, "error": map[string]any{"message": said}}
			}
			return []map[string]any{{"title": "cloudfield: cloudfield_present", "status": status, "rawOutput": out,
				"rawInput": map[string]any{"server": "cloudfield", "tool": "cloudfield_present", "arguments": input}}}
		},
	}
	for shape, end := range shapes {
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
			t.Run(shape+", "+name, func(t *testing.T) {
				open := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "other", "title": "mcp__cloudfield__cloudfield_present", "status": "pending", "rawInput": input, "_meta": meta}
				if shape == "codex" {
					open = map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-1", "kind": "execute", "title": "cloudfield: cloudfield_present", "status": "in_progress",
						"rawInput": map[string]any{"server": "cloudfield", "tool": "cloudfield_present", "arguments": input}}
				}
				updates := []map[string]any{open}
				for _, u := range end(tc.status, tc.said) {
					u["sessionUpdate"], u["toolCallId"] = "tool_call_update", "call-1"
					updates = append(updates, u)
				}
				items := projectCall(t, updates...)
				stored, _ := json.Marshal(items)
				if strings.Contains(string(stored), words) || strings.Contains(string(stored), reason) {
					t.Fatalf("the item log holds the words or the reason: %s", stored)
				}
				last := items[len(items)-1].ToolCall
				if kept := last.RawOutput != nil || len(last.Content) > 0; kept != tc.kept || last.Status != tc.status ||
					kept && !strings.Contains(string(stored), strings.SplitN(tc.said, `"`, 2)[0]) {
					t.Fatalf("last item = %s; want the error kept = %v", stored, tc.kept)
				}
			})
		}
	}
}
