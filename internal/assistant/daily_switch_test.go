package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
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

func (w *cardWorld) ranDaily() bool {
	w.caller.mu.Lock()
	defer w.caller.mu.Unlock()
	for call := range w.caller.runs {
		if strings.HasPrefix(call, testDaily+" ") {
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
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
}

// offSeen is what a member with the Assistant off is shown: the status the
// dashboard draws, the cards Needs you lists rows from, the cards pushes
// read, and the card changes announced to their devices.
type offSeen struct {
	status    protocol.AssistantStatus
	cards     []string
	pushed    []push.Card
	announced []events.Type
}

// TestActionsSwitchChangesNothingForAMemberWithTheAssistantOff: for a
// member who turned the Assistant off, and whose agent then calls a daily
// method, what they are shown is the same with assistant-actions on as off.
func TestActionsSwitchChangesNothingForAMemberWithTheAssistantOff(t *testing.T) {
	head := &headFact{head: "abc123"}
	t.Cleanup(tools.DailyMethodForTest(testDaily, secretscreen.Shape{Params: protocol.RunIDParams{}, Fields: []string{"state"}}, head.read))
	seen := func(actions bool) offSeen {
		w := newCardWorld(t)
		bus, err := events.NewInProc(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = bus.Close() })
		w.access, w.actions, w.bus = true, actions, bus
		w.restart()
		if err = w.turn(false); err != nil {
			t.Fatal(err)
		}
		sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Buffer: 16})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sub.Close() })
		if err = coordtransport.Call(t.Context(), w.sock, testDaily, json.RawMessage(dailyParams), nil); err == nil {
			t.Fatalf("%s passed with the Assistant off", testDaily)
		}
		var out offSeen
		if err = w.svc.RecheckCards(t.Context(), w.member); err != nil {
			t.Fatal(err)
		}
		if out.status, err = w.svc.Status(t.Context(), w.member); err != nil {
			t.Fatal(err)
		}
		rows, err := w.db.AssistantCards(t.Context(), w.member)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			out.cards = append(out.cards, row.Method+" "+row.State)
		}
		if out.pushed, err = w.svc.PendingCards(t.Context(), w.member); err != nil {
			t.Fatal(err)
		}
		for quiet := time.After(200 * time.Millisecond); ; {
			select {
			case e := <-sub.Events():
				out.announced = append(out.announced, e.Type)
				continue
			case <-quiet:
			}
			break
		}
		return out
	}
	off, on := seen(false), seen(true)
	if !reflect.DeepEqual(off, on) {
		t.Fatalf("with assistant-actions on, a member with the Assistant off is shown %+v; with it off %+v", on, off)
	}
}

// TestDailyAdditionsToSharedMethodsFollowTheSwitch: an approved card of a
// method always served whose params use an addition behind
// assistant-actions fails at a restart while the option is off, and runs
// nothing.
func TestDailyAdditionsToSharedMethodsFollowTheSwitch(t *testing.T) {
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
	c.ID, c.Method, c.Params = "card-added", protocol.MethodRunLaunch, json.RawMessage(`{"workspace_id":"ws-1","harness":"claude","branch":"fix/login-flake"}`)
	card, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	added := *row
	added.ID, added.Method, added.Params, added.Card, added.State = c.ID, c.Method, string(c.Params), string(card), protocol.AssistantCardApproved
	if err = w.db.AddAssistantCard(t.Context(), &added); err != nil {
		t.Fatal(err)
	}
	w.restart()
	got := w.settled(added.ID)
	want := "run.launch: branch needs the server option assistant-actions, which is off"
	if got.State != protocol.AssistantCardFailed || got.Error != want {
		t.Fatalf("approved card using branch after a restart = %s %q, want failed: %q", got.State, got.Error, want)
	}
	if w.caller.count(protocol.MethodRunLaunch) != 0 {
		t.Fatal("run.launch ran")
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
