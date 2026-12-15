package mcpbridge

import (
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
)

// todaysTools are the assistant's tools before assistant-access, which the
// bridge lists while the option is off.
var todaysTools = []string{
	"aether_activity_summary", "aether_answer", "aether_changes", "aether_decide_approval", "aether_discard_checkout", "aether_docs",
	"aether_environment_status", "aether_forget", "aether_get_session", "aether_get_workspace", "aether_handoff_session",
	"aether_launch_options", "aether_launch_session", "aether_list_sessions", "aether_list_workspaces", "aether_memory_add",
	"aether_memory_pin", "aether_memory_search", "aether_message_session", "aether_my_preferences", "aether_needs_attention",
	"aether_overlaps", "aether_pause_session", "aether_pr_create", "aether_pr_merge", "aether_pr_status", "aether_remember",
	"aether_resume_session", "aether_save_environment", "aether_save_launch_defaults", "aether_session_changes",
	"aether_session_history", "aether_session_lifecycle", "aether_stop_session", "aether_switch_session_mode", "aether_unwatch",
	"aether_usage", "aether_view_context", "aether_watch", "aether_watches",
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
