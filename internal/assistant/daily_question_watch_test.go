package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// leaveAnswerCards stores, for each card id in cards, a waiting card that
// answers the question cards names as it was open.
func (w *cardWorld) leaveAnswerCards(cards map[string]string) {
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
		c.Daily = &protocol.DailyCard{Title: "Answer Fix login's question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: q, Label: "Fix login"},
			Confirm: "Send answer", Facts: []protocol.DailyFact{{Name: "question_state", Label: "Question", Value: protocol.QuestionOpen}}}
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
	w.leaveAnswerCards(map[string]string{"card-answer": "q-1", "card-other": "q-2"})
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
	other, err := w.db.AssistantCard(t.Context(), w.member, "card-other")
	if err != nil || other.State != protocol.AssistantCardPending {
		t.Fatalf("card on another question = %+v, %v; want it waiting", other, err)
	}
}
