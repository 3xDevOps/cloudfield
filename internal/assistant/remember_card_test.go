package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// refusedBeforeCard saves p on the tool socket and returns its refusal;
// a card that shows instead fails the test.
func (f *prefFixture) refusedBeforeCard(p protocol.AssistantRememberParams) error {
	f.t.Helper()
	done := f.rememberAsync(p)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if cards, _ := f.db.AssistantCards(f.t.Context(), f.m.id); len(cards) > 0 {
			_ = f.svc.Confirm(f.t.Context(), f.m.id, cards[0].ID, false)
			f.t.Fatalf("a card shows the preference: %s", cards[0].Card)
		}
		select {
		case err := <-done:
			return err
		default:
		}
		if time.Now().After(deadline) {
			f.t.Fatal("remember neither returned nor showed a card")
		}
	}
}

// approvedSave saves p on the tool socket, approves its card and returns
// the card and where the call ended.
func (f *prefFixture) approvedSave(p protocol.AssistantRememberParams) (protocol.AssistantConfirmation, error) {
	f.t.Helper()
	done := f.rememberAsync(p)
	card := pendingCards(f.t, f.svc, f.m)[0]
	if err := f.svc.Confirm(f.t.Context(), f.m.id, card.ID, true); err != nil {
		f.t.Fatal(err)
	}
	return card, wait(f.t, done)
}

// parkedSave saves p on the tool socket and hangs up once its card shows,
// then approves the card, which the server runs on its own. It returns the
// card as it ended.
func (f *prefFixture) parkedSave(p protocol.AssistantRememberParams) Card {
	f.t.Helper()
	ctx, hangUp := context.WithCancel(f.t.Context())
	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(ctx, f.sock, protocol.MethodAssistantRemember, p, nil) }()
	shown := pendingCards(f.t, f.svc, f.m)[0]
	hangUp()
	if err := wait(f.t, done); err == nil {
		f.t.Fatal("the save returned a result after its caller hung up")
	}
	for deadline := time.Now().Add(5 * time.Second); f.waiting(shown.ID); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatal("the save kept waiting after its caller hung up")
		}
	}
	if err := f.svc.Confirm(f.t.Context(), f.m.id, shown.ID, true); err != nil {
		f.t.Fatal(err)
	}
	return f.ended(shown.ID)
}

func (f *prefFixture) waiting(id string) bool {
	r := f.m.confirms
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.waiting[id]
	return ok
}

// ended waits until card id is in a final state and returns it.
func (f *prefFixture) ended(id string) Card {
	f.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		card, err := f.svc.Card(f.t.Context(), f.m.id, id)
		if err != nil {
			f.t.Fatal(err)
		}
		switch card.State {
		case protocol.AssistantCardSucceeded, protocol.AssistantCardFailed, protocol.AssistantCardWithdrawn, protocol.AssistantCardDeclined:
			return card
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("card %s stayed %s", id, card.State)
		}
	}
}

// TestRememberCardRefusesAReplacesThatIsNoPreference: a save naming in
// replaces anything but one of the member's preferences, such as a secret,
// is refused before a card shows or stores it.
func TestRememberCardRefusesAReplacesThatIsNoPreference(t *testing.T) {
	f := newPrefFixture(t)
	f.marked.Store(true)
	f.say(1, "always remember: prefer table output")
	err := f.refusedBeforeCard(protocol.AssistantRememberParams{Text: "prefer table output", Replaces: "token=" + genericSecret})
	if errCode(err) != protocol.CodeInvalidParams || strings.Contains(err.Error(), genericSecret) {
		t.Fatalf("remember replacing a secret = %v; want invalid params without the value", err)
	}
}

// TestApprovedSavesCountAgainstTheMessageLimit: saves approved on cards
// count toward the limit of one message's saves, as saves without a card
// do.
func TestApprovedSavesCountAgainstTheMessageLimit(t *testing.T) {
	f := newPrefFixture(t)
	f.marked.Store(true)
	f.say(1, "From now on: prefer table output. Always run make lint first. Keep commit messages short. Use bun in web projects.")
	for i, text := range []string{"prefer table output", "always run make lint first", "keep commit messages short", "use bun in web projects"} {
		card, err := f.approvedSave(protocol.AssistantRememberParams{Text: text})
		if i < maxSavesPerTurn && err != nil {
			t.Fatalf("save %d = %v", i+1, err)
		}
		if i == maxSavesPerTurn {
			if errCode(err) != protocol.CodeDenied {
				t.Fatalf("save %d of one message = %v; want denied", i+1, err)
			}
			if got := f.ended(card.ID); got.State != protocol.AssistantCardFailed {
				t.Fatalf("card of save %d = %s; want failed", i+1, got.State)
			}
		}
	}
	if list, err := f.mine(); err != nil || len(list) != maxSavesPerTurn {
		t.Fatalf("preferences = %+v, %v; want %d", list, err, maxSavesPerTurn)
	}
}

// TestRememberCardClaimedBeforeAResetIsWithdrawn: a save whose card was
// approved, and whose conversation a reset discarded before the save ran,
// saves nothing and its card is withdrawn rather than left running.
func TestRememberCardClaimedBeforeAResetIsWithdrawn(t *testing.T) {
	f := newPrefFixture(t)
	f.marked.Store(true)
	f.say(1, "always remember: prefer table output")
	f.mu.Lock()
	f.approved = func() {
		if _, err := f.svc.Reset(context.Background(), f.m.id); err != nil {
			t.Error(err)
		}
	}
	f.mu.Unlock()
	card, err := f.approvedSave(protocol.AssistantRememberParams{Text: "prefer table output"})
	if errCode(err) != protocol.CodeDenied {
		t.Fatalf("save approved before a reset = %v; want denied", err)
	}
	if got := f.ended(card.ID); got.State != protocol.AssistantCardWithdrawn {
		t.Fatalf("card = %s; want withdrawn", got.State)
	}
	if list, err := f.mine(); err != nil || len(list) != 0 {
		t.Fatalf("preferences = %+v, %v; want none", list, err)
	}
}

// TestParkedRememberCardSavesWhatItShows: a save whose card was approved
// after its call stopped waiting saves the member's words the card shows,
// counts toward the message's limit, and its card reaches a final state;
// the card of a save past the limit fails.
func TestParkedRememberCardSavesWhatItShows(t *testing.T) {
	f := newPrefFixture(t)
	f.marked.Store(true)
	f.say(1, "From now on: prefer C# for tools. Always run make lint first. Keep commit messages short. Use bun in web projects.")
	parked := f.parkedSave(protocol.AssistantRememberParams{Text: "prefer C++ for tools"})
	list, err := f.mine()
	if err != nil || parked.State != protocol.AssistantCardSucceeded || len(list) != 1 || list[0].Text != "prefer C# for tools" ||
		!strings.Contains(parked.Summary, `"prefer C# for tools"`) {
		t.Fatalf("parked save: card %s %q, preferences %+v, %v; want it saved as the card shows", parked.State, parked.Summary, list, err)
	}
	for _, text := range []string{"always run make lint first", "keep commit messages short"} {
		if _, err = f.approvedSave(protocol.AssistantRememberParams{Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if over := f.parkedSave(protocol.AssistantRememberParams{Text: "use bun in web projects"}); over.State != protocol.AssistantCardFailed {
		t.Fatalf("parked save past the limit: card %s; want failed", over.State)
	}
	if list, err = f.mine(); err != nil || len(list) != maxSavesPerTurn {
		t.Fatalf("preferences = %+v, %v; want %d", list, err, maxSavesPerTurn)
	}
}
