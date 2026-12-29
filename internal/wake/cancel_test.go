package wake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// writes are the store writes that cancel a member's wake, each followed
// by the server's call to Cancel. The revoke is in a workspace the batch
// does not name.
func (h *harness) writes() map[string]func() {
	out := map[string]func(){}
	for name, w := range h.storeWrites() {
		out[name] = func() {
			w()
			h.cancel(causes[name])
		}
	}
	return out
}

var causes = map[string]error{"pause": ErrPaused, "off": ErrTurnedOff, "revoke": Revoked("other")}

// storeWrites are the writes of writes without the call to Cancel.
func (h *harness) storeWrites() map[string]func() {
	return map[string]func(){
		"pause": func() {
			if _, err := h.db.PauseDelegates(h.ctx, h.member, store.GrantWriter{By: h.member, Via: "cli"}); err != nil {
				h.t.Error(err)
			}
		},
		"off": func() {
			if err := h.db.PutAssistantSettings(h.ctx, h.member, store.AssistantSettings{Off: true}); err != nil {
				h.t.Error(err)
			}
		},
		"revoke": func() {
			other := &domain.Workspace{Name: "other"}
			if err := h.db.CreateWorkspace(h.ctx, other); err != nil {
				h.t.Error(err)
			}
			w := store.GrantWriter{By: h.member, Via: "cli"}
			if _, err := h.db.SetGrant(h.ctx, store.GrantChange{Member: h.member, Workspace: other.ID, Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: w}); err != nil {
				h.t.Error(err)
			}
			if _, err := h.db.RevokeGrant(h.ctx, h.member, other.ID, w); err != nil {
				h.t.Error(err)
			}
		},
	}
}

func (h *harness) cancel(cause error) {
	if err := h.c.Cancel(h.ctx, h.member, cause); err != nil {
		h.t.Error(err)
	}
}

func TestPauseCancelsRunningWake(t *testing.T) {
	t.Parallel()
	testCancelsRunningWake(t, "pause", "you paused your Assistant")
}

func TestRevokeCancelsWakeReadingThatWorkspace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	w := store.GrantWriter{By: h.member, Via: "cli"}
	if _, err := h.db.SetGrant(h.ctx, store.GrantChange{Member: h.member, Workspace: h.ws.ID, Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: w}); err != nil {
		t.Fatal(err)
	}
	need := h.question()
	sent, _ := h.blockRun()
	h.startTick()
	<-sent
	if _, err := h.db.RevokeGrant(h.ctx, h.member, h.ws.ID, w); err != nil {
		t.Fatal(err)
	}
	h.cancel(Revoked(h.ws.Name))
	h.c.Wait()
	if wk := h.lastWake(); wk.State != store.WakeCancelled || wk.EndReason != "you revoked the grant in workspace proj" {
		t.Fatalf("wake = %s %q; want cancelled by the revoke", wk.State, wk.EndReason)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
}

func TestOffCancelsRunningWake(t *testing.T) {
	t.Parallel()
	testCancelsRunningWake(t, "off", "you turned the Assistant off")
}

func testCancelsRunningWake(t *testing.T, write, reason string) {
	h := newHarness(t)
	need := h.question()
	sent, _ := h.blockRun()
	h.startTick()
	<-sent
	h.writes()[write]()
	h.c.Wait()
	wk := h.lastWake()
	if wk.State != store.WakeCancelled || wk.EndReason != reason {
		t.Fatalf("wake = %s %q; want cancelled with %q", wk.State, wk.EndReason, reason)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
	if h.charges() != 1 || h.runner.prompts() != 1 {
		t.Fatalf("charges %d, prompts %d; a sent wake keeps its one charge", h.charges(), h.runner.prompts())
	}
}

func TestACancelNotRecordedStillStopsTheTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	sent, _ := h.blockRun()
	h.startTick()
	<-sent
	h.storeWrites()["pause"]()
	h.st.failing(func(step string) error {
		if step == "cancel" {
			return errors.New("disk full")
		}
		return nil
	})
	if err := h.c.Cancel(h.ctx, h.member, ErrPaused); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("cancel = %v; want the store's error", err)
	}
	stopped := make(chan struct{})
	go func() {
		h.c.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn still runs after the cancel")
	}
	if wk := h.lastWake(); wk.State != store.WakeCancelled || wk.EndReason != "you paused your Assistant" {
		t.Fatalf("wake = %s %q; want the turn stopped and the wake cancelled", wk.State, wk.EndReason)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
}

func TestStopEndsARunningWake(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		return Result{Agent: "claude", Ended: EndedCancelled}, nil
	}
	h.tick()
	if wk := h.lastWake(); wk.State != store.WakeCancelled || wk.EndReason != "you stopped this turn" {
		t.Fatalf("wake = %s %q; want cancelled by Stop", wk.State, wk.EndReason)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
}

func TestPauseOrRevokeAtEveryStepCancelsTheWake(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"claim", "start", "pack", "sent"} {
		for _, write := range []string{"pause", "off", "revoke"} {
			t.Run(step+"/"+write, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				need := h.question()
				do := sync.OnceFunc(h.writes()[write])
				if step == "sent" {
					h.runner.beforeSent = do
				} else {
					h.st.before = func(s string) {
						if s == step {
							do()
						}
					}
				}
				h.tick()
				wk := h.lastWake()
				if wk.State != store.WakeCancelled && wk.State != store.WakeSkipped {
					t.Fatalf("wake = %s %q; want cancelled or skipped", wk.State, wk.EndReason)
				}
				if h.runner.prompts() != 0 || wk.SentAt != nil || h.charges() != 0 {
					t.Fatalf("prompts %d, sent %v, charges %d; want nothing sent or charged", h.runner.prompts(), wk.SentAt, h.charges())
				}
				if e := h.event(need); e.State != store.MemberEventInbox {
					t.Fatalf("event = %s; want the inbox", e.State)
				}
			})
		}
	}
}

// calls makes each turn send, then make calls with outcomes, stopping when
// the consumer stops the wake.
func (h *harness) calls(outcomes ...string) {
	h.runner.mu.Lock()
	defer h.runner.mu.Unlock()
	h.runner.run = func(ctx context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		for i, o := range outcomes {
			stopped, err := h.c.NoteCall(context.Background(), spec.Batch, store.WakeTry{Method: "run.inject", Outcome: o, Reason: fmt.Sprintf("call %d", i)}, "")
			if err != nil {
				return Result{}, err
			}
			if stopped {
				break
			}
		}
		if ctx.Err() != nil {
			return Result{Agent: "claude", Ended: EndedCancelled}, nil
		}
		return Result{Agent: "claude", Ended: EndedDone}, nil
	}
}

func repeat(n int, outcomes ...string) []string {
	var out []string
	for range n {
		out = append(out, outcomes...)
	}
	return out
}

func TestThreeParkedOrRefusedCallsInARowEndTheWake(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.calls(store.WakeCallParked, store.WakeCallRefused, store.WakeCallParked, store.WakeCallParked)
	h.tick()
	wk := h.lastWake()
	if wk.State != store.WakeStopped || wk.EndReason != "stopped after 3 steps in a row needed you" || wk.Stopped != 3 {
		t.Fatalf("wake = %s %q after %d; want stopped at the third", wk.State, wk.EndReason, wk.Stopped)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
	st := h.status().Stopped
	want := "run.inject parked (call 0),run.inject refused (call 1),run.inject parked (call 2)"
	if len(st) != 1 || st[0].BatchID != wk.BatchID || st[0].RunID != string(h.run.ID) || strings.Join(st[0].Tried, ",") != want {
		t.Fatalf("stopped = %+v; want one item naming what was tried", st)
	}
	if err := h.db.SeeWake(h.ctx, h.member, wk.BatchID, h.clock()); err != nil {
		t.Fatal(err)
	}
	if st := h.status().Stopped; len(st) != 0 {
		t.Fatalf("stopped after it was seen = %+v", st)
	}
}

func TestTenParkedOrRefusedCallsEndTheWake(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.calls(repeat(11, store.WakeCallParked, store.WakeCallRead)...)
	h.tick()
	wk := h.lastWake()
	if wk.State != store.WakeStopped || wk.EndReason != "stopped after 10 steps needed you" || wk.Stopped != 10 || wk.ToolCalls != 19 {
		t.Fatalf("wake = %s %q after %d of %d calls; want stopped at the tenth park", wk.State, wk.EndReason, wk.Stopped, wk.ToolCalls)
	}
}

func TestRecordedPickDoesNotCountTowardTheBreaker(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.calls(repeat(3, store.WakeCallParked, store.WakeCallParked, store.WakeCallRecorded)...)
	h.tick()
	if wk := h.lastWake(); wk.State != store.WakeDone || wk.InRow != 0 || wk.Stopped != 6 {
		t.Fatalf("wake = %s, in a row %d, stopped %d; want done", wk.State, wk.InRow, wk.Stopped)
	}
}

func TestReadsAndPicksBreakTheParkStreak(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		outcomes []string
		state    string
		reason   string
	}{
		{"park read park recorded park", []string{store.WakeCallParked, store.WakeCallRead, store.WakeCallParked, store.WakeCallRecorded, store.WakeCallParked},
			store.WakeDone, ""},
		{"ten parks with reads between", repeat(10, store.WakeCallParked, store.WakeCallRead), store.WakeStopped, "stopped after 10 steps needed you"},
		{"three parks in a row", repeat(3, store.WakeCallParked), store.WakeStopped, "stopped after 3 steps in a row needed you"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.question()
			h.calls(c.outcomes...)
			h.tick()
			if wk := h.lastWake(); wk.State != c.state || (c.reason != "" && wk.EndReason != c.reason) {
				t.Fatalf("wake = %s %q; want %s %q", wk.State, wk.EndReason, c.state, c.reason)
			}
		})
	}
}

// TestRestartInEachWakeStateLosesNothingAndRepeatsNothing leaves a wake in
// each state, starts a new consumer on the same store, and runs it to the
// end.
func TestRestartInEachWakeStateLosesNothingAndRepeatsNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		state   string
		exec    string
		stopped bool
		want    string
		prompts int
	}{
		{state: "batch open", want: store.WakeDone, prompts: 1},
		{state: "batch closed", want: store.WakeDone, prompts: 1},
		{state: store.WakeClaimed, want: store.WakeDone, prompts: 1},
		{state: store.WakeStarting, stopped: true, want: store.WakeInterrupted, prompts: 1},
		{state: store.WakeStarting, exec: "exec-1", stopped: true, want: store.WakeInterrupted, prompts: 1},
		{state: store.WakeRunning, exec: "exec-1", stopped: true, want: store.WakeInterrupted, prompts: 1},
		{state: store.WakeDone, exec: "exec-1", want: store.WakeDone},
	} {
		t.Run(c.state+"/"+c.exec, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			need := h.question()
			batch := h.leaveIn(c.state, c.exec, need)
			h.c = h.consumer()
			if err := h.c.Recover(h.ctx); err != nil {
				t.Fatal(err)
			}
			if c.stopped != (len(h.runner.stopped) == 1) || (c.stopped && h.runner.stopped[0] != c.exec) {
				t.Fatalf("stopped execs = %q; want %q stopped: %v", h.runner.stopped, c.exec, c.stopped)
			}
			h.tick()
			h.tick()
			if batch != "" {
				wk, err := h.db.GetWake(h.ctx, batch)
				if err != nil {
					t.Fatal(err)
				}
				if wk.State != c.want {
					t.Fatalf("the wake left in %s ended %s; want %s", c.state, wk.State, c.want)
				}
				if c.state != store.WakeClaimed && h.runner.sent[batch] != 0 {
					t.Fatalf("the new consumer sent the prompt of %s again", c.state)
				}
			}
			if e := h.event(need); e.State != store.MemberEventWoken {
				t.Fatalf("event = %+v; want handled by the one wake that ran", e)
			}
			wakes := h.wakes()
			if h.charges() != len(chargedWakes(wakes)) || h.runner.prompts() != c.prompts {
				t.Fatalf("charges %d over %d wakes, %d prompts after the restart; want one charge a started wake and %d prompts",
					h.charges(), len(wakes), h.runner.prompts(), c.prompts)
			}
		})
	}
}

func chargedWakes(wakes []*store.Wake) []*store.Wake {
	var out []*store.Wake
	for _, w := range wakes {
		if w.StartedAt != nil {
			out = append(out, w)
		}
	}
	return out
}

// leaveIn puts the member's batch in state as a server that stopped there
// would leave it, and returns the batch, "" while it has no wake.
func (h *harness) leaveIn(state, exec, need string) string {
	h.t.Helper()
	if state == "batch open" {
		return ""
	}
	h.advance(3 * time.Minute)
	if err := h.rec.CloseBatches(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	batches, err := h.db.WakeBatches(h.ctx, h.member)
	if err != nil || len(batches) != 1 {
		h.t.Fatalf("batches = %v, %v", batches, err)
	}
	batch := batches[0].ID
	if state == "batch closed" {
		return ""
	}
	steps := []func() error{
		func() error { _, err := h.db.ClaimWake(h.ctx, batch, h.clock()); return err },
		func() error { _, err := h.db.StartWake(h.ctx, batch, h.clock(), 100); return err },
		func() error {
			if exec == "" {
				return nil
			}
			return h.db.RecordWakeExec(h.ctx, batch, 1, exec)
		},
		func() error { return h.db.MarkWakeSent(h.ctx, batch, 1, h.clock(), 10, store.WakePush{}) },
		func() error {
			_, err := h.db.EndWake(h.ctx, batch, h.clock(), store.WakeEnd{State: store.WakeDone, Ended: EndedDone, Unhandled: store.MemberEventInbox,
				Handled: []string{need}})
			return err
		},
	}
	n := map[string]int{store.WakeClaimed: 1, store.WakeStarting: 3, store.WakeRunning: 4, store.WakeDone: 5}[state]
	for _, step := range steps[:n] {
		if err := step(); err != nil {
			h.t.Fatal(err)
		}
	}
	return batch
}

func TestRestartStopsAStartingWakeWithNoExecIdentity(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	batch := h.leaveIn(store.WakeStarting, "", need)
	h.c = h.consumer()
	if err := h.c.Recover(h.ctx); err != nil {
		t.Fatal(err)
	}
	if len(h.runner.stopped) != 1 || h.runner.stopped[0] != "" {
		t.Fatalf("stopped = %q; want the member's Assistant containers removed", h.runner.stopped)
	}
	wk, err := h.db.GetWake(h.ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if wk.State != store.WakeInterrupted || wk.EndReason != "the server restarted during this turn; it was not sent again" || h.charges() != 1 {
		t.Fatalf("wake = %s %q, charges %d; want interrupted with its charge", wk.State, wk.EndReason, h.charges())
	}
	if e := h.event(need); e.State != store.MemberEventOpen || e.Attempts != 1 {
		t.Fatalf("event = %+v; want open again", e)
	}
}
