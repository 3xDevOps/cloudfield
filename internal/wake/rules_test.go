package wake

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// charge records n wake charges of h's member at at.
func (h *harness) charge(n int, at time.Time) {
	h.t.Helper()
	for range n {
		h.mu.Lock()
		h.n++
		ref := fmt.Sprintf("old-%d", h.n)
		h.mu.Unlock()
		if _, _, err := h.db.ChargeBudget(h.ctx, store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: ref, At: at}, 1000); err != nil {
			h.t.Fatal(err)
		}
	}
}

func TestBudgetPushesCountOnlySentWakes(t *testing.T) {
	t.Parallel()
	t.Run("a start a restart cut short", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.charge(78, h.clock())
		h.leaveIn(store.WakeStarting, "exec-1", h.question())
		h.c = h.consumer()
		if err := h.c.Recover(h.ctx); err != nil {
			t.Fatal(err)
		}
		h.tick()
		if n := h.notify.count(push.TopicWakeBudgetWarn); n != 0 || h.runner.prompts() != 1 {
			t.Fatalf("warnings %d after %d prompts; want none at 79 sent wakes", n, h.runner.prompts())
		}
		h.question()
		h.tick()
		if n := h.notify.count(push.TopicWakeBudgetWarn); n != 1 {
			t.Fatalf("warnings = %d; want one at the 80th sent wake", n)
		}
	})
	t.Run("a charge that expires during the start", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.charge(1, t0.Add(-store.BudgetWindow+4*time.Minute))
		h.charge(98, t0)
		h.question()
		h.st.before = func(step string) {
			if step == "pack" {
				h.advance(2 * time.Minute)
			}
		}
		h.tick()
		if h.runner.prompts() != 1 || h.notify.count(push.TopicWakeBudgetOver) != 0 || h.notify.count(push.TopicWakeBudgetWarn) != 1 {
			t.Fatalf("prompts %d, limit pushes %d, warnings %d; want the 99th sent wake to warn, not claim the limit",
				h.runner.prompts(), h.notify.count(push.TopicWakeBudgetOver), h.notify.count(push.TopicWakeBudgetWarn))
		}
	})
}

func TestAnEligibilityWithNoReasonStillRefusesTheWake(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.c = h.consumer(func(c *Config) { c.Eligible = refuseAll{} })
	need := h.question()
	h.tick()
	if h.runner.calls() != 0 || h.charges() != 0 || h.notify.total() != 0 {
		t.Fatalf("turns %d, charges %d, pushes %d; want none", h.runner.calls(), h.charges(), h.notify.total())
	}
	if hold, err := h.db.WakeHold(h.ctx, h.member); err != nil || hold != nil {
		t.Fatalf("hold = %+v, %v; want none", hold, err)
	}
	if w := h.lastWake(); w.State != store.WakeSkipped || h.event(need).State != store.MemberEventInbox {
		t.Fatalf("wake %s, event %s; want skipped, the need in the inbox", w.State, h.event(need).State)
	}
}

type refuseAll struct{}

func (refuseAll) Eligible(context.Context, domain.MemberID, domain.WorkspaceID) (memberevent.Eligibility, error) {
	return memberevent.Eligibility{}, nil
}

func TestACallOfAnUnknownOutcomeCannotContinueTheTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.calls(store.WakeCallParked, store.WakeCallParked, "", store.WakeCallRead)
	h.tick()
	if w := h.lastWake(); w.State != store.WakeStopped || w.ToolCalls != 3 {
		t.Fatalf("wake = %s after %d calls; want stopped at the unknown outcome", w.State, w.ToolCalls)
	}
}

func TestASignedOutHoldFollowsTheMemberToANewAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agents.set("claude", nil)
	h.question()
	h.tick()
	h.agents.set("codex", nil)
	h.tick()
	hold, err := h.db.WakeHold(h.ctx, h.member)
	if err != nil {
		t.Fatal(err)
	}
	if hold == nil || hold.Reason != store.WakeHoldSignedOut || hold.Agent != "codex" {
		t.Fatalf("hold = %+v; want signed out for codex", hold)
	}
	held := h.status().Held
	if len(held) != 1 || held[0].Reason != protocol.AssistantWakeHeldSignedOut || held[0].Text != memberevent.HoldText(hold) {
		t.Fatalf("held = %+v; want the codex sign-in named", held)
	}
}

func TestALateReleaseKeepsANewerUsageLimit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	until := t0.Add(time.Minute)
	if err := h.db.HoldWakes(h.ctx, store.WakeHold{Member: h.member, Reason: store.WakeHoldUsageLimit, Agent: "claude", Error: "limit", Since: t0.Add(-time.Hour),
		Until: &until}); err != nil {
		t.Fatal(err)
	}
	newer := t0.Add(2 * time.Hour)
	h.st.before = func(step string) {
		if step == "release" {
			if err := h.db.HoldWakes(h.ctx, store.WakeHold{Member: h.member, Reason: store.WakeHoldUsageLimit, Agent: "claude", Error: "limit",
				Since: t0.Add(time.Hour), Until: &newer}); err != nil {
				t.Error(err)
			}
		}
	}
	h.tick()
	hold, err := h.db.WakeHold(h.ctx, h.member)
	if err != nil {
		t.Fatal(err)
	}
	if hold == nil || hold.Until == nil || !hold.Until.Equal(newer) {
		t.Fatalf("hold = %+v; want the newer limit kept", hold)
	}
}

func TestOneMembersUnreadableSignInDoesNotHoldOthers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := h.db.HoldWakes(h.ctx, store.WakeHold{Member: h.member, Reason: store.WakeHoldSignedOut, Agent: "claude", Error: "no sign-in", Since: t0}); err != nil {
		t.Fatal(err)
	}
	h.agents.mu.Lock()
	h.agents.broken = h.member
	h.agents.mu.Unlock()
	bob, bobRun := h.teammate()
	h.questionOf(bob, bobRun, "blocking")
	h.tickThrough()
	if w := h.wakesOf(bob); len(w) != 1 || w[0].State != store.WakeDone {
		t.Fatalf("bob's wakes = %d; want one done despite ada's unreadable sign-in", len(w))
	}
}

func TestABusyMembersBatchesDoNotHideAnotherMembersDue(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for range dueLimit + 1 {
		h.questionOf(h.member, h.session(h.member), "blocking")
	}
	sent, release := h.blockRun()
	defer release()
	h.startTick()
	<-sent
	bob, bobRun := h.teammate()
	h.questionOf(bob, bobRun, "blocking")
	h.startTick()
	select {
	case s := <-sent:
		if s.Member != bob {
			t.Fatalf("turn of %s; want bob's", s.Member)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("bob's due batch was not woken behind ada's")
	}
	release()
	h.c.Wait()
}

func TestOneMembersUnreadableSignInBeforeManyBatchesDoesNotHideAnother(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for range dueLimit + 1 {
		h.questionOf(h.member, h.session(h.member), "blocking")
	}
	h.agents.mu.Lock()
	h.agents.broken = h.member
	h.agents.mu.Unlock()
	h.advance(time.Minute)
	bob, bobRun := h.teammate()
	h.questionOf(bob, bobRun, "blocking")
	h.tickThrough()
	if w := h.wakesOf(bob); len(w) != 1 || w[0].State != store.WakeDone {
		t.Fatalf("bob's wakes = %d; want one done on the first tick", len(w))
	}
}

func TestAFailedReadOfAttemptsStillBacksOff(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, errStartFailed }
	reads := 0
	h.st.failing(func(step string) error {
		if step != "pack" {
			return nil
		}
		reads++
		if reads == 6 {
			return errDisk
		}
		return nil
	})
	h.tick()
	h.advance(5*time.Minute - 3*time.Minute)
	h.tick()
	h.advance(10*time.Minute - 3*time.Minute)
	h.tickThrough()
	if w := h.wakes(); len(w) != 3 || w[2].State != store.WakeStarting {
		t.Fatalf("%d wakes; want the third one's end not yet recorded", len(w))
	}
	h.tick()
	if e := h.event(need); e.State != store.MemberEventOpen || e.Attempts != 3 {
		t.Fatalf("event = %s after %d attempts; want open after the third", e.State, e.Attempts)
	}
	retried := h.lastWake().EndedAt
	for h.clock().Before(retried.Add(20*time.Minute - 3*time.Minute)) {
		h.tick()
		if n := len(h.wakes()); n != 3 {
			t.Fatalf("a fourth try at %v; want none before 20 minutes", h.clock().Sub(*retried))
		}
	}
}

func TestANeedWaitingWithNoFailureSaysWhy(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.questionOf(h.member, h.run, "")
	h.advance(6 * time.Minute)
	f := h.status().Fault
	batches, err := h.db.WakeBatches(h.ctx, h.member)
	if err != nil || len(batches) != 1 {
		t.Fatalf("batches = %v, %v", batches, err)
	}
	if f == nil || f.Needs != 1 || f.Error != waitingText || f.NextTryAt == nil || !f.NextTryAt.Equal(batches[0].ClosesAt) {
		t.Fatalf("fault = %+v; want the need, why it waits and when its batch closes", f)
	}
}

func TestABusyFaultEndsWithItsClaim(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		end  func(h *harness)
	}{
		{"pause", func(h *harness) { h.writes()["pause"]() }},
		{"cut-off", func(h *harness) {
			h.advance(OldBatch)
			h.tick()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.question()
			h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
			h.tick()
			if f := h.status().Fault; f == nil || f.Error != ErrBusy.Error() {
				t.Fatalf("fault = %+v; want busy", f)
			}
			c.end(h)
			if w := h.lastWake(); w.State == store.WakeClaimed {
				t.Fatalf("wake = %s; want ended", w.State)
			}
			if f := h.status().Fault; f != nil && f.Error == ErrBusy.Error() {
				t.Fatalf("fault after the claim ended = %+v; want no busy", f)
			}
		})
	}
}

func TestABatchThatAgesPastTheHourDuringTheChecksIsSkipped(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.advance(3 * time.Minute)
	if err := h.rec.CloseBatches(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.advance(OldBatch - time.Second)
	h.st.before = func(step string) {
		if step == "claim" {
			h.advance(2 * time.Second)
		}
	}
	if err := h.c.Tick(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	w := h.lastWake()
	if w.State != store.WakeSkipped || h.runner.calls() != 0 || h.charges() != 0 {
		t.Fatalf("wake %s %q, turns %d, charges %d; want skipped as too old, nothing run or charged", w.State, w.EndReason, h.runner.calls(), h.charges())
	}
}

func TestAnUnseenStopStaysInTheStatusUntilSeen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.calls(store.WakeCallParked, store.WakeCallParked, store.WakeCallParked)
	h.tick()
	h.advance(Keep + 24*time.Hour)
	if st := h.status().Stopped; len(st) != 1 {
		t.Fatalf("stopped after %v = %+v; want the unseen item kept", Keep+24*time.Hour, st)
	}
}

func TestARestartRetriesOnlyTheNeedsNoTurnHandled(t *testing.T) {
	t.Parallel()
	for _, state := range []string{store.WakeStarting, store.WakeRunning} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			picked, parked, untouched := h.question(), h.question(), h.question()
			batch := h.leaveIn(state, "exec-1", picked)
			h.pick(batch, picked)
			h.pick(batch, parked)
			h.c = h.consumer()
			if err := h.c.Recover(h.ctx); err != nil {
				t.Fatal(err)
			}
			for need, want := range map[string]string{picked: store.MemberEventWoken, parked: store.MemberEventWoken, untouched: store.MemberEventOpen} {
				if e := h.event(need); e.State != want {
					t.Fatalf("event %s = %s; want %s", need, e.State, want)
				}
			}
		})
	}
}

func TestARestartLeavesEndedWakesAsTheyAre(t *testing.T) {
	t.Parallel()
	for _, state := range []string{store.WakeDone, store.WakeStopped, store.WakeFailed, store.WakeSkipped, store.WakeCancelled, store.WakeInterrupted} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			need := h.question()
			from := store.WakeRunning
			if state == store.WakeSkipped {
				from = store.WakeStarting
			}
			batch := h.leaveIn(from, "exec-1", need)
			if _, err := h.db.EndWake(h.ctx, batch, h.clock(), store.WakeEnd{State: state, Reason: "ended before the restart", Unhandled: store.MemberEventInbox}); err != nil {
				t.Fatal(err)
			}
			before, err := h.db.GetWake(h.ctx, batch)
			if err != nil {
				t.Fatal(err)
			}
			h.c = h.consumer()
			if err = h.c.Recover(h.ctx); err != nil {
				t.Fatal(err)
			}
			h.tick()
			after, err := h.db.GetWake(h.ctx, batch)
			if err != nil {
				t.Fatal(err)
			}
			if after.State != before.State || after.EndReason != before.EndReason || !after.EndedAt.Equal(*before.EndedAt) || len(h.runner.stopped) != 0 {
				t.Fatalf("wake after the restart = %s %q, stopped %q; want it as it was", after.State, after.EndReason, h.runner.stopped)
			}
		})
	}
}
