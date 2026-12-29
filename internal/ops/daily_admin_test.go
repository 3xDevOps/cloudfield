package ops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestWorkspaceAdminActionsCallTheirMethod: each action of the registered
// cloudfield_workspace_admin tool takes its params as an object and calls its
// method with them, and only it.
func TestWorkspaceAdminActionsCallTheirMethod(t *testing.T) {
	params := map[string]any{"workspace_id": "ws-1", "name": "nightly"}
	want, _ := json.Marshal(params)
	for _, a := range adminActions {
		f := newFake(t)
		f.answers[a[1]] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "cloudfield_workspace_admin", map[string]any{"action": a[0], "params": params})
		if len(f.calls) != 1 || f.calls[0].method != a[1] || f.calls[0].params != string(want) {
			t.Errorf("%s called %+v, want only %s %s", a[0], f.calls, a[1], want)
		}
	}
	if len(adminActions) != 30 {
		t.Errorf("cloudfield_workspace_admin has %d actions, want 30", len(adminActions))
	}
}

// TestWorkspaceAdminReportsAFailureAfterItsWrite: an action whose reply
// says part of it failed reports that failure, not that it was done.
func TestWorkspaceAdminReportsAFailureAfterItsWrite(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodWorkspaceImport] = returns(map[string]any{"created": true, "workspace": map[string]any{"id": "ws-2"}, "error": "mirror: the source refused the fetch"})
	text, _, failed := try(t, sessionControlTools(t, f), "cloudfield_workspace_admin", map[string]any{"action": "workspace_import", "params": map[string]any{"name": "web"}})
	if !failed || !strings.Contains(text, "did not finish: mirror: the source refused the fetch") || !strings.Contains(text, "ws-2") {
		t.Fatalf("text = %q, failed %v; want a failed call naming the failure and what was made", text, failed)
	}
}

// TestWorkspaceAdminToolBytes measures cloudfield_workspace_admin as the
// tool list counts it.
func TestWorkspaceAdminToolBytes(t *testing.T) {
	n := dailyToolBytes(t, "cloudfield_workspace_admin")
	t.Logf("cloudfield_workspace_admin: %d bytes", n)
	if n > 1225 {
		t.Errorf("cloudfield_workspace_admin is %d bytes, want at most 1225", n)
	}
}
