package assistant

import (
	"encoding/json"
	"testing"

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
