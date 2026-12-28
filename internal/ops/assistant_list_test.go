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
	"cloudfield_activity_summary", "cloudfield_answer", "cloudfield_changes", "cloudfield_decide_approval",
	"cloudfield_discard_checkout", "cloudfield_docs", "cloudfield_environment_status", "cloudfield_forget",
	"cloudfield_get_session", "cloudfield_get_workspace", "cloudfield_handoff_session", "cloudfield_launch_options",
	"cloudfield_launch_session", "cloudfield_list_sessions", "cloudfield_list_workspaces", "cloudfield_memory_add",
	"cloudfield_memory_pin", "cloudfield_memory_search", "cloudfield_message_session", "cloudfield_my_preferences",
	"cloudfield_needs_attention", "cloudfield_overlaps", "cloudfield_pause_session", "cloudfield_pr_create",
	"cloudfield_pr_merge", "cloudfield_pr_status", "cloudfield_remember", "cloudfield_resume_session",
	"cloudfield_save_environment", "cloudfield_save_launch_defaults", "cloudfield_session_changes",
	"cloudfield_session_history", "cloudfield_session_lifecycle", "cloudfield_stop_session",
	"cloudfield_switch_session_mode", "cloudfield_unwatch", "cloudfield_usage", "cloudfield_view_context",
	"cloudfield_watch", "cloudfield_watches",
}
