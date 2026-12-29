package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestDailyAnswerCardRefusedWhenQuestionNoLongerOpen: an answer card made
// on an open question runs nothing once the question was answered or took
// its default, and says which.
func TestDailyAnswerCardRefusedWhenQuestionNoLongerOpen(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	assistant := e.srv.AssistantLocal(e.member.ID)
	for state, close := range map[string]func(id string){
		protocol.QuestionAnswered: func(id string) {
			raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "wait"})
			if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodQuestionAnswer, raw); perr != nil {
				t.Fatal(perr)
			}
		},
		protocol.QuestionDefaulted: func(id string) {
			if _, _, err := e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: id, To: protocol.QuestionDefaulted, Answer: "wait", Kind: "default", OptionID: "wait", Version: 1, At: time.Now()}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		id := askOwner(t, svc, e.run.ID, "k-"+state, protocol.CoordQuestionChoice{})
		raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
		ctx := answerCardCtx(t, e, "card-"+state, protocol.AssistantCardRunning, raw, "mail")
		close(id)
		_, perr := assistant.Call(ctx, protocol.MethodQuestionAnswer, raw)
		want := "Nothing was run: Question changed after the card was made. It was open; it is now " + state + "."
		if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
			t.Fatalf("answer card after the question was %s = %v; want %q", state, perr, want)
		}
		if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != state || q.Answer != "wait" {
			t.Fatalf("question = %+v, %v; want it %s as before", q, err, state)
		}
	}
}

// TestDailyAnswerCardRefusedAtRunWhenRecipientChanged: an answer card runs
// nothing once a teammate holds the session's control.
func TestDailyAnswerCardRefusedAtRunWhenRecipientChanged(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.AssistantActions, c.Control = true, control.New(control.Config{}) })
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
	ctx := answerCardCtx(t, e, "card-1", protocol.AssistantCardRunning, raw, "mail")
	if _, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	_, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodQuestionAnswer, raw)
	if perr == nil || !strings.Contains(perr.Message, "Bob controls session") {
		t.Fatalf("answer card after Bob took control = %v; want a refusal naming Bob", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want it still open", q, err)
	}
}

// TestDailyDismissRefusesInPerson: the Assistant dismisses
// no question for a person, even under its running card; a person does.
func TestDailyDismissRefusesInPerson(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{InPerson: true})
	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(protocol.QuestionDismissParams{QuestionID: id})
	ctx := dailyCardCtx(t, e, "card-1", protocol.AssistantCardRunning, protocol.MethodQuestionDismiss, raw)
	_, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodQuestionDismiss, raw)
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is for a person, so the Assistant cannot dismiss it") {
		t.Fatalf("the Assistant dismissing a person-only question = %v", perr)
	}
	if _, perr = e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodQuestionDismiss, raw); perr != nil {
		t.Fatalf("a person dismissing it = %v", perr)
	}
}
