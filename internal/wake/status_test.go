package wake

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestEveryReasonNoWakeStartsIsInTheStatus(t *testing.T) {
	t.Parallel()
	usageLimit := func(_ context.Context, spec Spec) (Result, error) {
		return Result{Agent: "claude", Ended: EndedUsageLimit, Error: "rate_limit_error"}, nil
	}
	for _, c := range []struct {
		reason string
		// begin starts the reason and returns its since and until.
		begin func(h *harness) (time.Time, *time.Time)
		end   func(h *harness)
	}{
		{protocol.AssistantWakeHeldSignedOut, func(h *harness) (time.Time, *time.Time) {
			h.agents.set("claude", nil)
			h.question()
			h.tick()
			return h.clock(), nil
		}, func(h *harness) {
			h.agents.set("claude", map[string]bool{"claude": true})
			h.tick()
		}},
		{protocol.AssistantWakeHeldUnsupported, func(h *harness) (time.Time, *time.Time) {
			h.agents.set("codex", map[string]bool{"codex": true})
			h.runner.run = func(context.Context, Spec) (Result, error) {
				return Result{}, &UnsupportedError{Agent: "codex", Err: errors.New("no one-off for codex")}
			}
			h.question()
			h.tick()
			h.runner.run = nil
			return h.clock(), nil
		}, func(h *harness) {
			h.agents.set("claude", map[string]bool{"claude": true})
			h.tick()
		}},
		{protocol.AssistantWakeHeldUsageLimit, func(h *harness) (time.Time, *time.Time) {
			h.runner.run = usageLimit
			h.question()
			h.tick()
			h.runner.run = nil
			until := h.clock().Add(UsageLimitHold)
			return h.clock(), &until
		}, func(h *harness) { h.advance(UsageLimitHold) }},
		{protocol.AssistantWakeHeldBudget, func(h *harness) (time.Time, *time.Time) {
			at := h.clock()
			for i := range 100 {
				c := store.BudgetCharge{Member: h.member, Kind: store.BudgetWake, Ref: "old-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), At: at}
				if _, _, err := h.db.ChargeBudget(h.ctx, c, 100); err != nil {
					h.t.Fatal(err)
				}
			}
			h.advance(time.Minute)
			frees := at.Add(store.BudgetWindow)
			return at, &frees
		}, func(h *harness) { h.advance(store.BudgetWindow) }},
		{protocol.AssistantWakeHeldOff, func(h *harness) (time.Time, *time.Time) {
			at := h.clock()
			h.mu.Lock()
			h.heldSince = &at
			h.mu.Unlock()
			return at, nil
		}, func(h *harness) {
			h.mu.Lock()
			h.heldSince = nil
			h.mu.Unlock()
		}},
		{protocol.AssistantWakeHeldPaused, func(h *harness) (time.Time, *time.Time) {
			p, err := h.db.PauseDelegates(h.ctx, h.member, store.GrantWriter{By: h.member, Via: "cli"})
			if err != nil {
				h.t.Fatal(err)
			}
			// The pause is stamped by the wall clock; the harness's
			// clock moves past it.
			h.mu.Lock()
			h.now = p.PausedAt.Add(time.Second)
			h.mu.Unlock()
			return p.PausedAt, nil
		}, func(h *harness) {
			if _, err := h.db.ResumeDelegates(h.ctx, h.member, store.GrantWriter{By: h.member, Via: "cli"}); err != nil {
				h.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.reason, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			since, until := c.begin(h)
			h.advance(time.Second)
			h.question()
			h.question()
			h.tick()
			held := h.status().Held
			if len(held) != 1 {
				t.Fatalf("held = %+v; want one entry", held)
			}
			got := held[0]
			if got.Reason != c.reason || got.Text == "" || !got.Since.Equal(since) || got.Needs != 2 ||
				(until == nil) != (got.Until == nil) || (until != nil && !got.Until.Equal(*until)) {
				t.Fatalf("held = %+v; want %s since %v until %v with 2 needs", got, c.reason, since, until)
			}
			prompts := h.runner.prompts()
			c.end(h)
			if held := h.status().Held; len(held) != 0 {
				t.Fatalf("held after the reason ended = %+v", held)
			}
			need := h.question()
			h.tick()
			if h.runner.prompts() != prompts+1 || h.event(need).State != store.MemberEventWoken {
				t.Fatalf("after the reason ended: %d prompts, event %s; want the next question woken", h.runner.prompts(), h.event(need).State)
			}
		})
	}
}

func TestRunningWakeIsInTheStatus(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.question()
	sent, release := h.blockRun()
	h.startTick()
	spec := <-sent
	r := h.status().Running
	if r == nil || r.BatchID != spec.Batch || r.RunID != string(h.run.ID) {
		t.Fatalf("running = %+v; want the wake of %s", r, spec.Batch)
	}
	release()
	h.c.Wait()
	if r := h.status().Running; r != nil || h.lastWake().State != store.WakeDone {
		t.Fatalf("running after the turn = %+v, wake %s", r, h.lastWake().State)
	}
}
