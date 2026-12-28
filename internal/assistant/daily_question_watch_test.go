package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// leaveAnswerCards stores, for each card id in cards, a waiting card that
// answers the question cards names as it was open; the cards plain names
// have no daily payload.
func (w *cardWorld) leaveAnswerCards(cards map[string]string, plain ...string) {
	w.t.Helper()
	kill := w.leaveCard()
	stored, err := w.db.AssistantCard(w.t.Context(), w.member, kill.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	for id, q := range cards {
		row := *stored
		var c protocol.AssistantConfirmation
		if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
			w.t.Fatal(err)
		}
		params, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: q, OptionID: "merge"})
		c.ID, c.Method, c.Params = id, protocol.MethodQuestionAnswer, params
		c.Daily = nil
		if !slices.Contains(plain, id) {
			c.Daily = &protocol.DailyCard{Title: "Answer Fix login's question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: q, Label: "Fix login"},
				Confirm: "Send answer", Facts: []protocol.DailyFact{{Name: "question_state", Label: "Question", Value: protocol.QuestionOpen}}}
		}
		card, _ := json.Marshal(c)
		row.ID, row.Method, row.Params, row.Card = id, protocol.MethodQuestionAnswer, string(params), string(card)
		if err = w.db.AddAssistantCard(w.t.Context(), &row); err != nil {
			w.t.Fatal(err)
		}
	}
}

// TestDailyAnswerCardWithdrawnWhenAnsweredElsewhere: a waiting answer card
// is withdrawn, with a line that says why, the moment its question is
// answered by anyone; a card on another question waits on.
func TestDailyAnswerCardWithdrawnWhenAnsweredElsewhere(t *testing.T) {
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	w := newCardWorld(t)
	w.access, w.actions, w.bus = true, true, bus
	w.restart()
	w.leaveAnswerCards(map[string]string{"card-answer": "q-1", "card-other": "q-2", "card-plain": "q-1"}, "card-plain")
	for _, state := range []string{protocol.QuestionOpen, protocol.QuestionAnswered} {
		if _, err = bus.Publish(t.Context(), events.Event{WorkspaceID: "ws-1", RunID: "run-1", Type: events.TypeRunQuestion,
			Payload: events.RunQuestionPayload{QuestionID: "q-1", State: state}}); err != nil {
			t.Fatal(err)
		}
	}
	row := w.settled("card-answer")
	want := "question q-1 is answered now, so this card cannot run"
	if row.State != protocol.AssistantCardWithdrawn || row.Error != want {
		t.Fatalf("answer card = %s %q; want withdrawn with %q", row.State, row.Error, want)
	}
	if line := w.endLine("card-answer"); line.Action == nil || line.Action.Outcome != protocol.AssistantActionWithdrawn || !strings.Contains(line.Description, "is answered now") {
		t.Fatalf("end line = %+v; want the withdrawal and why", line)
	}
	for _, id := range []string{"card-other", "card-plain"} {
		row, err := w.db.AssistantCard(t.Context(), w.member, id)
		if err != nil || row.State != protocol.AssistantCardPending {
			t.Fatalf("%s = %+v, %v; want it waiting", id, row, err)
		}
	}
}

// TestQuestionWatcherLeavesPlainAnswerCardsWithActionsOff: with
// assistant-actions off, an answer card waits on after its question took
// its default, so approving it sends the late answer.
func TestQuestionWatcherLeavesPlainAnswerCardsWithActionsOff(t *testing.T) {
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	w := newCardWorld(t)
	w.access, w.bus = true, bus
	w.restart()
	w.leaveAnswerCards(map[string]string{"card-plain": "q-1", "card-daily": "q-1"}, "card-plain")
	if _, err = bus.Publish(t.Context(), events.Event{WorkspaceID: "ws-1", RunID: "run-1", Type: events.TypeRunQuestion,
		Payload: events.RunQuestionPayload{QuestionID: "q-1", State: protocol.QuestionDefaulted}}); err != nil {
		t.Fatal(err)
	}
	// Nothing marks that the event was read; a withdrawal would come well
	// within this.
	time.Sleep(500 * time.Millisecond)
	for _, id := range []string{"card-plain", "card-daily"} {
		row, err := w.db.AssistantCard(t.Context(), w.member, id)
		if err != nil || row.State != protocol.AssistantCardPending {
			t.Fatalf("%s with actions off = %+v, %v; want it waiting", id, row, err)
		}
	}
}
