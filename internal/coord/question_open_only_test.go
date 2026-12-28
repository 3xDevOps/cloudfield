package coord

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// defaultedQuestions asks the owner of h's first session one question per
// key and waits until each took its default.
func defaultedQuestions(t *testing.T, h *coordHarness, keys ...string) []string {
	t.Helper()
	ctx := context.Background()
	h.start()
	run := h.run(0)
	if _, err := h.svc.Provision(ctx, run, nil); err != nil {
		t.Fatal(err)
	}
	client := h.dial(t, run)
	ids := make([]string, len(keys))
	for i, key := range keys {
		var asked protocol.CoordAskResult
		if err := client.Call(protocol.MethodCoordAsk, askOwnerParams(key, "Merge #"+key+" before its review finishes?"), &asked); err != nil {
			t.Fatalf("ask --owner: %v", err)
		}
		ids[i] = asked.QuestionID
	}
	h.advance(protocol.CoordMinQuestionDeadline*time.Minute + time.Second)
	deadline := time.Now().Add(10 * time.Second)
	for _, id := range ids {
		for {
			q, err := h.db.QuestionByID(ctx, id)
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
	}
	return ids
}

// delegated is the Assistant's intended answer to question id, recorded
// as intended, passed by grantID or, with none, approved on a card.
func delegated(t *testing.T, h *coordHarness, id, grantID string) *store.DelegateAction {
	t.Helper()
	d := &store.DelegateAction{Member: h.runs[0].MemberID, NeedKey: domain.QuestionNeed(id), Call: protocol.MethodQuestionAnswer, At: time.Now()}
	if grantID != "" {
		d.GrantID, d.GrantVersion = grantID, 2
	}
	if _, err := h.db.IntendDelegateAction(context.Background(), *d); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestAnAnswerAfterTheDefaultIsTakenUnlessALevelsGrantPassedIt: after a
// question's default is taken, the answers of a person, of a card a
// person approved and of a grant set by hand land as answered_late.
func TestAnAnswerAfterTheDefaultIsTakenUnlessALevelsGrantPassedIt(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }))
	h.questionsOn(true)
	ids := defaultedQuestions(t, h, "11", "12", "13")
	member := h.runs[0].MemberID
	for i, a := range []store.QuestionAnswer{
		{By: member, ByName: "Ada"},
		{By: member, ByName: "Ada", Delegate: delegated(t, h, ids[1], "")},
		{By: member, ByName: "Ada", Through: "Assistant under grant grant-1 v2", Delegate: delegated(t, h, ids[2], "grant-1")},
	} {
		a.ID, a.OptionID = ids[i], "merge"
		if got, err := h.svc.AnswerQuestion(context.Background(), a); err != nil || got.State != protocol.QuestionAnsweredLate {
			t.Errorf("answer %d after the default = %+v, %v; want answered_late", i, got, err)
		}
	}
}

// TestAnAnswerALevelsGrantPassedClosesOnlyAnOpenQuestion: an answer
// passed by a grant a level wrote, after the question's default is taken,
// is refused and the question stays defaulted.
func TestAnAnswerALevelsGrantPassedClosesOnlyAnOpenQuestion(t *testing.T) {
	h := newHarness(t, 1, withQuestions(func(domain.RunID) bool { return true }))
	h.questionsOn(true)
	id := defaultedQuestions(t, h, "21")[0]
	a := store.QuestionAnswer{ID: id, OptionID: "merge", By: h.runs[0].MemberID, ByName: "Ada", Through: "Assistant under grant grant-1 v2",
		Delegate: delegated(t, h, id, "grant-1"), OpenOnly: true}
	if got, err := h.svc.AnswerQuestion(context.Background(), a); !errors.Is(err, store.ErrQuestionClosed) || got.State != protocol.QuestionDefaulted {
		t.Fatalf("an answer a level's grant passed after the default = %+v, %v; want store.ErrQuestionClosed", got, err)
	}
}
