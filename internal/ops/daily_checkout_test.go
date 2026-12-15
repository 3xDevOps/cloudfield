package ops

import (
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// dailyToolBytes is the size of the assistant's tool name, as
// TestConnectorToolList counts it: name, description and compact input
// schema.
func dailyToolBytes(t *testing.T, name string) int {
	t.Helper()
	i := slices.IndexFunc(Ops, func(o Op) bool { return o.Name == name })
	if i < 0 {
		t.Fatalf("no op %s", name)
	}
	o := Ops[i]
	srv := mcp.NewServer(&mcp.Implementation{Name: "aether", Version: "v0"}, nil)
	o.add(srv, &mcp.Tool{Name: o.Name, Title: o.Title, Description: o.description(Assistant)}, calls{surface: Assistant}, o)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(res.Tools) != 1 {
		t.Fatalf("tools/list = %+v, %v", res, err)
	}
	tool := res.Tools[0]
	return len(tool.Name) + len(tool.Description) + len(jsonOf(t, tool.InputSchema))
}

func TestCheckoutChangeToolFitsItsBudget(t *testing.T) {
	n := dailyToolBytes(t, "aether_checkout_change")
	t.Logf("aether_checkout_change: %d bytes", n)
	if n > 900 {
		t.Errorf("aether_checkout_change is %d bytes, want at most 900", n)
	}
}
