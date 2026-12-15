package ops

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestDailyEnvironmentToolBytes: aether_environment's entry on the
// assistant's tool list, measured as TestConnectorToolList measures it.
func TestDailyEnvironmentToolBytes(t *testing.T) {
	n := dailyToolBytes(t, "aether_environment")
	t.Logf("aether_environment: %d bytes", n)
	if n > 1200 {
		t.Errorf("aether_environment is %d bytes, want at most 1200", n)
	}
}

// TestEnvironmentActionsCallTheirMethod: each action of the registered
// aether_environment tool calls daily.environment with its fields, and
// only it.
func TestEnvironmentActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		params string
	}{
		{map[string]any{"action": "stop"}, `{"action":"stop"}`},
		{map[string]any{"action": "reset"}, `{"action":"reset"}`},
		{map[string]any{"action": "draft_recipe"}, `{"action":"draft_recipe"}`},
		{map[string]any{"action": "config_write", "agent": "claude", "path": "settings.json", "edits": []any{map[string]any{"old": "opus", "new": "sonnet"}}},
			`{"action":"config_write","agent":"claude","path":"settings.json","edits":[{"old":"opus","new":"sonnet"}]}`},
		{map[string]any{"action": "config_write", "agent": "claude", "path": "commands/review.md", "content": "# review\n"},
			`{"action":"config_write","agent":"claude","path":"commands/review.md","content":"# review\n"}`},
		{map[string]any{"action": "profile_push", "agent": "claude", "files": []any{map[string]any{"path": "settings.json", "content": "{}\n"}}},
			`{"action":"profile_push","agent":"claude","files":[{"path":"settings.json","content":"{}\n"}]}`},
		{map[string]any{"action": "profile_rollback", "agent": "claude", "snapshot_id": "snap-1"}, `{"action":"profile_rollback","agent":"claude","snapshot_id":"snap-1"}`},
		{map[string]any{"action": "agent_install", "agent": "codex", "enhanced": true}, `{"action":"agent_install","agent":"codex","enhanced":true}`},
		{map[string]any{"action": "agent_remove", "agent": "codex"}, `{"action":"agent_remove","agent":"codex"}`},
		{map[string]any{"action": "agent_register", "definition": map[string]any{"name": "mine", "executable": "mine", "tui_args": []any{"mine"}, "headless_args": []any{"mine", "-p"}}},
			`{"action":"agent_register","definition":{"name":"mine","executable":"mine","tui_args":["mine"],"headless_args":["mine","-p"]}}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyEnvironment] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "aether_environment", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != protocol.MethodDailyEnvironment || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only daily.environment %s", tc.args, f.calls, tc.params)
		}
	}
}
