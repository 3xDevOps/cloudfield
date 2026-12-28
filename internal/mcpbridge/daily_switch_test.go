package mcpbridge

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
)

// TestBridgeListsR1ToolsWhileActionsAreOff: with the server's
// assistant-access variable and without its assistant-actions one, the
// bridge lists every tool behind assistant-access and none behind
// assistant-actions; with both, it lists those too.
func TestBridgeListsR1ToolsWhileActionsAreOff(t *testing.T) {
	daily := ops.Ops[0]
	daily.Name, daily.Tier, daily.Access, daily.Daily = "cloudfield_test_daily", ops.TierConfirmed, true, true
	saved := ops.Ops
	ops.Ops = append(slices.Clone(saved), daily)
	t.Cleanup(func() { ops.Ops = saved })
	var want, all []string
	for _, o := range ops.Ops {
		if o.Tier == ops.TierNone || o.Switch != "" {
			continue
		}
		all = append(all, o.Name)
		if !o.Daily {
			want = append(want, o.Name)
		}
	}
	slices.Sort(want)
	slices.Sort(all)
	t.Setenv(coordtransport.AssistantAccessEnv, "1")
	for _, value := range []string{"", "0", "1"} {
		t.Setenv(coordtransport.AssistantActionsEnv, value)
		res, err := assistantSession(t, &rpcServer{}, nil).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(res.Tools))
		for i, tool := range res.Tools {
			names[i] = tool.Name
		}
		slices.Sort(names)
		expect := want
		if value == "1" {
			expect = all
		}
		if !slices.Equal(names, expect) {
			t.Fatalf("%s=%q lists %q, want %q", coordtransport.AssistantActionsEnv, value, names, expect)
		}
	}
}
