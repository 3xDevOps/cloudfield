package ops

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func replacedAsk() protocol.AttentionItem {
	return protocol.AttentionItem{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Reason: "Asks you",
		Question: &protocol.AttentionQuestion{ID: "q-2", Version: 2, Text: "Which chart?", Source: "ask", State: protocol.QuestionOpen,
			Options: []protocol.CoordQuestionOption{{ID: "a", Label: "Bars"}, {ID: "b", Label: "Line"}}}}
}

// TestAssistantAnswersByTheVersionItRead: with assistant-actions on, the
// Assistant's list shows a replaced question's version and cloudfield_answer,
// and its answer must name that version, which goes with the call.
func TestAssistantAnswersByTheVersionItRead(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{replacedAsk()}})
	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 2})
	as := dailyAssistantSession(t, f.call, true)

	_, out := run(t, as, "cloudfield_needs_attention", map[string]any{})
	row := out["items"].([]any)[0].(map[string]any)
	if row["version"] != float64(2) || row["answer_with"] != "cloudfield_answer with version and option_id or answer" {
		t.Fatalf("assistant's row of a replaced question = %v, want its version and cloudfield_answer", row)
	}
	if text, _, failed := try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a"}); !failed ||
		!strings.Contains(text, "cloudfield_answer takes version") {
		t.Fatalf("answer naming no version = %q, want it refused", text)
	}
	f.calls = nil
	if text, _, failed := try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a", "version": 2}); failed {
		t.Fatalf("answer naming version 2 = %q", text)
	}
	got := f.acted()
	p, _ := protocol.DecodeParams[protocol.QuestionAnswerParams](json.RawMessage(got.params))
	if got.method != protocol.MethodQuestionAnswer || p.Version != 2 {
		t.Fatalf("cloudfield_answer called %s %s, want question.answer at version 2", got.method, got.params)
	}

	off := newFake(t)
	off.answers[protocol.MethodMemberList] = returns(protocol.MemberListResult{})
	off.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{replacedAsk()}})
	_, out = run(t, dailyAssistantSession(t, off.call, false), "cloudfield_needs_attention", map[string]any{})
	if row = out["items"].([]any)[0].(map[string]any); row["answer_with"] != "a person in Needs you in the Cloudfield dashboard or cloudfield answer; the Assistant may not answer it" {
		t.Fatalf("assistant's row with the option off = %v", row)
	}
	ended := replacedAsk()
	ended.Question.Ended = true
	ended.Question.Options[0].Pictures = []protocol.QuestionPicture{{PacketID: "ev-1", ArtifactID: "a-1"}}
	off.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Optional: []protocol.AttentionItem{ended}})
	_, out = run(t, dailyAssistantSession(t, off.call, false), "cloudfield_get_session", map[string]any{"run_id": "run-1"})
	if row = out["questions"].([]any)[0].(map[string]any); row["version"] != nil || row["pictures"] != nil {
		t.Fatalf("assistant's row of an ended session's question with the option off = %v, want no version or pictures", row)
	}
}

// TestAssistantAnswerRetryReturnsTheFirstResult: with assistant-actions
// on, the Assistant's answer to a question no longer pending asks the
// server for the result of its first answer, writing nothing, and returns
// it; with none recorded, it says the question is not pending.
func TestAssistantAnswerRetryReturnsTheFirstResult(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{})
	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 2})
	as := dailyAssistantSession(t, f.call, true)
	text, _, failed := try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a", "version": 2})
	if failed || text != "Session run-1's question q-2: answered." {
		t.Fatalf("retry = %q, failed %v; want the first result", text, failed)
	}
	got := f.acted()
	p, _ := protocol.DecodeParams[protocol.QuestionAnswerParams](json.RawMessage(got.params))
	if got.method != protocol.MethodQuestionAnswer || !p.ReplayOnly || p.RunID != "run-1" || p.QuestionID != "q-2" || p.OptionID != "a" || p.Version != 2 {
		t.Fatalf("retry called %s %s, want question.answer with replay_only", got.method, got.params)
	}

	f.answers[protocol.MethodQuestionAnswer] = failsWith(&protocol.Error{Code: protocol.CodeNotFound, Message: "question.answer: question q-2 records no answer under this idempotency_key"})
	if text, _, failed = try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a", "version": 2}); !failed ||
		strings.Contains(text, "idempotency_key") {
		t.Fatalf("retry with nothing recorded = %q, failed %v; want the not-pending refusal", text, failed)
	}

	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered, Version: 2, Delivery: protocol.AnswerDeliveryQueued})
	if text, _, failed = try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a", "version": 2}); failed ||
		text != "Session run-1's question q-2: answered; the answer has not reached the session yet: it is queued." {
		t.Fatalf("retry of an answer still queued = %q, failed %v; want it pending", text, failed)
	}

	uncertain := "question.answer: the answer may have reached session run-1, so question q-2 stays answered: no delivery of it is recorded; check the session before sending it again"
	f.answers[protocol.MethodQuestionAnswer] = failsWith(&protocol.Error{Code: protocol.CodeUnavailable, Message: uncertain})
	if text, _, failed = try(t, as, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-2", "option_id": "a", "version": 2}); !failed ||
		!strings.Contains(text, uncertain) {
		t.Fatalf("retry of an answer whose delivery is uncertain = %q, failed %v; want the server's words", text, failed)
	}
}
