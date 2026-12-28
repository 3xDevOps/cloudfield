package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A call an approval rule covers raises a card while the hold since
// turning the Assistant off stands, and the card says why.
func TestHeldCallsRaiseCardsWithTheHoldTime(t *testing.T) {
	svc, m, st := newUnattendedService(t)
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	st.settings["m1"] = store.AssistantSettings{AutoApprove: true, ShareView: true, PreferencesEnabled: true, HeldSince: &since}
	m.mu.Lock()
	m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
	m.mu.Unlock()
	kill := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", Params: json.RawMessage(`{"run_id":"run-1"}`)}
	done := make(chan error, 1)
	go func() { done <- svc.approver(m)(t.Context(), kill) }()
	cards := pendingCards(t, svc, m)
	if len(cards) != 1 || !strings.HasPrefix(cards[0].Held, "held since 2026-12-14T09:00:00Z: ") {
		t.Fatalf("cards %+v, want one saying it is held since the hold", cards)
	}
	if err := svc.Confirm(t.Context(), m.id, cards[0].ID, false); err != nil {
		t.Fatal(err)
	}
	<-done
}
