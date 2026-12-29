package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Only a person's option answer with a known checkout can be marked out of
// date: the deadline's default, an answer in words and an unread checkout
// never carry the mark.
func TestOnlyAnOptionAnswerWithACheckoutIsMarkedOutOfDate(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning)
	for _, c := range []struct {
		name   string
		close  QuestionClose
		marked bool
	}{
		{"default", QuestionClose{To: "defaulted", Kind: "default", OptionID: "wait", Checkout: "c2", OutOfDate: true}, false},
		{"words", QuestionClose{To: "answered", Kind: "words", Words: "Ship it", AnsweredBy: member.ID, Checkout: "c2", OutOfDate: true}, false},
		{"unread", QuestionClose{To: "answered", Kind: "option", OptionID: "merge", AnsweredBy: member.ID, OutOfDate: true}, false},
		{"dirty unread", QuestionClose{To: "answered", Kind: "option", OptionID: "merge", AnsweredBy: member.ID, CheckoutDirty: true}, false},
		{"option", QuestionClose{To: "answered", Kind: "option", OptionID: "merge", AnsweredBy: member.ID, Checkout: "c2", CheckoutDirty: true, OutOfDate: true}, true},
	} {
		q := pictureQuestion(run.ID, c.name)
		if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
			t.Fatal(err)
		}
		c.close.ID, c.close.Answer, c.close.Version, c.close.At = q.ID, c.close.OptionID+c.close.Words, 1, time.Now()
		if c.close.Checkout != "" {
			c.close.CheckoutObservedAt = c.close.At.Add(-time.Second)
		}
		closed, _, err := db.CloseQuestion(ctx, c.close)
		if !c.marked {
			if err == nil {
				t.Errorf("%s: close = %+v, want a refused mark", c.name, closed)
			}
			c.close.OutOfDate, c.close.CheckoutDirty = false, false
			if _, _, err = db.CloseQuestion(ctx, c.close); err != nil {
				t.Errorf("%s: close without the mark = %v", c.name, err)
			}
			continue
		}
		if err != nil || closed.AnswerCheckout != "c2" || !closed.AnswerCheckoutDirty || !closed.AnswerOutOfDate || closed.AnswerCheckoutObservedAt == nil {
			t.Errorf("%s: close = %+v, %v; want marked at c2 with changes", c.name, closed, err)
		}
		for _, set := range []string{"answer_checkout_observed_at = NULL", "answer_checkout = ''"} {
			if _, err = db.db.ExecContext(ctx, "UPDATE questions SET "+set+" WHERE id = ?", q.ID); err == nil {
				t.Errorf("%s: %s alone was stored, want a checkout and when it was seen kept together", c.name, set)
			}
		}
	}
}
