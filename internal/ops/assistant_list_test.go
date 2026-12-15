package ops

import (
	"slices"
	"testing"
)

// TestAssistantToolListStaysInBudget holds the assistant's tools/list to a
// budget: with assistant-access on, at most 51 tools, whose names,
// descriptions and compact input schemas total at most 29000 bytes and 2500
// per tool; with it off, exactly the tools the assistant had before the
// option. A release that needs more raises the budget in its own diff.
func TestAssistantToolListStaysInBudget(t *testing.T) {
	for _, access := range []bool{false, true} {
		res, err := assistantSessionWith(t, newFake(t).call, access).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		sum, largest := 0, ""
		sizes := map[string]int{}
		var names []string
		for _, tool := range res.Tools {
			names = append(names, tool.Name)
			sizes[tool.Name] = len(tool.Name) + len(tool.Description) + len(jsonOf(t, tool.InputSchema))
			sum += sizes[tool.Name]
			if sizes[tool.Name] > sizes[largest] {
				largest = tool.Name
			}
		}
		t.Logf("access %v: %d tools, %d bytes as JSON; names, descriptions and schemas %d bytes, largest %s at %d",
			access, len(res.Tools), len(jsonOf(t, res.Tools)), sum, largest, sizes[largest])
		if !access {
			slices.Sort(names)
			if !slices.Equal(names, toolsBeforeAccess) {
				t.Errorf("with access off the tools are %v, want %v", names, toolsBeforeAccess)
			}
			continue
		}
		for name, size := range sizes {
			if size > 2500 {
				t.Errorf("%s is %d bytes, want at most 2500", name, size)
			}
		}
		if len(res.Tools) > 51 || sum > 29000 {
			t.Errorf("tools/list has %d tools in %d bytes, want at most 51 in 29000", len(res.Tools), sum)
		}
	}
}

var toolsBeforeAccess = []string{
	"aether_activity_summary", "aether_answer", "aether_changes", "aether_decide_approval",
	"aether_discard_checkout", "aether_docs", "aether_environment_status", "aether_forget",
	"aether_get_session", "aether_get_workspace", "aether_handoff_session", "aether_launch_options",
	"aether_launch_session", "aether_list_sessions", "aether_list_workspaces", "aether_memory_add",
	"aether_memory_pin", "aether_memory_search", "aether_message_session", "aether_my_preferences",
	"aether_needs_attention", "aether_overlaps", "aether_pause_session", "aether_pr_create",
	"aether_pr_merge", "aether_pr_status", "aether_remember", "aether_resume_session",
	"aether_save_environment", "aether_save_launch_defaults", "aether_session_changes",
	"aether_session_history", "aether_session_lifecycle", "aether_stop_session",
	"aether_switch_session_mode", "aether_unwatch", "aether_usage", "aether_view_context",
	"aether_watch", "aether_watches",
}
