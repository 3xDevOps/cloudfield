package coord

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestAnAnswerTheCarryJudgePassedClosesOnlyAnOpenQuestion: after a
// question's default is taken, an answer the carry judge passed is
// refused and the question stays defaulted; an answer a grant set by hand
// passed lands as answered_late.
func TestAnAnswerTheCarryJudgePassedClosesOnlyAnOpenQuestion(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }))
	h.questionsOn(true)
	ctx := context.Background()
	h.start()
	run := h.run(0)
	if _, err := h.svc.Provision(ctx, run, nil); err != nil {
		t.Fatal(err)
	}
	var asked protocol.CoordAskResult
	if err := h.dial(t, run).Call(protocol.MethodCoordAsk, askOwnerParams("ask-1", "Merge #12 before its review finishes?"), &asked); err != nil {
		t.Fatalf("ask --owner: %v", err)
	}
	h.advance(protocol.CoordMinQuestionDeadline*time.Minute + time.Second)
	deadline := time.Now().Add(10 * time.Second)
	for {
		q, err := h.db.QuestionByID(ctx, asked.QuestionID)
		if err != nil {
			t.Fatal(err)
		}
		if q.State == protocol.QuestionDefaulted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("question %+v did not take its default", q)
		}
		time.Sleep(10 * time.Millisecond)
	}
	member := h.runs[0].MemberID
	passed := func(openOnly bool) store.QuestionAnswer {
		d := &store.DelegateAction{Member: member, NeedKey: domain.QuestionNeed(asked.QuestionID), Call: protocol.MethodQuestionAnswer,
			GrantID: "grant-1", GrantVersion: 2, At: time.Now()}
		if _, err := h.db.IntendDelegateAction(ctx, *d); err != nil && !errors.Is(err, store.ErrDelegateActed) {
			t.Fatal(err)
		}
		return store.QuestionAnswer{ID: asked.QuestionID, OptionID: "merge", By: member, ByName: "Ada",
			Through: "Assistant under grant grant-1 v2", Delegate: d, OpenOnly: openOnly}
	}
	if got, err := h.svc.AnswerQuestion(ctx, passed(true)); !errors.Is(err, store.ErrQuestionClosed) || got.State != protocol.QuestionDefaulted {
		t.Fatalf("an answer the carry judge passed after the default = %+v, %v; want store.ErrQuestionClosed", got, err)
	}
	if got, err := h.svc.AnswerQuestion(ctx, passed(false)); err != nil || got.State != protocol.QuestionAnsweredLate {
		t.Fatalf("an answer a grant set by hand passed after the default = %+v, %v; want answered_late", got, err)
	}
}
