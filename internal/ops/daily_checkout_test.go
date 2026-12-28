package ops

import (
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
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
	n := dailyToolBytes(t, "cloudfield_checkout_change")
	t.Logf("cloudfield_checkout_change: %d bytes", n)
	if n > 900 {
		t.Errorf("cloudfield_checkout_change is %d bytes, want at most 900", n)
	}
}

// TestCheckoutChangeActionsCallTheirMethod: each action of the registered
// cloudfield_checkout_change tool calls daily.checkout.change with its fields,
// and only it.
func TestCheckoutChangeActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		answer any
		params string
	}{
		{map[string]any{"action": "write", "run_id": "run-1", "path": "a.txt", "edits": []any{map[string]any{"old": "two", "new": "2"}}},
			struct{}{}, `{"action":"write","run_id":"run-1","path":"a.txt","edits":[{"old":"two","new":"2"}]}`},
		{map[string]any{"action": "write", "run_id": "run-1", "path": "new.txt", "content": ""},
			struct{}{}, `{"action":"write","run_id":"run-1","path":"new.txt","content":""}`},
		{map[string]any{"action": "rename", "run_id": "run-1", "path": "a.txt", "to": "b.txt"},
			struct{}{}, `{"action":"rename","run_id":"run-1","path":"a.txt","to":"b.txt"}`},
		{map[string]any{"action": "remove", "run_id": "run-1", "paths": []any{"a.txt", "b.txt"}},
			struct{}{}, `{"action":"remove","run_id":"run-1","paths":["a.txt","b.txt"]}`},
		{map[string]any{"action": "commit", "run_id": "run-1", "paths": []any{"a.txt"}, "message": "fix the test"},
			map[string]any{"commit": map[string]any{"committed": true, "head": "abc"}}, `{"action":"commit","run_id":"run-1","paths":["a.txt"],"message":"fix the test"}`},
		{map[string]any{"action": "push", "run_id": "run-1", "remote": "origin", "repository": "https://example.com/r.git", "head_branch": "feature"},
			map[string]any{"push": map[string]any{"pushed": true, "head": "abc", "target": map[string]any{"head_branch": "feature"}}},
			`{"action":"push","run_id":"run-1","target":{"remote":"origin","repository":"https://example.com/r.git","head_branch":"feature"}}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyCheckoutChange] = returns(tc.answer)
		run(t, sessionControlTools(t, f), "cloudfield_checkout_change", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != "daily.checkout.change" || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only daily.checkout.change %s", tc.args, f.calls, tc.params)
		}
	}
}
