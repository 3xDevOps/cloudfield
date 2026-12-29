package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// endedDailyCard adds member's daily card id in state, its record saying
// whether a fact changed under it.
func endedDailyCard(t *testing.T, w *queueWorld, member domain.MemberID, id, state string, again bool) {
	t.Helper()
	c := protocol.AssistantConfirmation{ID: id, Method: protocol.MethodRunWake, Summary: "Resume session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`),
		State: state, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC(),
		Daily: &protocol.DailyCard{Title: "Resume session", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}}}
	row, err := cardRow(member, c, Door(protocol.AssistantDoorDashboard))
	if err != nil {
		t.Fatal(err)
	}
	if state == protocol.AssistantCardFailed {
		a := newAction(c)
		a.ConfirmationID, a.Outcome, a.Again = id, protocol.AssistantActionFailed, again
		result, _ := json.Marshal(a)
		row.Result = string(result)
	}
	if err = w.db.AddAssistantCard(t.Context(), row); err != nil {
		t.Fatal(err)
	}
}

// newAskWorld is a queueWorld whose server has the assistant-actions
// option on.
func newAskWorld(t *testing.T) *queueWorld {
	t.Helper()
	w := newIdleWorld(t)
	w.actions = true
	w.start()
	return w
}

// TestAskedAgainMarksNeedTheOption: with the server's assistant-actions
// option off, the status names no card as asked again.
func TestAskedAgainMarksNeedTheOption(t *testing.T) {
	w := newAskWorld(t)
	endedDailyCard(t, w, w.member, "card-expired", protocol.AssistantCardExpired, false)
	if _, err := w.svc.AskAgain(t.Context(), w.member, "card-expired", "Ask again: Resume session", "k-1", nil, Door(protocol.AssistantDoorDashboard)); err != nil {
		t.Fatal(err)
	}
	w.crash()
	w.actions = false
	w.start()
	if at, ok := w.askedAgain("card-expired"); ok {
		t.Fatalf("status with the option off names the card asked again at %v", at)
	}
}

func (w *queueWorld) askedAgain(id string) (time.Time, bool) {
	w.t.Helper()
	status, err := w.svc.Status(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	at, ok := status.AskedAgain[id]
	return at, ok
}

// TestAskAgainMarksTheCardOnceAndTakesThePrompt: Ask again on the member's
// daily card that expired or can no longer run takes the prompt and marks
// the card in the same step; a second ask, under any key, takes nothing and
// names when it was asked.
func TestAskAgainMarksTheCardOnceAndTakesThePrompt(t *testing.T) {
	w := newAskWorld(t)
	endedDailyCard(t, w, w.member, "card-expired", protocol.AssistantCardExpired, false)
	endedDailyCard(t, w, w.member, "card-changed", protocol.AssistantCardFailed, true)
	for _, id := range []string{"card-expired", "card-changed"} {
		e, err := w.svc.AskAgain(t.Context(), w.member, id, "Ask again: Resume session", "k-"+id, nil, Door(protocol.AssistantDoorDashboard))
		if err != nil || e.ID == "" {
			t.Fatalf("ask again on %s = %+v, %v", id, e, err)
		}
		at, ok := w.askedAgain(id)
		if !ok || time.Since(at) > time.Minute {
			t.Fatalf("%s asked again at %v, %v; want it marked now", id, at, ok)
		}
		_, err = w.svc.AskAgain(t.Context(), w.member, id, "Ask again: Resume session", "k2-"+id, nil, Door(protocol.AssistantDoorPhone))
		var asked *AskedAgainError
		if !errors.As(err, &asked) || !asked.At.Equal(at) || !strings.Contains(err.Error(), "was already asked again at") {
			t.Fatalf("second ask again on %s = %v; want it refused with %v", id, err, at)
		}
	}
	w.until(w.prompt("run echo done", "k-last").ID, protocol.AssistantQueueDone)
	sent := w.sent()
	n := 0
	for _, p := range sent {
		if p == "Ask again: Resume session" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("prompts the agent got = %q; want each card's ask once", sent)
	}
}

// TestAskAgainRefusesAnotherMembersOrALiveCard: another member's card,
// a card still waiting, approved, running, declined or done, and a failed
// card no fact changed under, are refused, take no prompt and stay
// unmarked.
func TestAskAgainRefusesAnotherMembersOrALiveCard(t *testing.T) {
	w := newAskWorld(t)
	grace := &domain.Member{DisplayName: "Grace", TailnetLogin: "grace@example.com", Color: "#4363d8", Role: domain.RoleCollaborator}
	if err := w.db.CreateMember(t.Context(), grace); err != nil {
		t.Fatal(err)
	}
	endedDailyCard(t, w, grace.ID, "card-grace", protocol.AssistantCardExpired, false)
	cards := map[string]string{"card-grace": "is no longer kept"}
	for _, state := range []string{protocol.AssistantCardPending, protocol.AssistantCardApproved, protocol.AssistantCardRunning,
		protocol.AssistantCardDeclined, protocol.AssistantCardSucceeded, protocol.AssistantCardWithdrawn} {
		endedDailyCard(t, w, w.member, "card-"+state, state, false)
		cards["card-"+state] = "cannot be asked again"
	}
	endedDailyCard(t, w, w.member, "card-failed", protocol.AssistantCardFailed, false)
	cards["card-failed"] = "cannot be asked again"
	for id, want := range cards {
		_, err := w.svc.AskAgain(t.Context(), w.member, id, "Ask again: Resume session", "k-"+id, nil, Door(protocol.AssistantDoorDashboard))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ask again on %s = %v; want %q", id, err, want)
		}
		if _, ok := w.askedAgain(id); ok {
			t.Fatalf("%s marked after a refusal", id)
		}
	}
	if q, err := w.svc.queueOf(t.Context(), w.member, 0); err != nil || len(q) != 0 {
		t.Fatalf("queue = %+v, %v; want no prompt taken", q, err)
	}
}

// TestAskAgainNotTakenLeavesNoMark: a prompt the server does not take, here
// past the queue's cap, leaves the card unmarked, so it may be asked again.
func TestAskAgainNotTakenLeavesNoMark(t *testing.T) {
	w := newAskWorld(t)
	endedDailyCard(t, w, w.member, "card-expired", protocol.AssistantCardExpired, false)
	w.prompt(acpmock.PromptWait, "k0")
	for _, key := range []string{"k1", "k2", "k3", "k4", "k5"} {
		w.prompt("run echo "+key, key)
	}
	if _, err := w.svc.AskAgain(t.Context(), w.member, "card-expired", "Ask again: Resume session", "k-ask", nil, Door(protocol.AssistantDoorDashboard)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("ask again with the queue full = %v; want ErrQueueFull", err)
	}
	if _, ok := w.askedAgain("card-expired"); ok {
		t.Fatal("card marked though its prompt was not taken")
	}
}

// TestAskAgainRemovedBeforeItRanReleasesTheMark: an ask again waiting
// behind a running turn that the member removes never reached the agent,
// so the card may be asked again.
func TestAskAgainRemovedBeforeItRanReleasesTheMark(t *testing.T) {
	w := newAskWorld(t)
	endedDailyCard(t, w, w.member, "card-expired", protocol.AssistantCardExpired, false)
	w.prompt(acpmock.PromptWait, "k0")
	e, err := w.svc.AskAgain(t.Context(), w.member, "card-expired", "Ask again: Resume session", "k-ask", nil, Door(protocol.AssistantDoorDashboard))
	if err != nil || e.State != protocol.AssistantQueueQueued {
		t.Fatalf("ask again behind a running turn = %+v, %v; want it queued", e, err)
	}
	if _, ok := w.askedAgain("card-expired"); !ok {
		t.Fatal("queued ask again left the card unmarked")
	}
	if err = w.svc.RemoveQueued(t.Context(), w.member, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.askedAgain("card-expired"); ok {
		t.Fatal("card still marked after its prompt was removed unsent")
	}
	if _, err = w.svc.AskAgain(t.Context(), w.member, "card-expired", "Ask again: Resume session", "k-ask-2", nil, Door(protocol.AssistantDoorDashboard)); err != nil {
		t.Fatalf("ask again after the removal: %v", err)
	}
}

// TestAskAgainAfterANewConversationIsRefused: a tap on a card of the
// conversation before New conversation marks nothing and sends nothing.
func TestAskAgainAfterANewConversationIsRefused(t *testing.T) {
	w := newAskWorld(t)
	endedDailyCard(t, w, w.member, "card-expired", protocol.AssistantCardExpired, false)
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	_, err := w.svc.AskAgain(t.Context(), w.member, "card-expired", "Ask again: Resume session", "k-ask", nil, Door(protocol.AssistantDoorDashboard))
	if want := "card card-expired is not asked again: it is from an earlier conversation; ask the Assistant in your own words"; !errors.Is(err, ErrAskAgainEarlier) || err.Error() != want {
		t.Fatalf("ask again after a new conversation = %v; want %q", err, want)
	}
	if q, err := w.svc.queueOf(t.Context(), w.member, 1); err != nil || len(q) != 0 {
		t.Fatalf("queue = %+v, %v; want nothing sent", q, err)
	}
	if asked, err := w.db.AskedAgainCards(t.Context(), w.member, 0); err != nil || len(asked) != 0 {
		t.Fatalf("marks = %v, %v; want none", asked, err)
	}
}

// TestAskAgainOfACardNoLongerKeptSaysSo: a card the store no longer keeps
// answers in words a person can act on.
func TestAskAgainOfACardNoLongerKeptSaysSo(t *testing.T) {
	w := newAskWorld(t)
	_, err := w.svc.AskAgain(t.Context(), w.member, "card-gone", "Ask again: Resume session", "k-ask", nil, Door(protocol.AssistantDoorDashboard))
	if want := "assistant: card card-gone is no longer kept; ask the Assistant in your own words"; !errors.Is(err, ErrNoCard) || err.Error() != want {
		t.Fatalf("ask again on a card no longer kept = %v; want %q", err, want)
	}
}
