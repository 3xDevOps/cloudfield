package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// answerCardCtx adds a card of the Assistant's in state for an answer with
// params, made on an open question whose answer goes to goes, and returns
// a context a running turn and that card vouch for. The card showed
// version 1 read by e.run unless reader names another session.
func answerCardCtx(t *testing.T, e *testEnv, id, state string, params json.RawMessage, goes string, reader ...domain.RunID) context.Context {
	t.Helper()
	readBy := e.run.ID
	if len(reader) > 0 {
		readBy = reader[0]
	}
	card, _ := json.Marshal(protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Params: params,
		Daily: &protocol.DailyCard{Title: "Answer the question", Facts: []protocol.DailyFact{{Name: "question_state", Label: "Question", Value: protocol.QuestionOpen},
			{Name: "answer_goes", Label: "Goes to", Value: goes}, {Name: "answer_reader", Label: "Read by", Value: string(readBy)},
			{Name: "question_version", Label: "Version", Value: "1"}}}})
	now := time.Now()
	if err := e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: id, MemberID: e.member.ID, Method: protocol.MethodQuestionAnswer,
		Params: string(params), Card: string(card), Origin: "{}", State: state, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1", Card: id})
}

// TestDailyAssistantAnswerNeedsApprovedCard: with assistant-actions on, an
// Assistant answer no grant passed runs only under the running card a
// person approved for exactly that answer, and is then the person's own.
// With the option off, the answer is judged as it is without it.
func TestDailyAssistantAnswerNeedsApprovedCard(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	assistant := e.srv.AssistantLocal(e.member.ID)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
	other, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "wait"})
	want := "question.answer was not run: no card you approved names this answer"
	for name, ctx := range map[string]context.Context{
		"no card":        grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"}),
		"a pending card": answerCardCtx(t, e, "card-pending", protocol.AssistantCardPending, raw, "mail"),
		"another answer": answerCardCtx(t, e, "card-other", protocol.AssistantCardRunning, other, "mail"),
	} {
		if _, perr := assistant.Call(ctx, protocol.MethodQuestionAnswer, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Fatalf("answer vouched by %s = %v; want %q", name, perr, want)
		}
	}
	if _, perr := assistant.Call(answerCardCtx(t, e, "card-running", protocol.AssistantCardRunning, raw, "mail"), protocol.MethodQuestionAnswer, raw); perr != nil {
		t.Fatalf("answer of its running card: %v", perr)
	}
	q, err := e.db.QuestionByID(t.Context(), id)
	if err != nil || q.State != protocol.QuestionAnswered || q.AnsweredBy != e.member.ID || q.AnsweredThrough != "" {
		t.Fatalf("question = %+v, %v; want it answered as the member's own answer", q, err)
	}

	passed := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	pass := grants.WithPass(grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"}), grants.Passed{Origin: "person", NeedKey: "question:" + passed, GrantID: "grant-1", GrantVersion: 1})
	if perr := answerQuestionCtx(t, assistant, pass, protocol.QuestionAnswerParams{QuestionID: passed, OptionID: "merge"}); perr != nil {
		t.Fatalf("answer a grant passed: %v", perr)
	}

	off := newDailyEnv(t, false)
	offSvc := questionService(t, off)
	offID := askOwner(t, offSvc, off.run.ID, "k3", protocol.CoordQuestionChoice{})
	if perr := answerQuestionCtx(t, off.srv.AssistantLocal(off.member.ID), grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"}),
		protocol.QuestionAnswerParams{QuestionID: offID, OptionID: "merge"}); perr != nil {
		t.Fatalf("answer with the option off: %v", perr)
	}
}

// TestAnswerCardRunsOnlyToTheDestinationItShows: an answer whose card
// showed it going elsewhere than it goes now runs nothing.
func TestAnswerCardRunsOnlyToTheDestinationItShows(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
	_, perr := e.srv.AssistantLocal(e.member.ID).Call(answerCardCtx(t, e, "card-1", protocol.AssistantCardRunning, raw, "parent_mail"), protocol.MethodQuestionAnswer, raw)
	if want := "Nothing was run: Goes to changed after the card was made. It was parent_mail; it is now mail."; perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("answer whose destination changed = %v; want %q", perr, want)
	}
	_, perr = e.srv.AssistantLocal(e.member.ID).Call(answerCardCtx(t, e, "card-2", protocol.AssistantCardRunning, raw, "mail", "run-other"), protocol.MethodQuestionAnswer, raw)
	if want := "Nothing was run: Read by changed after the card was made. It was run-other; it is now " + string(e.run.ID) + "."; perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("answer whose reader changed = %v; want %q", perr, want)
	}
	if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want it still open", q, err)
	}
}

// TestDailyAnswerCardRefusesAReplacedQuestion: an answer card made on a
// question's version runs nothing once the session replaced the question,
// and says so in the server's words.
func TestDailyAnswerCardRefusesAReplacedQuestion(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
	ctx := answerCardCtx(t, e, "card-1", protocol.AssistantCardRunning, raw, "mail")
	if _, perr := svc.Ask(t.Context(), e.run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (k1)",
		IdempotencyKey: "k1-2", Replaces: id, CoordQuestionChoice: protocol.CoordQuestionChoice{Default: "wait", Pick: "merge", Reason: "the review passed",
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}}}); perr != nil {
		t.Fatal(perr)
	}
	_, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodQuestionAnswer, raw)
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "changed: it is at version 2 now") {
		t.Fatalf("answer card after the question was replaced = %v; want the server's version refusal", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen || q.Version != 2 {
		t.Fatalf("question = %+v, %v; want version 2 still open", q, err)
	}
}

func answerQuestionCtx(t *testing.T, caller *Local, ctx context.Context, params protocol.QuestionAnswerParams) *protocol.Error {
	t.Helper()
	raw, _ := json.Marshal(params)
	_, perr := caller.Call(ctx, protocol.MethodQuestionAnswer, raw)
	return perr
}

// TestDailySideAskRefusesUseAssistantFromAssistant: the Assistant asks a
// side question only of the session's own agent.
func TestDailySideAskRefusesUseAssistantFromAssistant(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	raw, _ := json.Marshal(protocol.RunSideAskParams{RunID: string(e.run.ID), Question: "what is left?", IdempotencyKey: "k1", UseAssistant: true})
	ctx := dailyCardCtx(t, e, "card-1", protocol.AssistantCardRunning, protocol.MethodRunSideAsk, raw)
	_, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodRunSideAsk, raw)
	if want := "run.side.ask: use_assistant is not accepted from the Assistant"; perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
		t.Fatalf("side question with use_assistant from the Assistant = %v; want %q", perr, want)
	}
}

// TestAssistantMarksReviewedOnlyASessionAwaitingReview: run.review
// complete from the Assistant closes only a session whose reported
// success awaits review.
func TestAssistantMarksReviewedOnlyASessionAwaitingReview(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	e.runs.reviewFrom = e.store
	ready := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "reported", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), ready); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.SetRunReview(t.Context(), ready.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	assistant := e.srv.AssistantLocal(e.member.ID)
	review := func(id domain.RunID) json.RawMessage {
		raw, _ := json.Marshal(protocol.RunReviewParams{RunID: string(id), Action: protocol.RunReviewComplete})
		return raw
	}
	live := review(e.run.ID)
	_, perr := assistant.Call(dailyCardCtx(t, e, "card-live", protocol.AssistantCardRunning, protocol.MethodRunReview, live), protocol.MethodRunReview, live)
	if perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "has no reported success awaiting review") {
		t.Fatalf("Assistant completing a live session = %v; want it refused", perr)
	}
	reported := review(ready.ID)
	if _, perr = assistant.Call(dailyCardCtx(t, e, "card-ready", protocol.AssistantCardRunning, protocol.MethodRunReview, reported), protocol.MethodRunReview, reported); perr != nil {
		t.Fatalf("Assistant completing a reported success: %v", perr)
	}
	if _, perr = e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunReview, live); perr != nil {
		t.Fatalf("a person completing a live session: %v", perr)
	}
}
