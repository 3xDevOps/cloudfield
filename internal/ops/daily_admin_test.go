package ops

import "testing"

// TestWorkspaceAdminActionsCallTheirMethod: each action of the registered
// aether_workspace_admin tool takes its params as an object and calls its
// method with them, and only it.
func TestWorkspaceAdminActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		method string
		params string
	}{
		{map[string]any{"action": "template_save", "params": map[string]any{"workspace_id": "ws-1", "name": "nightly", "task": "run the tests"}},
			"template.save", `{"name":"nightly","task":"run the tests","workspace_id":"ws-1"}`},
		{map[string]any{"action": "template_delete", "params": map[string]any{"workspace_id": "ws-1", "name": "nightly"}},
			"template.delete", `{"name":"nightly","workspace_id":"ws-1"}`},
		{map[string]any{"action": "schedule_save", "params": map[string]any{"workspace_id": "ws-1", "template": "nightly", "cron": "0 3 * * 1-5"}},
			"schedule.save", `{"cron":"0 3 * * 1-5","template":"nightly","workspace_id":"ws-1"}`},
		{map[string]any{"action": "schedule_delete", "params": map[string]any{"workspace_id": "ws-1", "template": "nightly"}},
			"schedule.delete", `{"template":"nightly","workspace_id":"ws-1"}`},
		{map[string]any{"action": "note_remove", "params": map[string]any{"workspace_id": "ws-1", "id": "note-1"}},
			"memory.rm", `{"id":"note-1","workspace_id":"ws-1"}`},
	} {
		f := newFake(t)
		f.answers[tc.method] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "aether_workspace_admin", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != tc.method || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only %s %s", tc.args, f.calls, tc.method, tc.params)
		}
	}
}

func TestWorkspaceAdminToolFitsItsBudget(t *testing.T) {
	n := dailyToolBytes(t, "aether_workspace_admin")
	t.Logf("aether_workspace_admin: %d bytes", n)
	if n > 750 {
		t.Errorf("aether_workspace_admin is %d bytes, want at most 750", n)
	}
}
