package ops

import (
	"regexp"
	"slices"
	"strings"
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
			`{"run_id":"run-1","question":"what is left?","idempotency_key":"assistant-side-<key>"}`},
		{map[string]any{"action": "resolve_message", "message_id": "m-1", "outcome": "done"}, protocol.MethodRunRoomResolve, `{"message_id":"m-1","outcome":"done"}`},
		{map[string]any{"action": "take_back_message", "message_id": "m-1"}, protocol.MethodRunRoomTakeBack, `{"message_id":"m-1"}`},
	} {
		f := newFake(t)
		f.answers[tc.method] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "aether_session_follow_up", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != tc.method || sideKey.ReplaceAllString(f.calls[0].params, "assistant-side-<key>") != tc.params {
			t.Errorf("%v called %+v, want only %s %s", tc.args, f.calls, tc.method, tc.params)
		}
	}
}

var sideKey = regexp.MustCompile(`assistant-side-[0-9a-f]{32}`)

// TestSeparateSideAsksReachTheAgentTwice: the same side question asked in
// two requests is two asks, each with its own idempotency key.
func TestSeparateSideAsksReachTheAgentTwice(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunSideAsk] = returns(struct{}{})
	cs := sessionControlTools(t, f)
	args := map[string]any{"action": "side_ask", "run_id": "run-1", "question": "what is left?"}
	run(t, cs, "aether_session_follow_up", args)
	run(t, cs, "aether_session_follow_up", args)
	asks := called(f, protocol.MethodRunSideAsk)
	if len(asks) != 2 || asks[0].params == asks[1].params || !sideKey.MatchString(asks[0].params) || !sideKey.MatchString(asks[1].params) {
		t.Fatalf("two side questions called %+v; want two asks with their own keys", asks)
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

// TestDailyAnswerReachesAQuestionThatTookItsDefault: with assistant-actions
// on, the Assistant's aether_answer answers a question Needs you lists as
// lately defaulted, as a late answer; with it off, and for a connector,
// nothing is pending.
func TestDailyAnswerReachesAQuestionThatTookItsDefault(t *testing.T) {
	late := protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "ask", Default: "wait", State: protocol.QuestionDefaulted,
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}}}
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Defaulted: []protocol.AttentionItem{late}})
	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnsweredLate})
	run(t, dailyAssistantSession(t, f.call, true), "aether_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge"})
	if got := f.acted(); got.method != protocol.MethodQuestionAnswer {
		t.Fatalf("late answer called %s %s, want question.answer", got.method, got.params)
	}
	for name, cs := range map[string]*mcp.ClientSession{"off": dailyAssistantSession(t, f.call, false), "connector": connectorSession(t, f, ScopeWrite)} {
		f.calls = nil
		if text, _, failed := try(t, cs, "aether_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "merge"}); !failed ||
			!strings.Contains(text, "nothing pending") || len(called(f, protocol.MethodQuestionAnswer)) != 0 {
			t.Fatalf("%s late answer = %q", name, text)
		}
	}
}
