package wake

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Status is what member's Assistant does on its own: the wake running, the
// fault keeping it from their needs, stopped wakes they have not seen, and
// every standing reason no wake starts.
func (c *Consumer) Status(ctx context.Context, member domain.MemberID) (*protocol.AssistantWakeStatus, error) {
	now := c.cfg.Now()
	wakes, err := c.cfg.Store.MemberWakes(ctx, member, time.Unix(0, 0))
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	out := &protocol.AssistantWakeStatus{}
	var failed *store.Wake
	for _, w := range wakes {
		switch w.State {
		case store.WakeStarting, store.WakeRunning:
			out.Running = &protocol.AssistantWakeRun{BatchID: w.BatchID, RunID: string(w.TreeRoot), StartedAt: *w.StartedAt}
		case store.WakeStopped:
			if w.SeenAt == nil {
				out.Stopped = append(out.Stopped, protocol.AssistantWakeStop{BatchID: w.BatchID, RunID: string(w.TreeRoot), Tried: tried(w), At: *w.EndedAt})
			}
		case store.WakeDone:
			failed = nil
		case store.WakeFailed:
			if (w.Error != "" || w.EndReason != "") && w.SeenAt == nil {
				failed = w
			}
		}
	}
	if out.Fault, err = c.fault(ctx, member, now, failed, wakes); err != nil {
		return nil, err
	}
	if out.Held, err = c.held(ctx, member, now); err != nil {
		return nil, err
	}
	return out, nil
}

func tried(w *store.Wake) []string {
	out := make([]string, 0, len(w.Tried))
	for _, t := range w.Tried {
		s := t.Method + " " + t.Outcome
		if t.Reason != "" {
			s += " (" + t.Reason + ")"
		}
		out = append(out, s)
	}
	return out
}

// waitingText is the fault of needs that wait with no failure.
const waitingText = "waits for a turn your Assistant starts on its own to prepare a pick"

// fault is the newest failed wake with no later done one, or the busy
// Assistant while the claim it was busy for waits, with the member's needs
// waiting past their release time, and when the next wake of them may
// start.
func (c *Consumer) fault(ctx context.Context, member domain.MemberID, now time.Time, failed *store.Wake, wakes []*store.Wake) (*protocol.AssistantWakeFault, error) {
	waiting, err := c.cfg.Store.WaitingMemberEvents(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	f := &protocol.AssistantWakeFault{}
	for _, e := range waiting {
		if !memberevent.ReleaseAt(e).After(now) {
			f.Needs++
		}
	}
	c.mu.Lock()
	busy, isBusy := c.busy[member]
	c.mu.Unlock()
	isBusy = isBusy && slices.ContainsFunc(wakes, func(w *store.Wake) bool { return w.BatchID == busy.batch && w.State == store.WakeClaimed })
	switch {
	case failed != nil && (!isBusy || failed.EndedAt.After(busy.at)):
		f.Error, f.Since = cmp.Or(failed.Error, failed.EndReason), *failed.EndedAt
	case isBusy:
		f.Error, f.Since = busy.text, busy.at
	case f.Needs == 0:
		return nil, nil
	default:
		f.Error, f.Since = waitingText, waiting[0].CreatedAt
	}
	batches, err := c.cfg.Store.WakeBatches(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	next := func(at time.Time) {
		if at.After(now) && (f.NextTryAt == nil || at.Before(*f.NextTryAt)) {
			f.NextTryAt = &at
		}
	}
	for _, b := range batches {
		switch {
		case b.NotBefore != nil && (b.State != store.WakeBatchOpen || b.NotBefore.After(b.ClosesAt)):
			next(*b.NotBefore)
		case b.State == store.WakeBatchOpen:
			next(b.ClosesAt)
		}
	}
	return f, nil
}

// held lists every standing reason no wake starts for member, with the
// needs that reached them without a pick since.
func (c *Consumer) held(ctx context.Context, member domain.MemberID, now time.Time) ([]protocol.AssistantWakeHeld, error) {
	var out []protocol.AssistantWakeHeld
	add := func(reason, text string, since time.Time, until *time.Time) error {
		n, err := c.cfg.Store.MissedMemberEvents(ctx, member, since)
		if err != nil {
			return err
		}
		out = append(out, protocol.AssistantWakeHeld{Reason: reason, Text: text, Since: since, Until: until, Needs: n})
		return nil
	}
	h, err := c.cfg.Store.WakeHold(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	if memberevent.Holds(h, now) {
		if err = add(h.Reason, memberevent.HoldText(h), h.Since, h.Until); err != nil {
			return nil, fmt.Errorf("wake: status of %s: %w", member, err)
		}
	}
	use, err := c.cfg.Store.BudgetUse(ctx, member, now)
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	if use.Wakes >= c.cfg.Limits.Wakes && use.WakeLast != nil {
		text := fmt.Sprintf("the daily limit of %d was reached", c.cfg.Limits.Wakes)
		if err = add(protocol.AssistantWakeHeldBudget, text, *use.WakeLast, use.WakeFrees); err != nil {
			return nil, fmt.Errorf("wake: status of %s: %w", member, err)
		}
	}
	since, err := c.cfg.HeldSince(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	if since != nil {
		if err = add(protocol.AssistantWakeHeldOff, heldOffText, *since, nil); err != nil {
			return nil, fmt.Errorf("wake: status of %s: %w", member, err)
		}
	}
	p, err := c.cfg.Store.GetPause(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("wake: status of %s: %w", member, err)
	}
	if p != nil {
		text := fmt.Sprintf("paused at %s from %s", p.PausedAt.UTC().Format("2006-01-02 15:04 UTC"), p.Via)
		if err = add(protocol.AssistantWakeHeldPaused, text, p.PausedAt, nil); err != nil {
			return nil, fmt.Errorf("wake: status of %s: %w", member, err)
		}
	}
	return out, nil
}

// AtLimit counts member's Assistant budgets used up now: 1 while the daily
// limit of turns it starts on its own is reached, else 0.
func (c *Consumer) AtLimit(ctx context.Context, member domain.MemberID, _ time.Time) (int, error) {
	use, err := c.cfg.Store.BudgetUse(ctx, member, c.cfg.Now())
	if err != nil {
		return 0, fmt.Errorf("wake: budget of %s: %w", member, err)
	}
	if use.Wakes >= c.cfg.Limits.Wakes {
		return 1, nil
	}
	return 0, nil
}
