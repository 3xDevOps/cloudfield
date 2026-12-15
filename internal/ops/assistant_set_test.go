package ops

import (
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestAssistantSetOffersOnlyItsMethods(t *testing.T) {
	f := newFake(t)
	methods := []string{protocol.MethodMemorySearch, protocol.MethodMemoryShow}
	srv := mcp.NewServer(&mcp.Implementation{Name: "aether", Version: "v0"}, nil)
	RegisterAssistantSet(srv, f.call, methods, false)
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
	var got, want []string
	for _, tool := range res.Tools {
		got = append(got, tool.Name)
	}
	for _, o := range Ops {
		if o.Tier != TierNone && !slices.ContainsFunc(o.Methods, func(m string) bool { return !slices.Contains(methods, m) }) {
			want = append(want, o.Name)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want the ops that call only %v: %v", got, methods, want)
	}
}
