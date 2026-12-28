package ops

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// dailyToolBudget is what range 1 of the daily actions may add to the
// assistant's tool list: names, descriptions and compact input schemas,
// measured as TestConnectorToolList measures them.
const dailyToolBudget = 6500

func assistantTools(t *testing.T, access, actions bool) []*mcp.Tool {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	RegisterAssistant(srv, func(context.Context, string, any, any) error { return nil }, access, actions, func(string) bool { return false })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Tools
}

// TestDailyOpsAreListedOnlyWithActions: an op behind assistant-actions is
// on the assistant's list only while both options are on.
func TestDailyOpsAreListedOnlyWithActions(t *testing.T) {
	daily := Ops[0]
	daily.Name, daily.Daily = "cloudfield_test_daily", true
	saved := Ops
	Ops = append(slices.Clone(saved), daily.offer(TierConfirmed).behindAccess())
	t.Cleanup(func() { Ops = saved })
	for _, c := range []struct{ access, actions, want bool }{{false, false, false}, {true, false, false}, {false, true, false}, {true, true, true}} {
		listed := slices.ContainsFunc(assistantTools(t, c.access, c.actions), func(tool *mcp.Tool) bool { return tool.Name == daily.Name })
		if listed != c.want {
			t.Fatalf("with access %v and actions %v, %s listed = %v", c.access, c.actions, daily.Name, listed)
		}
	}
}

// TestDailyOpsHaveNoConnectorScope: no connector reaches an op behind
// assistant-actions, and each is behind assistant-access too.
func TestDailyOpsHaveNoConnectorScope(t *testing.T) {
	for _, o := range Ops {
		if o.Daily && (o.Scope != "" || !o.Access) {
			t.Errorf("%s is behind assistant-actions with connector scope %q, access %v", o.Name, o.Scope, o.Access)
		}
	}
}

// TestDailyToolsFitTheirBudget: the tools assistant-actions adds total at
// most dailyToolBudget bytes.
func TestDailyToolsFitTheirBudget(t *testing.T) {
	size := func(tools []*mcp.Tool) int {
		sum := 0
		for _, tool := range tools {
			sum += len(tool.Name) + len(tool.Description) + len(jsonOf(t, tool.InputSchema))
		}
		return sum
	}
	added := size(assistantTools(t, true, true)) - size(assistantTools(t, true, false))
	t.Logf("assistant-actions adds %d bytes to the assistant's tool list", added)
	if added > dailyToolBudget {
		t.Fatalf("assistant-actions adds %d bytes, want at most %d", added, dailyToolBudget)
	}
}

// TestOnlyDailyToolsTakeTheCardFrame: the short card frame describes the
// tools behind assistant-actions and no other confirmed tool.
func TestOnlyDailyToolsTakeTheCardFrame(t *testing.T) {
	const frame = "Waits for the member's card approval; fails if declined or unanswered. "
	for _, o := range Ops {
		if o.Tier != TierConfirmed {
			continue
		}
		if got := strings.HasPrefix(o.description(Assistant), frame); got != o.Daily {
			t.Errorf("%s (daily %v) takes the card frame: %v", o.Name, o.Daily, got)
		}
		if strings.Contains(o.description(Connector), frame) {
			t.Errorf("%s shows the card frame to a connector", o.Name)
		}
	}
}
