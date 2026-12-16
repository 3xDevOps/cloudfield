package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestDailyDriveToolBytes: aether_session_drive's entry on the
// assistant's tool list, measured as TestConnectorToolList measures it.
func TestDailyDriveToolBytes(t *testing.T) {
	n := dailyToolBytes(t, "aether_session_drive")
	t.Logf("aether_session_drive: %d bytes", n)
	if n > 800 {
		t.Errorf("aether_session_drive is %d bytes, want at most 800", n)
	}
}

// TestDriveActionsCallTheirMethod: each action of aether_session_drive
// calls daily.drive with its fields, and only it.
func TestDriveActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		params string
	}{
		{map[string]any{"action": "terminal_start", "run_id": "run-1", "cols": 120, "rows": 40}, `{"action":"terminal_start","run_id":"run-1","cols":120,"rows":40}`},
		{map[string]any{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "resize", "cols": 100, "rows": 30}}},
			`{"action":"terminal_steps","run_id":"run-1","terminal_id":"tab-1","steps":[{"kind":"resize","cols":100,"rows":30}]}`},
		{map[string]any{"action": "terminal_stop", "run_id": "run-1", "terminal_id": "tab-1"}, `{"action":"terminal_stop","run_id":"run-1","terminal_id":"tab-1"}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyDrive] = returns(protocol.DailyDriveResult{Done: 1, Total: 1})
		run(t, sessionControlTools(t, f), "aether_session_drive", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != protocol.MethodDailyDrive || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only daily.drive %s", tc.args, f.calls, tc.params)
		}
	}
}

// TestDriveToolOffersNoTyping: aether_session_drive takes no command and no
// step that types, and calls nothing for one.
func TestDriveToolOffersNoTyping(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "terminal_start", "run_id": "run-1", "command": []any{"make"}},
		{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "text", "text": "ls\n"}}},
		{"action": "terminal_steps", "run_id": "run-1", "terminal_id": "tab-1", "steps": []any{map[string]any{"kind": "key"}}},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyDrive] = returns(protocol.DailyDriveResult{})
		if _, _, failed := try(t, sessionControlTools(t, f), "aether_session_drive", args); !failed || len(f.calls) != 0 {
			t.Errorf("%v failed %v and called %+v, want refused before any call", args, failed, f.calls)
		}
	}
	tools := assistantTools(t, true, true)
	i := slices.IndexFunc(tools, func(tool *mcp.Tool) bool { return tool.Name == "aether_session_drive" })
	if i < 0 {
		t.Fatal("aether_session_drive is not on the assistant's tool list")
	}
	schema := jsonOf(t, tools[i].InputSchema)
	for _, word := range []string{`"command"`, `"text"`, `"paste"`, `"key"`} {
		if strings.Contains(schema, word) {
			t.Errorf("aether_session_drive's schema offers %s: %s", word, schema)
		}
	}
}
