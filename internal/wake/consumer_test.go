package wake

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestClosedBatchStartsOneWakeTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(ctx context.Context, spec Spec) (Result, error) {
		h.pick(spec.Batch, need)
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		return Result{Agent: "claude", Ended: EndedDone, Reply: "picked"}, nil
	}
	h.tick()
	h.tick()
	if h.runner.calls() != 1 || h.runner.prompts() != 1 {
		t.Fatalf("turns = %d, prompts = %d; want one of each", h.runner.calls(), h.runner.prompts())
	}
	spec := h.runner.specs[0]
	w := h.lastWake()
	if spec.Batch != w.BatchID || spec.Member != h.member || spec.TreeRoot != h.run.ID || spec.Level != "own" ||
		spec.Deadline != Deadline || !strings.HasPrefix(spec.Prompt, "pack of "+w.BatchID) {
		t.Fatalf("spec = %+v; want the batch's pack, tree, level and the 10-minute deadline", spec)
	}
	if w.State != store.WakeDone || w.Agent != "claude" || w.Reply != "picked" || w.ExecIdentity != "exec-"+w.BatchID || w.PromptBytes != len(spec.Prompt) {
		t.Fatalf("wake = %+v; want done with its agent, reply, exec and prompt size", w)
	}
	if e := h.event(need); e.State != store.MemberEventWoken {
		t.Fatalf("picked event = %s; want handled by the turn (woken)", e.State)
	}
	if h.charges() != 1 {
		t.Fatalf("charges = %d; want 1", h.charges())
	}
}

func TestBusyAssistantLeavesTheWakeClaimedAndUncharged(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
	h.tick()
	if w := h.lastWake(); w.State != store.WakeClaimed || h.charges() != 0 {
		t.Fatalf("wake = %s, charges %d; want claimed and uncharged", w.State, h.charges())
	}
	h.runner.run = nil
	h.tick()
	if w := h.lastWake(); w.State != store.WakeDone || h.charges() != 1 || h.runner.prompts() != 1 {
		t.Fatalf("wake after the Assistant is free = %s, charges %d, prompts %d; want done, one charge, one prompt", w.State, h.charges(), h.runner.prompts())
	}
}

func TestRetriedWakeKeepsItsOneContext(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
	h.tick()
	h.runner.run = nil
	h.tick()
	if len(h.runner.specs) != 2 || h.runner.specs[0].Batch != h.runner.specs[1].Batch {
		t.Fatalf("specs = %+v; want two tries of one wake", h.runner.specs)
	}
	want := opened{member: h.member, batch: h.runner.specs[0].Batch, level: "own", tree: h.run.ID}
	if len(h.contexts.opened) != 2 || h.contexts.opened[0] != want || h.contexts.opened[1] != want {
		t.Fatalf("contexts opened = %+v; want the wake's own context %+v, opened again with the same ref", h.contexts.opened, want)
	}
}

func TestStartErrorRetriesWithBackoffThenInbox(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, errStartFailed }
	h.tick()
	w := h.lastWake()
	if w.State != store.WakeFailed || w.Error != errStartFailed.Error() || h.charges() != 0 {
		t.Fatalf("wake = %+v, charges %d; want failed with the real error, refunded", w, h.charges())
	}
	if e := h.event(need); e.State != store.MemberEventOpen || e.Attempts != 1 {
		t.Fatalf("event = %+v; want open again after one attempt", e)
	}
	if n := h.notify.count(push.TopicWakeStartFailed); n != 1 || h.notify.sent[0].Body != "Open Cloudfield to see why." {
		t.Fatalf("start pushes = %d (%+v); want one, with no error text", n, h.notify.sent)
	}
	f := h.status().Fault
	if f == nil || f.Error != errStartFailed.Error() || f.NextTryAt == nil || !f.NextTryAt.Equal(w.EndedAt.Add(5*time.Minute)) {
		t.Fatalf("fault = %+v; want the error and the next try 5 minutes on", f)
	}
	for i, wait := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute} {
		h.advance(wait - 3*time.Minute)
		h.tick()
		if got := len(h.wakes()); got != i+2 {
			t.Fatalf("after waiting %v: %d wakes; want %d", wait, got, i+2)
		}
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event after three retries = %+v; want the inbox", e)
	}
	if n := h.notify.count(push.TopicWakeStartFailed); n != 1 {
		t.Fatalf("start pushes = %d; want one a day", n)
	}
}

func TestSignedOutMemberGetsNoWakeAndOnePush(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agents.set("claude", nil)
	need := h.question()
	h.tick()
	h.question()
	h.tick()
	if h.runner.calls() != 0 {
		t.Fatalf("turns = %d; want none while signed out", h.runner.calls())
	}
	if e := h.event(need); e.State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", e.State)
	}
	if n := h.notify.count(push.TopicWakeSignedOut); n != 1 {
		t.Fatalf("signed-out pushes = %d; want one", n)
	}
	if p := h.notify.sent[0]; p.Title != "Assistant signed out" || p.Body != "It cannot prepare picks until you sign it in again." {
		t.Fatalf("push = %+v", p)
	}
}

func TestSignedOutHoldLiftsOnlyOnTheAgentsSignIn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agents.set("claude", nil)
	h.question()
	h.tick()
	// A sign-in that began and did not finish, and one for the other
	// agent, keep the hold.
	h.agents.set("claude", map[string]bool{"codex": true})
	h.question()
	h.tick()
	h.question()
	h.tick()
	if h.runner.calls() != 0 {
		t.Fatalf("turns = %d; want none while the stored agent has no sign-in", h.runner.calls())
	}
	h.agents.set("claude", map[string]bool{"claude": true})
	h.tick()
	need := h.question()
	h.tick()
	if h.runner.calls() != 1 || h.event(need).State != store.MemberEventWoken {
		t.Fatalf("after the sign-in: %d turns, event %s; want the next question woken", h.runner.calls(), h.event(need).State)
	}
}

func TestCodexMemberIsHeldUnsupported(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agents.set("codex", map[string]bool{"codex": true})
	h.runner.run = func(context.Context, Spec) (Result, error) {
		return Result{}, &UnsupportedError{Agent: "codex", Err: errors.New("assistant: your Assistant cannot start turns on its own for Codex yet")}
	}
	need := h.question()
	h.tick()
	h.question()
	h.tick()
	if h.runner.calls() != 1 || h.charges() != 0 || h.event(need).State != store.MemberEventInbox {
		t.Fatalf("turns %d, charges %d, event %s; want one refused try, no charge, the inbox", h.runner.calls(), h.charges(), h.event(need).State)
	}
	hold, err := h.db.WakeHold(h.ctx, h.member)
	if err != nil || hold == nil || hold.Reason != store.WakeHoldUnsupported || hold.Agent != "codex" {
		t.Fatalf("hold = %+v, %v; want unsupported for codex", hold, err)
	}
	if h.notify.total() != 0 {
		t.Fatalf("pushes = %+v; want none", h.notify.sent)
	}
	h.agents.set("claude", map[string]bool{"claude": true})
	h.runner.run = nil
	h.tick()
	h.question()
	h.tick()
	if h.runner.prompts() != 1 {
		t.Fatalf("prompts after the agent changed = %d; want 1", h.runner.prompts())
	}
}

func TestUsageLimitHoldsWakesForAnHour(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		return Result{Agent: "claude", Ended: EndedUsageLimit, Error: "rate_limit_error"}, nil
	}
	need := h.question()
	h.tick()
	w := h.lastWake()
	if w.State != store.WakeFailed || h.charges() != 1 || h.event(need).State != store.MemberEventInbox {
		t.Fatalf("wake %s, charges %d, event %s; want failed, charged, inbox", w.State, h.charges(), h.event(need).State)
	}
	hold, err := h.db.WakeHold(h.ctx, h.member)
	if err != nil || hold == nil || hold.Reason != store.WakeHoldUsageLimit || hold.Until == nil || !hold.Until.Equal(w.EndedAt.Add(UsageLimitHold)) {
		t.Fatalf("hold = %+v, %v; want a usage limit for an hour", hold, err)
	}
	h.runner.run = nil
	h.question()
	h.tick()
	if h.runner.calls() != 1 {
		t.Fatalf("turns during the hold = %d; want none after the first", h.runner.calls())
	}
	h.advance(UsageLimitHold)
	h.question()
	h.tick()
	if h.runner.calls() != 2 {
		t.Fatalf("turns after the hour = %d; want the next question woken", h.runner.calls())
	}
	if n := h.notify.count(push.TopicWakeUsageLimit); n != 1 {
		t.Fatalf("usage-limit pushes = %d; want one", n)
	}
}

func TestWakeStopsAtItsDeadline(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
		if err := h.runner.send(spec); err != nil {
			return Result{}, err
		}
		return Result{Agent: "claude", Ended: EndedDeadline}, nil
	}
	need := h.question()
	h.tick()
	w := h.lastWake()
	if w.State != store.WakeFailed || w.EndReason != "the turn ran past 10 minutes and was stopped" || h.charges() != 1 {
		t.Fatalf("wake = %+v, charges %d; want failed at its deadline, charged", w, h.charges())
	}
	if e := h.event(need); e.State != store.MemberEventOpen || e.Attempts != 1 {
		t.Fatalf("event = %+v; want open for a retry", e)
	}
	if f := h.status().Fault; f == nil || f.Error != "the turn ran past 10 minutes and was stopped" || !f.Since.Equal(*w.EndedAt) {
		t.Fatalf("fault = %+v; want the deadline as its reason", f)
	}
}

func TestUnhandledEventsOfADoneWakeGoToInbox(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	picked, left := h.question(), h.question()
	h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
		h.pick(spec.Batch, picked)
		return Result{Agent: "claude", Ended: EndedDone}, h.runner.send(spec)
	}
	h.tick()
	if h.event(picked).State != store.MemberEventWoken || h.event(left).State != store.MemberEventInbox {
		t.Fatalf("events: picked %s, left %s; want woken and inbox", h.event(picked).State, h.event(left).State)
	}
	if w := h.lastWake(); w.EndReason != "" && !strings.Contains(w.EndReason, "prepared nothing") {
		t.Fatalf("end reason = %q", w.EndReason)
	}
}

func TestWakeWithNothingLeftEndsSkipped(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"start", "pack"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			need := h.question()
			h.st.before = func(s string) {
				if s == step {
					if _, err := h.db.MoveMemberEvent(h.ctx, h.member, need, store.MemberEventWoken, store.MemberEventHandled, h.clock()); err != nil {
						t.Error(err)
					}
				}
			}
			h.tick()
			w := h.lastWake()
			if w.State != store.WakeSkipped || w.EndReason != "nothing left to prepare" || h.charges() != 0 || h.runner.calls() != 0 {
				t.Fatalf("wake = %+v, charges %d, turns %d; want skipped, uncharged, nothing run", w, h.charges(), h.runner.calls())
			}
			if step == "start" && w.StartedAt != nil {
				t.Fatalf("wake started at %v; want skipped before the start", w.StartedAt)
			}
		})
	}
}

func TestBatchOlderThanAnHourIsNotWoken(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	need := h.question()
	h.advance(3 * time.Minute)
	if err := h.rec.CloseBatches(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.advance(OldBatch + time.Minute)
	if err := h.c.Tick(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	w := h.lastWake()
	if w.State != store.WakeSkipped || !strings.HasPrefix(w.EndReason, "too old to prepare: closed at ") || h.runner.calls() != 0 {
		t.Fatalf("wake = %+v; want skipped as too old", w)
	}
	if h.event(need).State != store.MemberEventInbox {
		t.Fatalf("event = %s; want the inbox", h.event(need).State)
	}
}

func TestNoWakeWhileOffOrHeld(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"off", "held"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			need := h.question()
			if c == "off" {
				if err := h.db.PutAssistantSettings(h.ctx, h.member, store.AssistantSettings{Off: true}); err != nil {
					t.Fatal(err)
				}
			} else {
				at := h.clock()
				h.heldSince = &at
			}
			h.tick()
			if h.runner.calls() != 0 || h.event(need).State != store.MemberEventInbox || h.lastWake().State != store.WakeSkipped {
				t.Fatalf("turns %d, event %s; want none, the inbox, a skipped wake", h.runner.calls(), h.event(need).State)
			}
		})
	}
}

func TestWakeIsOfferedOnlyItsMethods(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	h.tick()
	spec := h.runner.specs[0]
	if strings.Join(spec.Methods, ",") != strings.Join(Methods, ",") {
		t.Fatalf("offered %v; want Methods", spec.Methods)
	}
	for _, m := range []string{"run.pause", "run.resume", "watch.create", "assistant.remember", "memory.add", "env.save", "run.handoff", "run.discard"} {
		for _, o := range spec.Methods {
			if o == m {
				t.Fatalf("a wake is offered %s", m)
			}
		}
	}
}

func TestStartFailurePushShowsNoErrorButStatusDoes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, errStartFailed }
	h.question()
	h.tick()
	for _, p := range h.notify.sent {
		if strings.Contains(p.Title+p.Body, "no space left") {
			t.Fatalf("push %+v carries the error", p)
		}
	}
	if f := h.status().Fault; f == nil || f.Error != errStartFailed.Error() {
		t.Fatalf("fault = %+v; want the error, as is, in the app", f)
	}
}

func TestUnclaimedEventShowsFaultAfterReleaseTime(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
	h.question()
	h.tick()
	// The batch's events stay with a claimed wake while the Assistant is
	// busy, and a new need waits unclaimed.
	h.question()
	h.advance(time.Minute)
	if f := h.status().Fault; f != nil && f.Needs != 0 {
		t.Fatalf("fault before the release time = %+v", f)
	}
	h.advance(5 * time.Minute)
	f := h.status().Fault
	if f == nil || f.Needs != 2 || f.Error != ErrBusy.Error() {
		t.Fatalf("fault = %+v; want both needs past their release time, with the real reason", f)
	}
}

func TestHundredAndFirstWakeGoesToInboxWithOnePush(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for i := range 100 {
		c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: "old-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), At: t0}
		if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
			t.Fatal(err)
		}
	}
	need := h.question()
	h.tick()
	h.question()
	h.tick()
	if h.runner.calls() != 0 || h.event(need).State != store.MemberEventOverBudget || h.lastWake().State != store.WakeOverBudget {
		t.Fatalf("turns %d, event %s, wake %s; want none run, over budget", h.runner.calls(), h.event(need).State, h.lastWake().State)
	}
	if n := h.notify.count(push.TopicWakeBudgetOver); n != 1 {
		t.Fatalf("limit pushes = %d; want one", n)
	}
}

func TestAPromptRefusedBeforeItsWriteLeavesTheLastTurnForItsRetry(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for i := range 99 {
		c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: "old-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), At: t0}
		if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
			t.Fatal(err)
		}
	}
	h.runner.run = func(_ context.Context, spec Spec) (Result, error) {
		if err := spec.Started("exec-" + spec.Batch); err != nil {
			return Result{}, err
		}
		if err := spec.Sent(); err != nil {
			return Result{}, err
		}
		return Result{Agent: "claude", Ended: EndedFailed, Error: "the adapter exited", Unsent: true}, nil
	}
	need := h.question()
	h.tick()
	if h.charges() != 99 || h.event(need).State != store.MemberEventOpen || h.notify.count(push.TopicWakeBudgetOver) != 0 {
		t.Fatalf("charges %d, event %s, pushes %+v after a prompt that was never written; want 99, open, no limit push",
			h.charges(), h.event(need).State, h.notify.sent)
	}
	h.runner.run = nil
	h.advance(5 * time.Minute)
	h.tick()
	if w := h.lastWake(); h.runner.calls() != 2 || h.runner.prompts() != 1 || w.State != store.WakeDone || h.event(need).State != store.MemberEventWoken {
		t.Fatalf("turns %d, prompts %d, wake %s, event %s; want the retry to run and handle it",
			h.runner.calls(), h.runner.prompts(), w.State, h.event(need).State)
	}
	if h.charges() != 100 || h.notify.count(push.TopicWakeBudgetOver) != 1 || h.notify.total() != 1 {
		t.Fatalf("charges %d, pushes %+v; want 100 and one limit push", h.charges(), h.notify.sent)
	}
}

func TestWakeThatCouldNotStartIsNotCounted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, err := range []error{errStartFailed, ErrOff, &SignedOutError{Agent: "claude", Err: errors.New("not signed in")}} {
		h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, err }
		h.question()
		h.tick()
		hold, err := h.db.WakeHold(h.ctx, h.member)
		if err != nil {
			t.Fatal(err)
		}
		if hold != nil {
			if err = h.db.ReleaseWakeHold(h.ctx, hold); err != nil {
				t.Fatal(err)
			}
		}
		h.advance(time.Hour)
	}
	if h.charges() != 0 {
		t.Fatalf("charges = %d; want none for turns that never sent", h.charges())
	}
}

func TestBudgetPushesFollowSentWakes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for i := range 79 {
		c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: "old-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), At: h.clock()}
		if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
			t.Fatal(err)
		}
	}
	// A busy try charges and refunds: no warning.
	h.runner.run = func(context.Context, Spec) (Result, error) { return Result{}, ErrBusy }
	h.question()
	h.tick()
	if h.notify.total() != 0 {
		t.Fatalf("pushes after a busy try = %+v; want none", h.notify.sent)
	}
	h.runner.run = nil
	h.tick()
	if n := h.notify.count(push.TopicWakeBudgetWarn); n != 1 {
		t.Fatalf("warnings after the 80th sent wake = %d; want 1", n)
	}
	for range 20 {
		h.question()
		h.tick()
	}
	if h.charges() != 100 || h.notify.count(push.TopicWakeBudgetWarn) != 1 || h.notify.count(push.TopicWakeBudgetOver) != 1 {
		t.Fatalf("charges %d, warnings %d, limit pushes %d; want 100, 1, 1 with no 101st try",
			h.charges(), h.notify.count(push.TopicWakeBudgetWarn), h.notify.count(push.TopicWakeBudgetOver))
	}
}

func TestWakeBudgetWarnsOnceAt80Percent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for i := range 85 {
		c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: "old-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), At: h.clock()}
		if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		h.question()
		h.tick()
	}
	if n := h.notify.count(push.TopicWakeBudgetWarn); n != 1 {
		t.Fatalf("warnings = %d; want one", n)
	}
}
