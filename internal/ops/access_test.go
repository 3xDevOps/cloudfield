package ops

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestAccessOpsAreListedOnlyWithAccess: an op behind assistant-access is
// on the assistant's list only while the option is on.
func TestAccessOpsAreListedOnlyWithAccess(t *testing.T) {
	read := Ops[0]
	read.Name = "aether_test_read"
	saved := Ops
	Ops = append(slices.Clone(saved), read.offer(TierRead).behindAccess())
	t.Cleanup(func() { Ops = saved })
	for _, access := range []bool{false, true} {
		srv := mcp.NewServer(&mcp.Implementation{Name: "aether", Version: "v0"}, nil)
		RegisterAssistant(srv, func(context.Context, string, any, any) error { return nil }, access)
		st, ct := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(t.Context(), st, nil); err != nil {
			t.Fatal(err)
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := cs.ListTools(t.Context(), nil)
		_ = cs.Close()
		if err != nil {
			t.Fatal(err)
		}
		listed := slices.ContainsFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == read.Name })
		if listed != access {
			t.Fatalf("with access %v, %s listed = %v", access, read.Name, listed)
		}
	}
}

// TestNewOpsHaveNoConnectorScope: no connector reaches an op behind
// assistant-access, but for the two connectors already had, which keep
// their scopes.
func TestNewOpsHaveNoConnectorScope(t *testing.T) {
	kept := []string{"aether_read_request", "aether_mark_reviewed"}
	for _, o := range Ops {
		if o.Access && o.Scope != "" && !slices.Contains(kept, o.Name) {
			t.Errorf("%s is behind assistant-access and has connector scope %q", o.Name, o.Scope)
		}
	}
}
