package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestEveryQuestionCloseRevealsItsPick(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	at := time.Now().UTC()

	for pick, want := range map[string]string{"opt-a": "same", "opt-b": "different"} {
		key := f.question(t)
		f.record(t, key, pick, 1, true)
		if _, _, err := f.db.CloseQuestion(ctx, QuestionClose{ID: strings.TrimPrefix(key, "question:"), To: "answered", Answer: "opt-a",
			Kind: "option", OptionID: "opt-a", Version: 1, AnsweredBy: f.m.ID, At: at}); err != nil {
			t.Fatal(err)
		}
		if got := f.column(t, "closed_as", key); got != "answered" {
			t.Fatalf("an answered question's pick closed as %q; want answered", got)
		}
		if got := f.column(t, "agreement", key); got != want {
			t.Fatalf("the owner's answer opt-a to pick %s recorded %q; want %q", pick, got, want)
		}
	}

	byOther := f.question(t)
	f.record(t, byOther, "opt-a", 1, true)
	other := mustCreateMember(t, f.db)
	if _, _, err := f.db.CloseQuestion(ctx, QuestionClose{ID: strings.TrimPrefix(byOther, "question:"), To: "answered", Answer: "opt-a",
		Kind: "option", OptionID: "opt-a", Version: 1, AnsweredBy: other.ID, At: at}); err != nil {
		t.Fatal(err)
	}
	if got := f.column(t, "agreement", byOther); got != "none" {
		t.Fatalf("a teammate's answer recorded agreement %q; want none", got)
	}

	withdrawn := f.question(t)
	f.record(t, withdrawn, "opt-a", 1, true)
	if _, err := f.db.WithdrawQuestion(ctx, strings.TrimPrefix(withdrawn, "question:"), f.run.ID, at); err != nil {
		t.Fatal(err)
	}
	if got := f.column(t, "closed_as", withdrawn); got != "withdrawn" {
		t.Fatalf("a withdrawn question's pick closed as %q; want withdrawn", got)
	}

	archived := f.question(t)
	f.record(t, archived, "opt-a", 1, true)
	if _, err := f.db.db.ExecContext(ctx, `UPDATE runs SET status = ? WHERE id = ?`, domain.RunCompleted, f.run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SetRunArchived(ctx, f.run.ID, &at); err != nil {
		t.Fatal(err)
	}
	if got := f.column(t, "closed_as", archived); got != "dismissed" {
		t.Fatalf("an archived session's question pick closed as %q; want dismissed", got)
	}
}

func TestACardDecisionRevealsItsPick(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	for id, state := range map[string]string{"card-a": "approved", "card-d": "declined", "card-w": "withdrawn"} {
		key := f.card(t, id)
		f.record(t, key, "", 0, false)
		moved, err := f.db.MoveAssistantCard(ctx, f.m.ID, id, []string{"pending"}, AssistantCardMove{State: state, Decided: state != "withdrawn"})
		if err != nil || !moved {
			t.Fatalf("move %s to %s = %v, %v", id, state, moved, err)
		}
		if got := f.column(t, "closed_as", key); got != state {
			t.Fatalf("a %s card's pick closed as %q", state, got)
		}
	}
}
