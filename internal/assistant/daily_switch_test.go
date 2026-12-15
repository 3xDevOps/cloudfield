package assistant

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// testDaily is a method only dailyMethods lists, for the tests.
const testDaily = "test.daily"

// leaveDailyCard stores an approved card of method, as one left from an
// earlier run, and returns its row.
func (w *cardWorld) leaveDailyCard(method, state string) store.AssistantCard {
	w.t.Helper()
	kill := w.leaveCard()
	row, err := w.db.AssistantCard(w.t.Context(), w.member, kill.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		w.t.Fatal(err)
	}
	c.ID, c.Method = "card-daily", method
	card, err := json.Marshal(c)
	if err != nil {
		w.t.Fatal(err)
	}
	daily := *row
	daily.ID, daily.Method, daily.Card, daily.State = c.ID, method, string(card), state
	if err = w.db.AddAssistantCard(w.t.Context(), &daily); err != nil {
		w.t.Fatal(err)
	}
	return daily
}

func (w *cardWorld) ran(method string) bool {
	w.caller.mu.Lock()
	defer w.caller.mu.Unlock()
	for call := range w.caller.runs {
		if strings.HasPrefix(call, method+" ") {
			return true
		}
	}
	return false
}

// TestApprovedDailyCardFailsWhileActionsAreOff: a card of a method behind
// assistant-actions, approved and left for a restart, fails at the restart
// while assistant-actions is off and assistant-access on, and its call
// never runs.
func TestApprovedDailyCardFailsWhileActionsAreOff(t *testing.T) {
	t.Cleanup(tools.DailyMethodForTest(testDaily, secretscreen.Shape{Fields: []string{"state"}}, nil))
	w := newCardWorld(t)
	w.access = true
	w.restart()
	daily := w.leaveDailyCard(testDaily, protocol.AssistantCardApproved)
	w.restart()
	got := w.settled(daily.ID)
	if got.State != protocol.AssistantCardFailed || !strings.Contains(got.Error, "method not found: "+testDaily) {
		t.Fatalf("approved %s card after a restart with actions off = %s %q, want failed: method not found", testDaily, got.State, got.Error)
	}
	if w.ran(testDaily) {
		t.Fatalf("%s ran", testDaily)
	}
}

// TestActionsSwitchChangesNothingForAMemberWithTheAssistantOff: for a
// member who turned the Assistant off, the status the dashboard draws and
// the cards pushes read are the same with assistant-actions on as off.
func TestActionsSwitchChangesNothingForAMemberWithTheAssistantOff(t *testing.T) {
	t.Cleanup(tools.DailyMethodForTest(testDaily, secretscreen.Shape{}, nil))
	seen := func(actions bool) (protocol.AssistantStatus, int) {
		w := newCardWorld(t)
		w.access, w.actions = true, actions
		w.restart()
		if err := w.turn(false); err != nil {
			t.Fatal(err)
		}
		status, err := w.svc.Status(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		cards, err := w.svc.PendingCards(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		return status, len(cards)
	}
	offStatus, offCards := seen(false)
	onStatus, onCards := seen(true)
	if !reflect.DeepEqual(offStatus, onStatus) || offCards != onCards {
		t.Fatalf("with assistant-actions on, a member with the Assistant off sees %+v and %d cards; with it off %+v and %d", onStatus, onCards, offStatus, offCards)
	}
}
