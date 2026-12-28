package ops

import (
	"slices"
	"testing"
)

// With -assistant-screens the Assistant is offered one cloudfield_present with
// every kind the server takes, in the text and schema pinned here, and with
// the four memory tools it fits the 3,000 bytes M has.
func TestAssistantScreensToolBytes(t *testing.T) {
	cs := assistantSession(t, newFake(t).call, SwitchMemory, SwitchScreens)
	tool := presentTool(t, cs)
	const description = "Reversible tier, runs immediately. Show the member a screen. v=1. body by kind: recommend {question, version, option|\"none\"}; " +
		"order {items: [{question, version, line}]} max 8; open {target: {kind: session|pr|page|question, run, view, page, question}, label}; " +
		"rule {words: the member's exact words, predicate?: {capability, repo, branch, path_glob[]}, scope: {workspace?, session_tree?}, until?, reason?}: " +
		"with a predicate the server enforces it. New key per request. Refusals name the limit."
	const schema = `{"properties":{"body":{"type":"object"},"key":{"type":"string"},"kind":{"enum":["recommend","order","rule","open"],"type":"string"},` +
		`"reason":{"type":"string"},"subject":{"properties":{"run":{"type":"string"},"workspace":{"type":"string"}},` +
		`"required":["workspace"],"type":"object"},"v":{"type":"integer"}},"required":["v","kind","key","subject","reason","body"],"type":"object"}`
	if tool.Description != description {
		t.Errorf("description:\n%s\nwant\n%s", tool.Description, description)
	}
	if got := jsonOf(t, tool.InputSchema); got != schema {
		t.Errorf("schema:\n%s\nwant\n%s", got, schema)
	}
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	present, sum, listed := 0, 0, 0
	for _, other := range res.Tools {
		n := len(other.Name) + len(other.Description) + len(jsonOf(t, other.InputSchema))
		switch {
		case other.Name == "cloudfield_present":
			present, listed = n, listed+1
		case slices.Contains(myMemoryTools, other.Name):
			sum += n
		}
	}
	sum += present
	t.Logf("cloudfield_present: %d bytes; with the four memory tools: %d", present, sum)
	if listed != 1 || present != 882 || sum > 3000 {
		t.Errorf("cloudfield_present listed %d times, %d bytes, pinned at 882; with the memory tools %d, want at most 3000", listed, present, sum)
	}
}
