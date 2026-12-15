package assistant

import (
	"context"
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

// TestDailyAdditionsToSharedMethodsFollowTheSwitch: an approved card of a
// method always served whose params use an addition behind
// assistant-actions fails at a restart while the option is off, and runs
// nothing.
func TestDailyAdditionsToSharedMethodsFollowTheSwitch(t *testing.T) {
	t.Cleanup(tools.DailyAdditionForTest(protocol.MethodRunKill, "test_field", secretscreen.Shape{}))
	w := newCardWorld(t)
	w.access = true
	w.restart()
	kill := w.leaveCard()
	row, err := w.db.AssistantCard(t.Context(), w.member, kill.ID)
	if err != nil {
		t.Fatal(err)
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		t.Fatal(err)
	}
	c.ID, c.Params = "card-added", json.RawMessage(`{"run_id":"run-1","test_field":"x"}`)
	card, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	added := *row
	added.ID, added.Params, added.Card, added.State = c.ID, string(c.Params), string(card), protocol.AssistantCardApproved
	if err = w.db.AddAssistantCard(t.Context(), &added); err != nil {
		t.Fatal(err)
	}
	w.restart()
	got := w.settled(added.ID)
	want := "run.kill: test_field needs the server option assistant-actions, which is off"
	if got.State != protocol.AssistantCardFailed || got.Error != want {
		t.Fatalf("approved card using test_field after a restart = %s %q, want failed: %q", got.State, got.Error, want)
	}
	if w.caller.kills() != 0 {
		t.Fatal("run.kill ran")
	}
}

// TestConnectorTurnRaisesNoDailyCard: a method behind assistant-actions is
// refused in a connector's turn before any card, so no daily card waits a
// connector's day.
func TestConnectorTurnRaisesNoDailyCard(t *testing.T) {
	t.Cleanup(tools.DailyMethodForTest(testDaily, secretscreen.Shape{Fields: []string{"state"}}, func(context.Context) ([]protocol.DailyFact, error) { return nil, nil }))
	w := newIdleWorld(t)
	w.access, w.actions = true, true
	w.start()
	w.running("k0", chatGPT())
	wantRefused(t, w.call(testDaily), testDaily+" is not available to connector turns")
	if cards, err := w.svc.openCards(t.Context(), w.member); err != nil || len(cards) != 0 {
		t.Fatalf("cards = %+v, %v; want none", cards, err)
	}
}
