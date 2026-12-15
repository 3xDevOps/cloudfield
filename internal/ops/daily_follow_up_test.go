package ops

import (
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestFollowUpActions: each action of aether_session_follow_up, called as
// the registered tool with an object, calls its method with its params,
// and only it.
func TestFollowUpActions(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		method string
		params string
	}{
		{map[string]any{"action": "mark_reviewed", "run_id": "run-1", "outcome": "complete"}, protocol.MethodRunReview, `{"run_id":"run-1","action":"complete"}`},
		{map[string]any{"action": "dismiss_question", "question_id": "q-1"}, protocol.MethodQuestionDismiss, `{"question_id":"q-1"}`},
		{map[string]any{"action": "side_ask", "run_id": "run-1", "question": "what is left?"}, protocol.MethodRunSideAsk,
			`{"run_id":"run-1","question":"what is left?","idempotency_key":"assistant-side-92b649a04d7d451f"}`},
		{map[string]any{"action": "resolve_message", "message_id": "m-1", "outcome": "done"}, protocol.MethodRunRoomResolve, `{"message_id":"m-1","outcome":"done"}`},
		{map[string]any{"action": "take_back_message", "message_id": "m-1"}, protocol.MethodRunRoomTakeBack, `{"message_id":"m-1"}`},
	} {
		f := newFake(t)
		f.answers[tc.method] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "aether_session_follow_up", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != tc.method || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only %s %s", tc.args, f.calls, tc.method, tc.params)
		}
	}
}

// TestDailyFollowUpToolBytes: aether_session_follow_up's entry on the
// assistant's tool list is at most 900 bytes.
func TestDailyFollowUpToolBytes(t *testing.T) {
	res, err := sessionControlTools(t, newFake(t)).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == "aether_session_follow_up" })
	if i < 0 {
		t.Fatal("aether_session_follow_up is not listed")
	}
	tool := res.Tools[i]
	size := len(tool.Name) + len(tool.Description) + len(jsonOf(t, tool.InputSchema))
	t.Logf("aether_session_follow_up: %d bytes", size)
	if size > 900 {
		t.Fatalf("aether_session_follow_up is %d bytes, want at most 900", size)
	}
}
