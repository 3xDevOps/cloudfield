package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// replacingSession is a session whose question q-1 the session replaces:
// version is what Needs you lists, and answered what question.answer
// accepts, refusing any other version as the server does.
type replacingSession struct {
	mu       sync.Mutex
	version  int
	answered int
	// calls counts the answers that reached the server.
	calls int
}

func (r *replacingSession) set(listed, answered int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.version, r.answered = listed, answered
}

func (r *replacingSession) serve(method string, params json.RawMessage) (json.RawMessage, *protocol.Error, bool) {
	r.mu.Lock()
	listed, answered := r.version, r.answered
	r.mu.Unlock()
	switch method {
	case protocol.MethodAttentionList:
		b, _ := json.Marshal(protocol.AttentionListResult{Items: []protocol.AttentionItem{{Kind: protocol.AttentionKindAsk, RunID: "run-1", Title: "Fix login",
			Question: &protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "coord", State: protocol.QuestionOpen, Answers: true, Version: listed,
				Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge now"}}}}}})
		return b, nil, true
	case protocol.MethodMemberList:
		return json.RawMessage(`{"members":[]}`), nil, true
	case protocol.MethodQuestionAnswer:
		p, _ := protocol.DecodeParams[protocol.QuestionAnswerParams](params)
		if p.ReplayOnly {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "question.answer: question q-1 records no answer under this idempotency_key"}, true
		}
		r.mu.Lock()
		r.calls++
		r.mu.Unlock()
		if p.Version != answered {
			data, _ := json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonVersionChanged, Version: answered, State: protocol.QuestionOpen})
			return nil, &protocol.Error{Code: protocol.CodeConflict, Data: data,
				Message: "question.answer: question q-1 changed: it is at version 3 now; review it again and answer that version"}, true
		}
		return json.RawMessage(`{"state":"answered","version":2}`), nil, true
	}
	return nil, nil, false
}

// answerWaits has the Assistant read Needs you, then answer version 2 of
// q-1 through the tool socket, and returns the card it raised and the
// call's outcome.
func (w *cardWorld) answerWaits(t *testing.T) (protocol.AssistantConfirmation, <-chan error) {
	t.Helper()
	if err := coordtransport.Call(t.Context(), w.sock, protocol.MethodAttentionList, json.RawMessage(`{"shown":true}`), nil); err != nil {
		t.Fatalf("read Needs you: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- coordtransport.Call(t.Context(), w.sock, protocol.MethodQuestionAnswer, json.RawMessage(`{"question_id":"q-1","option_id":"merge","version":2}`), nil)
	}()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		cards, err := w.svc.openCards(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(cards, func(c protocol.AssistantConfirmation) bool { return c.State == protocol.AssistantCardPending }); i >= 0 {
			return cards[i], done
		}
		select {
		case err := <-done:
			t.Fatalf("the answer returned %v before a card showed", err)
		default:
		}
	}
	t.Fatal("no card was shown")
	return protocol.AssistantConfirmation{}, nil
}

// TestAnswerReplacedWhileItsCardWaitsRunsNothing: an answer whose question
// the session replaced while its card waited runs nothing once approved,
// whether the approval sees the new version or the server refuses the
// version as the answer runs, and the card offers Ask again.
func TestAnswerReplacedWhileItsCardWaitsRunsNothing(t *testing.T) {
	const replaced = "Nothing was run: the session replaced this question; it is at version 3 now."
	for name, after := range map[string]struct{ listed, answered, calls int }{
		"seen at approval": {3, 3, 0},
		"refused at run":   {2, 3, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCardWorld(t)
			w.access, w.actions = true, true
			w.restart()
			session := &replacingSession{}
			session.set(2, 2)
			w.caller.mu.Lock()
			w.caller.serve = session.serve
			w.caller.mu.Unlock()
			c, done := w.answerWaits(t)
			session.set(after.listed, after.answered)
			w.approve(c.ID)
			if err := wait(t, done); err == nil || !strings.Contains(err.Error(), replaced) {
				t.Fatalf("approved answer after the question was replaced = %v, want %q", err, replaced)
			}
			got := w.settled(c.ID)
			var a protocol.AssistantAction
			if err := json.Unmarshal([]byte(got.Result), &a); err != nil || got.State != protocol.AssistantCardFailed || got.Error != replaced || !a.Again {
				t.Fatalf("card = %s %q, outcome %s (%v); want failed with %q and Ask again", got.State, got.Error, got.Result, err, replaced)
			}
			session.mu.Lock()
			calls := session.calls
			session.mu.Unlock()
			if calls != after.calls {
				t.Fatalf("answers that reached the server = %d, want %d", calls, after.calls)
			}
		})
	}
}

// TestAnswerCardLeftPendingRunsNothingOnceActionsAreOff: an answer card
// left pending when the server restarts with assistant-actions off runs
// nothing once approved; it is refused as a card that changed.
func TestAnswerCardLeftPendingRunsNothingOnceActionsAreOff(t *testing.T) {
	w := newCardWorld(t)
	w.access, w.actions = true, true
	w.restart()
	session := &replacingSession{}
	session.set(1, 1)
	w.caller.mu.Lock()
	w.caller.serve = session.serve
	w.caller.mu.Unlock()
	if err := coordtransport.Call(t.Context(), w.sock, protocol.MethodAttentionList, json.RawMessage(`{"shown":true}`), nil); err != nil {
		t.Fatalf("read Needs you: %v", err)
	}
	ctx, hangUp := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- coordtransport.Call(ctx, w.sock, protocol.MethodQuestionAnswer, json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`), nil)
	}()
	var card protocol.AssistantConfirmation
	for deadline := time.Now().Add(5 * time.Second); card.ID == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no card was shown")
		}
		cards, err := w.svc.openCards(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(cards, func(c protocol.AssistantConfirmation) bool { return c.State == protocol.AssistantCardPending }); i >= 0 {
			card = cards[i]
		}
	}
	if card.Daily == nil {
		t.Fatalf("card = %+v, want a daily answer card", card)
	}
	hangUp()
	_ = wait(t, done)
	w.actions = false
	w.restart()
	w.approve(card.ID)
	if got := w.settled(card.ID); got.State != protocol.AssistantCardFailed || !strings.Contains(got.Error, "The card changed after you approved it, so nothing was run.") {
		t.Fatalf("card approved after a restart with the option off = %s %q, want it refused as changed", got.State, got.Error)
	}
	session.mu.Lock()
	calls := session.calls
	session.mu.Unlock()
	if calls != 0 {
		t.Fatalf("answers that reached the server = %d, want none", calls)
	}
}
