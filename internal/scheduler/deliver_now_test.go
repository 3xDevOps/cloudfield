package scheduler

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// sentTimes counts the times the agent took text: a turn's prompt or a steer
// it added to a turn, which the history records as the member's message. A
// steer the agent refused because its turn had ended is not one.
func sentTimes(t *testing.T, e *testEnv, run domain.RunID, text string) int {
	t.Helper()
	page, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range page.Items {
		if it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, text) {
			n++
		}
	}
	return n
}

// queuedRoomMessage launches an Enhanced run whose turn waits and queues body
// behind it.
func queuedRoomMessage(t *testing.T, body string, fixture func(*acpRuntime), opts ...func(*collab.Config)) (*testEnv, *domain.Run, func(string, bool) (collab.Result, error)) {
	t.Helper()
	e, rt := newACPEnv(t)
	if fixture != nil {
		fixture(rt)
	}
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	_, send := roomSender(t, e, run, opts...)
	if r, err := send(body, false); err != nil || r.Outcome != acphost.OutcomeQueued || r.Message.AgentDelivery != store.AgentQueued {
		t.Fatalf("send = %+v, %v; want queued", r, err)
	}
	return e, run, send
}

// endTurnSendsNothing cancels the running turn and checks that its end
// started no turn and the agent got body once.
func endTurnSendsNothing(t *testing.T, e *testEnv, run domain.RunID, body string) {
	t.Helper()
	if err := e.sched.ACPCancel(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "cancelled turn", turnEnded("cancelled", 1))
	// State waits for the turn's end, which starts any queued prompt.
	if st := e.sched.acp.session(run).State(); st.TurnInFlight || st.Queued != 0 {
		t.Fatalf("after the turn's end: turn in flight %v, queued %d; want neither", st.TurnInFlight, st.Queued)
	}
	if n := sentTimes(t, e, run, body); n != 1 {
		t.Fatalf("the agent got %q %d times, want once", body, n)
	}
}

func TestDeliverNowSteersAQueuedRoomMessageIntoTheTurnOnce(t *testing.T) {
	t.Parallel()
	const body = "deliver me now"
	e, run, send := queuedRoomMessage(t, body, nil)
	r, err := send(body, true)
	if err != nil || r.Outcome != acphost.OutcomeInjected || r.Message.State != store.RoomMessageSent || r.Message.AgentDelivery != store.AgentDelivered {
		t.Fatalf("deliver now = %+v, %v; want injected and delivered", r, err)
	}
	if n := sentTimes(t, e, run.ID, body); n != 1 {
		t.Fatalf("the agent got the message %d times, want once", n)
	}
	r, err = send(body, true)
	if err != nil || r.Message.AgentDelivery != store.AgentDelivered || r.Outcome != "" {
		t.Fatalf("deliver now again = %+v, %v; want the delivered row, nothing sent", r, err)
	}
	endTurnSendsNothing(t, e, run.ID, body)
}

func TestARepeatWithoutSteerLeavesTheMessageQueued(t *testing.T) {
	t.Parallel()
	const body = "wait for the turn"
	e, run, send := queuedRoomMessage(t, body, nil)
	r, err := send(body, false)
	if err != nil || r.Outcome != "" || r.Message.AgentDelivery != store.AgentQueued {
		t.Fatalf("repeat = %+v, %v; want the queued row", r, err)
	}
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the message %d times before the turn ended", n)
	}
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the message taken at the turn's end", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), r.Message.ID)
		return err == nil && m.AgentDelivery == store.AgentDelivered
	})
	if n := sentTimes(t, e, run.ID, body); n != 1 {
		t.Fatalf("the agent got the message %d times, want once", n)
	}
}

// A repeat with steer that cannot deliver the message now sends nothing and
// answers, as the observation it was, with the stored queued row and why.
func TestDeliverNowThatSendsNothingAnswersWithTheQueuedRow(t *testing.T) {
	t.Parallel()
	ctl := control.New(control.Config{})
	for _, tc := range []struct {
		name    string
		fixture func(*acpRuntime)
		opts    []func(*collab.Config)
		change  func(t *testing.T, e *testEnv, run *domain.Run)
		reason  string
	}{
		{name: "protected", reason: "protected sessions do not accept steering requests", change: func(t *testing.T, e *testEnv, run *domain.Run) {
			if _, err := e.db.SetRunProtectedAndCancelQueuedSteerRequests(t.Context(), run.ID, true, e.member.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "not in control", reason: "only the member in control", opts: []func(*collab.Config){func(cfg *collab.Config) { cfg.Control = ctl }},
			change: func(t *testing.T, _ *testEnv, run *domain.Run) {
				if _, _, err := ctl.Acquire(string(run.ID), "someone-else", "their-session", false); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "no steering", reason: acphost.ErrNoSteering.Error(), fixture: func(rt *acpRuntime) {
			rt.fixture.Initialize = bytes.Replace(rt.fixture.Initialize, []byte(`"supported": true`), []byte(`"supported": false`), 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := "deliver now, " + tc.name
			e, run, send := queuedRoomMessage(t, body, tc.fixture, tc.opts...)
			if tc.change != nil {
				tc.change(t, e, run)
			}
			r, err := send(body, true)
			if err != nil || r.Message.State != store.RoomMessageSent || r.Message.AgentDelivery != store.AgentQueued || r.Outcome != "" || !strings.Contains(r.NotDelivered, tc.reason) {
				t.Fatalf("deliver now = %+v, %v; want the queued row, no outcome, not delivered for %q", r, err, tc.reason)
			}
			if n := sentTimes(t, e, run.ID, body); n != 0 {
				t.Fatalf("the agent got the message %d times", n)
			}
		})
	}
}

func TestConcurrentDeliverNowDeliversOnce(t *testing.T) {
	t.Parallel()
	const body = "only once please"
	e, run, send := queuedRoomMessage(t, body, nil)
	var wg sync.WaitGroup
	results := make([]collab.Result, 3)
	errs := make([]error, 3)
	for i := range results {
		wg.Go(func() { results[i], errs[i] = send(body, true) })
	}
	wg.Wait()
	injected := 0
	for i, r := range results {
		if errs[i] != nil || r.Message.AgentDelivery != store.AgentDelivered {
			t.Fatalf("call %d = %+v, %v; want the delivered row", i, r, errs[i])
		}
		if r.Outcome == acphost.OutcomeInjected {
			injected++
		}
	}
	if injected != 1 {
		t.Fatalf("%d calls steered the message, want one", injected)
	}
	endTurnSendsNothing(t, e, run.ID, body)
}

// Deliver now and the turn's end race for the message: whichever takes it,
// the agent gets it once.
func TestDeliverNowRacingTheTurnsEndDeliversOnce(t *testing.T) {
	t.Parallel()
	const body = "race the end"
	e, run, send := queuedRoomMessage(t, body, nil)
	done := make(chan error, 1)
	go func() {
		_, err := send(body, true)
		done <- err
	}()
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("deliver now: %v", err)
	}
	var id string
	waitFor(t, "the message delivered", func() bool {
		r, err := send(body, false)
		id = r.Message.ID
		return err == nil && r.Message.AgentDelivery == store.AgentDelivered
	})
	waitItems(t, e.sched, run.ID, "cancelled turn", turnEnded("cancelled", 1))
	waitFor(t, "the agent idle", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })
	if n := sentTimes(t, e, run.ID, body); n != 1 {
		t.Fatalf("the agent got message %s %d times, want once", id, n)
	}
}

// A paused run's frozen agent cannot answer a steer: deliver now sends
// nothing and leaves the message queued, and after the resume the turn's
// end delivers it once.
func TestDeliverNowLeavesAPausedRunsMessageQueued(t *testing.T) {
	t.Parallel()
	const body = "after the pause ends"
	e, run, send := queuedRoomMessage(t, body, nil)
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if b := e.sched.QueuedBehindTurn(run.ID); len(b) != 1 || b[0].Steerable {
		t.Fatalf("queue of the paused run = %+v, want the message, not steerable", b)
	}
	r, err := send(body, true)
	if err != nil || r.Message.AgentDelivery != store.AgentQueued || r.Outcome != "" || !strings.Contains(r.NotDelivered, "the session is paused") {
		t.Fatalf("deliver now = %+v, %v; want the queued row, not delivered because the session is paused", r, err)
	}
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the message %d times while paused", n)
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the message delivered as the next turn", func() bool {
		r, err := send(body, false)
		return err == nil && r.Message.AgentDelivery == store.AgentDelivered
	})
	waitFor(t, "the agent idle", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })
	if n := sentTimes(t, e, run.ID, body); n != 1 {
		t.Fatalf("the agent got the message %d times, want once", n)
	}
}
