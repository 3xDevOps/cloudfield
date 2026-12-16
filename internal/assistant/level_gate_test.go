package assistant

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A call the context's level asks first for raises its card although an
// approval rule and auto-approval cover it; without the level's note the
// rule passes it.
func TestLevelGateRunsBeforeEveryPass(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true, ShareView: true, PreferencesEnabled: true}
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	if err := svc.approver(m)(t.Context(), kill); err != nil {
		t.Fatalf("a call the rule covers: %v", err)
	}
	if cards, err := svc.openCards(t.Context(), m.id); err != nil || len(cards) != 0 {
		t.Fatalf("a call the rule covers raised %+v, %v", cards, err)
	}

	kill.LevelNote = "Asked because this conversation has read a teammate's words."
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), kill) }()
	cards := pendingCards(t, svc, m)
	if len(cards) != 1 || cards[0].LevelNote != kill.LevelNote {
		t.Fatalf("cards %+v; want one that says why the level asks", cards)
	}
	if err := svc.Confirm(t.Context(), m.id, cards[0].ID, false); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A card the level gate raises because the conversation read text from
// outside the team, as after an error reply, is raised and announced as
// every card is, although a rule covers the call.
func TestAnOutsideLevelCardIsAnnounced(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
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
	svc.cfg.Bus = bus
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	const note = "Asked because this conversation has read text from outside your team."
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`), LevelNote: note}
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), kill) }()
	cards := pendingCards(t, svc, m)
	if len(cards) != 1 || cards[0].LevelNote != note {
		t.Fatalf("cards %+v; want one that says %q", cards, note)
	}
	select {
	case e := <-sub.Events():
		if p, ok := e.Payload.(events.AssistantCardsPayload); !ok || p.MemberID != "m1" {
			t.Fatalf("event = %+v, want the member's cards changed", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the card was not announced")
	}
	if err := svc.Confirm(t.Context(), m.id, cards[0].ID, false); err != nil {
		t.Fatal(err)
	}
	<-done
}
