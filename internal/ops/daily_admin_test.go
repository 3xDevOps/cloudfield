package ops

import (
	"encoding/json"
	"testing"
)

func TestWorkspaceAdminActionsCallTheirMethod(t *testing.T) {
	params := json.RawMessage(`{"workspace_id":"ws-1","name":"nightly"}`)
	for action, method := range adminActions {
		f := newFake(t)
		f.answers[method] = returns(map[string]any{})
		if _, _, err := workspaceAdmin(t.Context(), calls{read: f.call, act: f.call}, workspaceAdminInput{Action: action, Params: params}); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if len(f.calls) != 1 || f.calls[0].method != method || f.calls[0].params != string(params) {
			t.Errorf("%s calls = %+v, want %s with its params", action, f.calls, method)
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
