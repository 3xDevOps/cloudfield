package ops

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func presentTool(t *testing.T, cs *mcp.ClientSession) *mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name == "cloudfield_present" {
			return tool
		}
	}
	return nil
}

func TestPresentNotOfferedToConnectors(t *testing.T) {
	if tool := presentTool(t, connectorSession(t, newFake(t), ScopeRead, ScopeWrite, ScopeControl)); tool != nil {
		t.Fatal("a connector lists cloudfield_present")
	}
	if tool := presentTool(t, assistantSession(t, newFake(t).call, SwitchMemory)); tool == nil {
		t.Fatal("the Assistant does not list cloudfield_present with -assistant-memory on")
	}
}

func TestPresentOffKeepsToday(t *testing.T) {
	if tool := presentTool(t, assistantSession(t, newFake(t).call)); tool != nil {
		t.Fatal("the Assistant lists cloudfield_present with -assistant-memory off")
	}
}

// The M1 tool offers only the rule kind, in the text and schema the
// tool-list budget was measured on.
func TestPresentOffersOnlyRule(t *testing.T) {
	tool := presentTool(t, assistantSession(t, newFake(t).call, SwitchMemory))
	const description = "Reversible tier, runs immediately. Show the member a screen. v=1, kind rule: save a rule the member just said. " +
		"body {words: their exact words, predicate?: {capability, repo, branch, path_glob[]}, scope: {workspace?, session_tree?}, " +
		"until?: {at} or {event}, reason?: {quote} or {summary}}. With a predicate the server enforces it; without, you apply it. " +
		"New key per request. Refusals name the field."
	const schema = `{"properties":{"body":{"type":"object"},"key":{"type":"string"},"kind":{"enum":["rule"],"type":"string"},` +
		`"reason":{"type":"string"},"subject":{"properties":{"run":{"type":"string"},"workspace":{"type":"string"}},` +
		`"required":["workspace"],"type":"object"},"v":{"type":"integer"}},"required":["v","kind","key","subject","reason","body"],"type":"object"}`
	if tool.Description != description {
		t.Errorf("description:\n%s\nwant\n%s", tool.Description, description)
	}
	if got := jsonOf(t, tool.InputSchema); got != schema {
		t.Errorf("schema:\n%s\nwant\n%s", got, schema)
	}
	size := len(tool.Name) + len(tool.Description) + len(jsonOf(t, tool.InputSchema))
	t.Logf("cloudfield_present: name %d, description %d, schema %d, total %d bytes", len(tool.Name), len(tool.Description), len(jsonOf(t, tool.InputSchema)), size)
	if size > 762 {
		t.Errorf("cloudfield_present is %d bytes, want at most 762", size)
	}
}
