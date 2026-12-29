package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// levelStore is grantedStore whose grant a level wrote, with step 1 on
// and the default ceiling.
type levelStore struct{ grantedStore }

func (s levelStore) DelegateAuthority(context.Context, domain.MemberID, domain.WorkspaceID) (*store.Authority, error) {
	return &store.Authority{Grant: s.grant, Ceiling: &store.Ceiling{Capabilities: store.DefaultCeiling()}, StepsOn: []int{1}}, nil
}

// TestLevelGrantCardPushesAtOnce: an answer a level's grant does not pass
// alone waits on a card that is announced at once and says why, on the
// card and in its push; neither auto-approval nor a rule passes it. A card
// whose conversation's level asks first keeps why the level did not answer
// alone off its push, as the card shows the level's line alone.
func TestLevelGrantCardPushesAtOnce(t *testing.T) {
	for _, note := range []string{"", "Asked because this conversation has read text from outside your team."} {
		t.Run(cmp.Or(note, "no level note"), func(t *testing.T) { levelGrantCardPushes(t, note) })
	}
}

func levelGrantCardPushes(t *testing.T, note string) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeAssistantCards}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	st := newMemStore()
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	granted := &store.Grant{ID: "grant-1", Version: 2, Capabilities: store.Preset(store.LevelCarry, []int{1}), Level: store.LevelCarry, LevelVersion: 1}
	svc := New(Config{Dir: t.TempDir(), Store: levelStore{grantedStore{engagedStore{st}, granted}}, Bus: bus,
		Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	m := inTurn(svc.member("m1"))
	answer := protocol.AssistantConfirmation{Method: protocol.MethodQuestionAnswer, Summary: "Answer session run-1's question q-1",
		Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`), LevelNote: note}
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), answer) }()
	select {
	case e := <-sub.Events():
		if p, ok := e.Payload.(events.AssistantCardsPayload); !ok || p.MemberID != "m1" {
			t.Fatalf("event = %+v, want the member's cards changed", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the card was not announced")
	}
	const why = "Your Assistant does not answer alone on this server yet."
	cards := pendingCards(t, svc, m)
	if len(cards) != 1 || cards[0].NotAlone != why {
		t.Fatalf("cards = %+v; want one that says why", cards)
	}
	pushed, err := svc.PendingCards(t.Context(), "m1")
	want := answer.Summary + ". " + why
	if note != "" {
		want = answer.Summary
	}
	if err != nil || len(pushed) != 1 || pushed[0].Summary != want || pushed[0].Private {
		t.Fatalf("pushed cards = %+v, %v; want the summary and why", pushed, err)
	}
	if err = svc.Confirm(t.Context(), "m1", cards[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if err = wait(t, done); err == nil {
		t.Fatal("a declined card ran the answer")
	}
}
