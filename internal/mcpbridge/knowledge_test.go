package mcpbridge

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// The knowledge tools answer a call but stay out of tools/list, which
// keeps the two memory tools.
func TestKnowledgeToolsAreUnlisted(t *testing.T) {
	t.Setenv(coordtransport.RoleCardEnv, "")
	fake := newFakeCoord(t, func(req protocol.Request) protocol.Response {
		var result any = protocol.CoordStatusResult{RunID: "run-self"}
		if req.Method == protocol.MethodKnowledgeSearch {
			result = protocol.KnowledgeListResult{Items: []protocol.KnowledgeItem{{ID: "kn-hold", Type: "rule"}}}
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return protocol.Response{Result: raw}
	})
	cs := session(t, fake.path, nil)
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	for _, name := range unlistedTools {
		if slices.Contains(names, name) {
			t.Errorf("tools/list names %s; want it unlisted", name)
		}
	}
	for _, name := range []string{toolMemorySearch, toolMemoryAdd} {
		if !slices.Contains(names, name) {
			t.Errorf("tools/list lacks %s", name)
		}
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: toolKnowledgeSearch, Arguments: map[string]any{"query": "hold"}})
	if err != nil || res.IsError {
		t.Fatalf("calling the unlisted %s = %+v, %v", toolKnowledgeSearch, res, err)
	}
}
