package ops

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailyEnvironmentToolBytes: cloudfield_environment's entry on the
// assistant's tool list, measured as TestConnectorToolList measures it.
func TestDailyEnvironmentToolBytes(t *testing.T) {
	n := dailyToolBytes(t, "cloudfield_environment")
	t.Logf("cloudfield_environment: %d bytes", n)
	if n > 1200 {
		t.Errorf("cloudfield_environment is %d bytes, want at most 1200", n)
	}
}

// TestEnvironmentActionsCallTheirMethod: each action of the registered
// cloudfield_environment tool calls daily.environment with its fields, and
// only it.
func TestEnvironmentActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		params string
	}{
		{map[string]any{"action": "stop"}, `{"action":"stop"}`},
		{map[string]any{"action": "reset"}, `{"action":"reset"}`},
		{map[string]any{"action": "draft_recipe"}, `{"action":"draft_recipe"}`},
		{map[string]any{"action": "agent_install", "agent": "codex", "enhanced": true}, `{"action":"agent_install","agent":"codex","enhanced":true}`},
		{map[string]any{"action": "agent_remove", "agent": "codex"}, `{"action":"agent_remove","agent":"codex"}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyEnvironment] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "cloudfield_environment", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != protocol.MethodDailyEnvironment || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only daily.environment %s", tc.args, f.calls, tc.params)
		}
	}
}

// TestEnvironmentToolWritesNoAgentHomeFiles: cloudfield_environment offers no
// action that writes an agent's config files, config snapshots or
// definitions, and calls nothing for one.
func TestEnvironmentToolWritesNoAgentHomeFiles(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "config_write", "agent": "claude"},
		{"action": "profile_push", "agent": "claude"},
		{"action": "profile_rollback", "agent": "claude"},
		{"action": "agent_register"},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyEnvironment] = returns(struct{}{})
		if _, _, failed := try(t, sessionControlTools(t, f), "cloudfield_environment", args); !failed || len(f.calls) != 0 {
			t.Errorf("%v failed %v and called %+v, want refused before any call", args, failed, f.calls)
		}
	}
}
