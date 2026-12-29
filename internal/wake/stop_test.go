package wake

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var errDisk = errors.New("database is locked")

// holdWrites are the writes that hold a member's wakes without a call to
// Cancel, each with the end its wake gets.
func (h *harness) holdWrites() map[string]struct {
	do     func()
	state  string
	reason string
} {
	type end = struct {
		do     func()
		state  string
		reason string
	}
	w := h.storeWrites()
	out := map[string]end{
		"pause":  {w["pause"], store.WakeCancelled, "you paused your Assistant"},
		"off":    {w["off"], store.WakeCancelled, "you turned the Assistant off"},
		"revoke": {w["revoke"], store.WakeCancelled, "you revoked the grant in workspace other"},
	}
	hold := store.WakeHold{Member: h.member, Reason: store.WakeHoldSignedOut, Agent: "claude", Error: "no sign-in for claude", Since: t0}
	out["hold"] = end{func() {
		if err := h.db.HoldWakes(h.ctx, hold); err != nil {
			h.t.Error(err)
		}
	}, store.WakeSkipped, memberevent.HoldText(&hold)}
	out["signed out"] = end{func() { h.agents.set("claude", nil) }, store.WakeFailed, memberevent.HoldText(&hold)}
	out["held off"] = end{func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		since := h.now
		h.heldSince = &since
	}, store.WakeSkipped, "held since you turned the Assistant off: review what resumes in Settings → Assistant, then choose Resume these"}
	return out
}

func TestAHoldWrittenAfterTheChecksSendsNothing(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"pack", "sent"} {
		for _, write := range []string{"pause", "off", "revoke", "hold", "signed out", "held off"} {
			t.Run(step+"/"+write, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				need := h.question()
				end := h.holdWrites()[write]
				do := sync.OnceFunc(end.do)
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
				if cause, ok := causes[write]; ok {
					h.cancel(cause)
				}
				wk := h.lastWake()
				if wk.State != end.state || wk.EndReason != end.reason {
					t.Fatalf("wake = %s %q; want %s %q", wk.State, wk.EndReason, end.state, end.reason)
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

func TestARevokeAfterABusyClaimHoldsTheWakeAcrossARestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
	h.tick()
	if w := h.lastWake(); w.State != store.WakeClaimed {
		t.Fatalf("wake = %s; want claimed while busy", w.State)
	}
	h.storeWrites()["revoke"]()
	h.c = h.consumer()
	if err := h.c.Recover(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.runner.run = nil
	calls := h.runner.calls()
	h.tick()
	if w := h.lastWake(); w.State != store.WakeCancelled || w.EndReason != "you revoked the grant in workspace other" || h.runner.calls() != calls {
		t.Fatalf("wake = %s %q, %d more turns; want cancelled by the revoke before any turn", w.State, w.EndReason, h.runner.calls()-calls)
	}
	if h.runner.prompts() != 0 || h.charges() != 0 || h.event(need).State != store.MemberEventInbox {
		t.Fatalf("prompts %d, charges %d, event %s; want nothing sent, the need in the inbox", h.runner.prompts(), h.charges(), h.event(need).State)
	}
}

func TestCancelEndsABusyClaimAtOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
	h.tick()
	h.writes()["pause"]()
	if w := h.lastWake(); w.State != store.WakeCancelled || w.EndReason != "you paused your Assistant" {
		t.Fatalf("wake = %s %q; want cancelled by the Pause", w.State, w.EndReason)
	}
	h.runner.run = nil
	h.tick()
	if h.runner.prompts() != 0 || h.event(need).State != store.MemberEventInbox {
		t.Fatalf("prompts %d, event %s; want nothing sent, the need in the inbox", h.runner.prompts(), h.event(need).State)
	}
}

// lingerRun makes every turn send, then, once cancelled, keep running
// until exit closes, as a one-off that takes time to stop.
func (h *harness) lingerRun() (<-chan Spec, chan struct{}) {
	sent := make(chan Spec, 4)
	exit := make(chan struct{})
	h.runner.mu.Lock()
	defer h.runner.mu.Unlock()
	h.runner.run = func(ctx context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		sent <- spec
		<-ctx.Done()
		<-exit
		return Result{Agent: "claude", Ended: EndedCancelled}, nil
	}
	return sent, exit
}

func TestACancelledWakeEndsOnlyAfterItsOneOffStops(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	sent, exit := h.lingerRun()
	h.startTick()
	<-sent
	h.writes()["pause"]()
	if w := h.lastWake(); w.State != store.WakeRunning || w.StopState != store.WakeCancelled {
		t.Fatalf("wake while its one-off runs = %s, stop %q; want running with the cancel recorded", w.State, w.StopState)
	}
	close(exit)
	h.c.Wait()
	if w := h.lastWake(); w.State != store.WakeCancelled || w.EndReason != "you paused your Assistant" {
		t.Fatalf("wake = %s %q; want cancelled by the Pause", w.State, w.EndReason)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
}

func TestTheBreakerEndsTheWakeOnlyAfterItsOneOffStops(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	exit := make(chan struct{})
	var got []bool
	h.runner.run = func(ctx context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		for range 4 {
			stopped, err := h.c.NoteCall(context.Background(), spec.Batch, store.WakeTry{Method: "run.inject", Outcome: store.WakeCallParked}, "")
			if err != nil {
				t.Error(err)
			}
			got = append(got, stopped)
		}
		if w := h.lastWake(); w.State != store.WakeRunning {
			t.Errorf("wake before its one-off stopped = %s; want running", w.State)
		}
		<-ctx.Done()
		close(exit)
		return Result{Agent: "claude", Ended: EndedCancelled}, nil
	}
	h.tick()
	<-exit
	if len(got) != 4 || got[0] || got[1] || !got[2] || !got[3] {
		t.Fatalf("stopped after each call = %v; want the third and every later call refused", got)
	}
	w := h.lastWake()
	if w.State != store.WakeStopped || w.EndReason != "stopped after 3 steps in a row needed you" || w.Stopped != 3 {
		t.Fatalf("wake = %s %q after %d; want stopped at the third", w.State, w.EndReason, w.Stopped)
	}
	if st := h.status().Stopped; len(st) != 1 {
		t.Fatalf("stopped items = %+v; want one", st)
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
}

func TestARestartEndsAStoppedWakeAsItsStopSays(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, state, reason string
		stop                func(h *harness, batch string)
	}{
		{"cancel", store.WakeCancelled, "you paused your Assistant", func(h *harness, _ string) {
			if _, err := h.db.CancelMemberWakes(h.ctx, h.member, "you paused your Assistant", h.clock()); err != nil {
				h.t.Fatal(err)
			}
		}},
		{"breaker", store.WakeStopped, "stopped after 3 steps in a row needed you", func(h *harness, batch string) {
			for range 3 {
				if _, err := h.db.NoteWakeCall(h.ctx, batch, store.WakeTry{Method: "run.inject", Outcome: store.WakeCallParked}, ""); err != nil {
					h.t.Fatal(err)
				}
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			need := h.question()
			batch := h.leaveIn(store.WakeRunning, "exec-1", need)
			c.stop(h, batch)
			h.c = h.consumer()
			if err := h.c.Recover(h.ctx); err != nil {
				t.Fatal(err)
			}
			w, err := h.db.GetWake(h.ctx, batch)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.runner.stopped) != 1 || w.State != c.state || w.EndReason != c.reason {
				t.Fatalf("stopped execs %q, wake %s %q; want the exec stopped and the wake %s %q", h.runner.stopped, w.State, w.EndReason, c.state, c.reason)
			}
			if e := h.event(need); e.State != store.MemberEventInbox {
				t.Fatalf("event = %s; want the inbox, not another try", e.State)
			}
		})
	}
}

// crash leaves every turn h's consumer runs at the point it has sent, as
// a server that stops there would: it cancels the context the turns run in
// and waits for them.
func (h *harness) crash(turns int) {
	h.t.Helper()
	sent, _ := h.blockRun()
	ctx, stop := context.WithCancel(h.ctx)
	h.advance(3 * time.Minute)
	if err := h.rec.CloseBatches(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	if err := h.c.Tick(ctx); err != nil {
		h.t.Fatal(err)
	}
	for range turns {
		<-sent
	}
	stop()
	h.c.Wait()
	h.runner.mu.Lock()
	h.runner.run = nil
	h.runner.mu.Unlock()
}

func TestAShutdownLeavesTheTurnForTheNextStart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.crash(1)
	w := h.lastWake()
	if w.State != store.WakeRunning || w.EndReason != "" {
		t.Fatalf("wake after the shutdown = %s %q; want left running for the next start", w.State, w.EndReason)
	}
	if e := h.event(need); e.State != store.MemberEventWoken {
		t.Fatalf("event after the shutdown = %s; want still with its wake", e.State)
	}
	h.c = h.consumer()
	if err := h.c.Recover(h.ctx); err != nil {
		t.Fatal(err)
	}
	if w = h.lastWake(); w.State != store.WakeInterrupted || w.EndReason != "the server restarted during this turn; it was not sent again" {
		t.Fatalf("wake after the restart = %s %q; want interrupted", w.State, w.EndReason)
	}
	if e := h.event(need); e.State != store.MemberEventOpen {
		t.Fatalf("event after the restart = %s; want open for another wake", e.State)
	}
}

func TestRecoverEndsEveryWakeItCanAndRetriesTheRest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	bob, bobRun := h.teammate()
	h.question()
	h.questionOf(bob, bobRun, "blocking")
	h.crash(2)
	live, err := h.db.LiveWakes(h.ctx)
	if err != nil || len(live) != 2 {
		t.Fatalf("live wakes = %d, %v; want both left running", len(live), err)
	}
	// The first wake Recover reads cannot be stopped.
	first, second := live[0], live[1]
	runs := map[domain.MemberID]*domain.Run{h.member: h.run, bob: bobRun}
	var broken sync.Mutex
	stuck := true
	h.runner.stop = func(identity string) error {
		broken.Lock()
		defer broken.Unlock()
		if stuck && identity == "exec-"+first.BatchID {
			return errors.New("docker: the daemon is not running")
		}
		return nil
	}
	h.c = h.consumer()
	if err = h.c.Recover(h.ctx); err == nil {
		t.Fatal("Recover = nil; want the stop that failed")
	}
	if w := h.wakesOf(second.Member)[0]; w.State != store.WakeInterrupted {
		t.Fatalf("the second wake = %s; want interrupted despite the first one's failure", w.State)
	}
	h.questionOf(first.Member, runs[first.Member], "blocking")
	h.tickThrough()
	if w := h.wakesOf(first.Member); len(w) != 1 || w[0].State != store.WakeRunning {
		t.Fatalf("wakes = %d, first %s; want only the one left running while its stop fails", len(w), w[0].State)
	}
	broken.Lock()
	stuck = false
	broken.Unlock()
	h.tick()
	h.tick()
	w := h.wakesOf(first.Member)
	if len(w) < 2 || w[0].State != store.WakeInterrupted {
		t.Fatalf("wakes = %d, first %s; want the old one interrupted, then new ones", len(w), w[0].State)
	}
	for _, later := range w[1:] {
		if later.State != store.WakeDone {
			t.Fatalf("a later wake = %s; want done", later.State)
		}
	}
}

// failOnce makes step fail the next time it runs.
func (h *harness) failOnce(step string) {
	var once sync.Once
	h.st.failing(func(s string) error {
		var err error
		if s == step {
			once.Do(func() { err = errors.New("database is locked") })
		}
		return err
	})
}

// stops counts the exec stops the runner is asked for.
func (h *harness) stops() *atomic.Int32 {
	var n atomic.Int32
	h.runner.stop = func(string) error {
		n.Add(1)
		return nil
	}
	return &n
}

func TestARecoveryWhoseReadFailedIsTriedAgainAtTheNextTick(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.crash(1)
	stops := h.stops()
	h.c = h.consumer()
	h.failOnce("live")
	if err := h.c.Recover(h.ctx); err == nil {
		t.Fatal("Recover = nil; want the failed read")
	}
	h.tickThrough()
	if w := h.lastWake(); w.State != store.WakeInterrupted || stops.Load() != 1 {
		t.Fatalf("wake = %s, %d stops; want the old turn stopped and interrupted", w.State, stops.Load())
	}
	h.question()
	h.tick()
	if w := h.lastWake(); w.State != store.WakeDone {
		t.Fatalf("next wake = %s; want done without another restart", w.State)
	}
}

func TestARetriedRecoveryStopsTheExecOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.crash(1)
	stops := h.stops()
	h.c = h.consumer()
	h.failOnce("end")
	if err := h.c.Recover(h.ctx); err == nil {
		t.Fatal("Recover = nil; want the failed end")
	}
	h.tickThrough()
	if w := h.lastWake(); w.State != store.WakeInterrupted || stops.Load() != 1 {
		t.Fatalf("wake = %s, %d stops; want interrupted after one stop", w.State, stops.Load())
	}
}

func TestAnEndThatFailsIsRetriedBeforeTheMemberWakesAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		step string
		run  func(context.Context, Spec) (Result, error)
	}{
		{"end", nil},
		{"requeue", func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }},
	} {
		t.Run(c.step, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.question()
			h.runner.run = c.run
			h.st.failing(func(step string) error {
				if step == c.step {
					return errDisk
				}
				return nil
			})
			h.tickThrough()
			h.question()
			h.tickThrough()
			if n := len(h.wakes()); n != 1 || h.runner.calls() != 1 {
				t.Fatalf("wakes %d, turns %d; want no new wake while the first is not ended", n, h.runner.calls())
			}
			if w := h.wakes()[0]; w.State != store.WakeStarting && w.State != store.WakeRunning {
				t.Fatalf("wake = %s; want still live", w.State)
			}
			h.st.failing(nil)
			h.runner.run = nil
			h.tick()
			if w := h.wakes()[0]; w.State != store.WakeDone {
				t.Fatalf("wake after the store recovered = %s; want done", w.State)
			}
		})
	}
}

func TestAHoldIsRecordedBeforeItsPush(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(h *harness)
		topic string
	}{
		{"usage limit", func(h *harness) {
			h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
				if err := h.runner.send(spec); err != nil {
					return Result{}, err
				}
				return Result{Agent: "claude", Ended: EndedUsageLimit, Error: "rate_limit_error"}, nil
			}
		}, push.TopicWakeUsageLimit},
		{"signed out", func(h *harness) { h.agents.set("claude", nil) }, push.TopicWakeSignedOut},
		{"start failed", func(h *harness) {
			h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, errStartFailed }
		}, push.TopicWakeStartFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			c.setup(h)
			h.notify.mu.Lock()
			h.notify.fail = errors.New("push: the service is unreachable")
			h.notify.mu.Unlock()
			need := h.question()
			h.tickThrough()
			if w := h.lastWake(); w.State == store.WakeRunning || w.State == store.WakeStarting || w.State == store.WakeClaimed {
				t.Fatalf("wake = %s; want ended though its push failed", w.State)
			}
			if e := h.event(need); e.State == store.MemberEventWoken {
				t.Fatalf("event = %s; want released though its push failed", e.State)
			}
			h.notify.mu.Lock()
			h.notify.fail = nil
			h.notify.mu.Unlock()
			h.advance(time.Minute)
			if err := h.c.Tick(h.ctx); err != nil {
				t.Fatal(err)
			}
			h.c.Wait()
			if err := h.c.Tick(h.ctx); err != nil {
				t.Fatal(err)
			}
			h.c.Wait()
			if n := h.notify.count(c.topic); n != 1 {
				t.Fatalf("%s pushes = %d; want the one that failed, sent once at the next tick", c.topic, n)
			}
		})
	}
}

func TestABudgetWarningIsSentAfterTheTurnAndNotLost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for i := range 79 {
		c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: "old-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), At: h.clock()}
		if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
			t.Fatal(err)
		}
	}
	h.notify.mu.Lock()
	h.notify.fail = errors.New("push: the service is unreachable")
	h.notify.mu.Unlock()
	h.question()
	h.tickThrough()
	if h.runner.prompts() != 1 || h.lastWake().State != store.WakeDone {
		t.Fatalf("prompts %d, wake %s; want the 80th wake sent and done though its push failed", h.runner.prompts(), h.lastWake().State)
	}
	h.notify.mu.Lock()
	h.notify.fail = nil
	h.notify.mu.Unlock()
	if err := h.c.Tick(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	if n := h.notify.count(push.TopicWakeBudgetWarn); n != 1 {
		t.Fatalf("warnings = %d; want the failed one sent at the next tick", n)
	}
}

// charge79 charges 79 earlier wakes of the member at the clock's time.
func (h *harness) charge79() {
	h.t.Helper()
	for i := range 79 {
		c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: fmt.Sprintf("old-%d", i), At: h.clock()}
		if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
			h.t.Fatal(err)
		}
	}
}

func TestTheWarningAndAUsageLimitOfOneTurnBothGoAfterIt(t *testing.T) {
	t.Parallel()
	t.Run("a turn that ends at once", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.charge79()
		h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
			if err := h.runner.send(spec); err != nil {
				return Result{}, err
			}
			return Result{Agent: "claude", Ended: EndedUsageLimit, Error: "rate_limit_error"}, nil
		}
		h.question()
		h.tickThrough()
		h.tickThrough()
		if h.notify.count(push.TopicWakeBudgetWarn) != 1 || h.notify.count(push.TopicWakeUsageLimit) != 1 {
			t.Fatalf("pushes = %+v; want the warning and the usage limit once each", h.notify.sent)
		}
	})
	t.Run("a tick during the turn", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.charge79()
		sent, release := h.blockRun()
		h.question()
		h.startTick()
		<-sent
		if err := h.c.Tick(h.ctx); err != nil {
			t.Fatal(err)
		}
		if n := h.notify.total(); n != 0 {
			t.Fatalf("pushes during the turn = %+v; want none before it ends", h.notify.sent)
		}
		release()
		h.c.Wait()
		h.tick()
		if n := h.notify.count(push.TopicWakeBudgetWarn); n != 1 {
			t.Fatalf("warnings = %d; want one after the turn", n)
		}
	})
}

func TestAWarningSaysTheCountOfItsSend(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.charge79()
	h.notify.mu.Lock()
	h.notify.fail = errors.New("push: the service is unreachable")
	h.notify.mu.Unlock()
	h.question()
	h.tickThrough()
	h.notify.mu.Lock()
	h.notify.fail = nil
	h.notify.mu.Unlock()
	h.advance(store.BudgetWindow)
	h.tick()
	h.notify.mu.Lock()
	defer h.notify.mu.Unlock()
	if len(h.notify.sent) != 1 || h.notify.sent[0].Body != push.WakeBudgetWarning(80, 100).Body {
		t.Fatalf("pushes = %+v; want the warning for 80 of 100", h.notify.sent)
	}
}

func TestAPushIsNotRepeatedWhenItsRecordFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"note", "pushed"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.agents.set("claude", nil)
			h.failOnce(step)
			h.question()
			h.tickThrough()
			h.tickThrough()
			h.tickThrough()
			if n := h.notify.count(push.TopicWakeSignedOut); n != 1 {
				t.Fatalf("sign-in pushes = %d; want one", n)
			}
		})
	}
}

func TestAHoldAndItsPushOutliveAClaimThatFailed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agents.set("claude", nil)
	h.failOnce("claim")
	need := h.question()
	h.tickThrough()
	h.c = h.consumer()
	h.tickThrough()
	if e := h.event(need); e.State != store.MemberEventInbox || h.notify.count(push.TopicWakeSignedOut) != 1 {
		t.Fatalf("event %s, sign-in pushes %d; want the inbox and one push", e.State, h.notify.count(push.TopicWakeSignedOut))
	}
}

func TestEventsRecordedWithTheSwitchOffWakeOncePerSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.db.SetGrant(h.ctx, store.GrantChange{Member: h.member, Workspace: h.ws.ID, Capabilities: []store.GrantCapability{store.CapAnswerQuestions},
		Writer: store.GrantWriter{By: h.member, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	other := h.session(h.member)
	h.rec.Wake = false
	h.question()
	h.questionOf(h.member, other, "blocking")
	h.rec.Wake = true
	for range 3 {
		h.tick()
	}
	trees := map[domain.RunID]bool{}
	for _, s := range h.runner.specs {
		if s.Level != "outside" {
			t.Fatalf("spec = %+v; want an event recorded with no level read at outside", s)
		}
		trees[s.TreeRoot] = true
	}
	if len(h.runner.specs) != 2 || !trees[h.run.ID] || !trees[other.ID] {
		t.Fatalf("specs = %+v; want one wake per session", h.runner.specs)
	}
	for _, o := range h.contexts.opened {
		if o.level != "outside" || o.tree == "" {
			t.Fatalf("context opened = %+v; want outside with its tree", o)
		}
	}
}

func TestAnEndOfAnEarlierTryEndsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, errStartFailed }
	h.st.failing(func(step string) error {
		if step == "end" {
			return errDisk
		}
		return nil
	})
	h.tickThrough()
	batch := h.lastWake().BatchID
	if err := h.db.RequeueWake(h.ctx, batch, 1, h.clock()); err != nil {
		t.Fatal(err)
	}
	second, err := h.db.StartWake(h.ctx, batch, h.clock(), 100)
	if err != nil || second.Attempt != 2 {
		t.Fatalf("second start = %+v, %v; want try 2", second, err)
	}
	h.st.failing(nil)
	h.runner.run = nil
	h.tick()
	w := h.lastWake()
	if w.State != store.WakeStarting || w.Attempt != 2 || h.charges() != 1 || h.event(need).State != store.MemberEventWoken {
		t.Fatalf("wake = %s try %d, charges %d, event %s; want try 2 still starting with its charge", w.State, w.Attempt, h.charges(), h.event(need).State)
	}
}
