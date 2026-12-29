package mcpbridge

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// An explicit expires_in_minutes outside 1 to 1440 is refused before any
// call; an omitted one proposes a rule that does not expire.
func TestKnowledgeProposeChecksExpiry(t *testing.T) {
	t.Setenv(coordtransport.RoleCardEnv, "")
	var mu sync.Mutex
	var proposed []protocol.KnowledgeWriteParams
	fake := newFakeCoord(t, func(req protocol.Request) protocol.Response {
		var result any = protocol.CoordStatusResult{RunID: "run-self"}
		if req.Method == protocol.MethodKnowledgePropose {
			var p protocol.KnowledgeWriteParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				t.Error(err)
			}
			mu.Lock()
			proposed = append(proposed, p)
			mu.Unlock()
			result = protocol.KnowledgeItemResult{Item: protocol.KnowledgeItem{ID: "kn-x", State: "proposed"}}
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return protocol.Response{Result: raw}
	})
	cs := session(t, fake.path, nil)
	propose := func(args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: toolKnowledgePropose, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, minutes := range []int{0, -5, 1441} {
		if code := errorCode(t, propose(map[string]any{"text": "Hold merges", "expires_in_minutes": minutes})); code != protocol.CodeInvalidParams {
			t.Errorf("expires_in_minutes %d refused with code %d; want %d", minutes, code, protocol.CodeInvalidParams)
		}
	}
	if res := propose(map[string]any{"text": "Batch commits"}); res.IsError {
		t.Fatalf("a proposal without expiry = %+v", res)
	}
	if res := propose(map[string]any{"text": "Hold merges", "expires_in_minutes": 60}); res.IsError {
		t.Fatalf("a directive for 60 minutes = %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(proposed) != 2 || proposed[0].Directive || proposed[0].ExpiresAt != nil || !proposed[1].Directive || proposed[1].ExpiresAt == nil {
		t.Fatalf("knowledge.propose calls = %+v; want a rule, then a directive with an expiry", proposed)
	}
}
