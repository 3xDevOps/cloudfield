package mcpbridge

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
)

// todaysTools are the assistant's tools before assistant-access, which the
// bridge lists while the option is off.
var todaysTools = []string{
	"cloudfield_activity_summary", "cloudfield_answer", "cloudfield_changes", "cloudfield_decide_approval", "cloudfield_discard_checkout", "cloudfield_docs",
	"cloudfield_environment_status", "cloudfield_forget", "cloudfield_get_session", "cloudfield_get_workspace", "cloudfield_handoff_session",
	"cloudfield_launch_options", "cloudfield_launch_session", "cloudfield_list_sessions", "cloudfield_list_workspaces", "cloudfield_memory_add",
	"cloudfield_memory_pin", "cloudfield_memory_search", "cloudfield_message_session", "cloudfield_my_preferences", "cloudfield_needs_attention",
	"cloudfield_overlaps", "cloudfield_pause_session", "cloudfield_pr_create", "cloudfield_pr_merge", "cloudfield_pr_status", "cloudfield_remember",
	"cloudfield_resume_session", "cloudfield_save_environment", "cloudfield_save_launch_defaults", "cloudfield_session_changes",
	"cloudfield_session_history", "cloudfield_session_lifecycle", "cloudfield_stop_session", "cloudfield_switch_session_mode", "cloudfield_unwatch",
	"cloudfield_usage", "cloudfield_view_context", "cloudfield_watch", "cloudfield_watches",
}

// TestBridgeListsTodaysToolsWhileAccessIsOff: without the server's
// assistant-access variable, the bridge lists exactly today's tools.
func TestBridgeListsTodaysToolsWhileAccessIsOff(t *testing.T) {
	for _, value := range []string{"", "0"} {
		t.Setenv(coordtransport.AssistantAccessEnv, value)
		res, err := assistantSession(t, &rpcServer{}, nil).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(res.Tools))
		for i, tool := range res.Tools {
			names[i] = tool.Name
		}
		slices.Sort(names)
		if !slices.Equal(names, todaysTools) {
			t.Fatalf("%s=%q lists %d tools %q, want today's %d", coordtransport.AssistantAccessEnv, value, len(names), names, len(todaysTools))
		}
	}
}
