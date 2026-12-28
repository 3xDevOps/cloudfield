package wake

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// deliver sends the pushes of ended wakes, each topic once a day per
// member; a push that fails stays pending for the next delivery.
func (c *Consumer) deliver(ctx context.Context) error {
	c.noticeMu.Lock()
	defer c.noticeMu.Unlock()
	pending, err := c.cfg.Store.PendingWakePushes(ctx)
	if err != nil {
		return fmt.Errorf("wake: pushes: %w", err)
	}
	var errs []error
	for _, p := range pending {
		if err = c.notify(ctx, p); err != nil {
			errs = append(errs, fmt.Errorf("wake: push %s of %s: %w", p.Topic, p.BatchID, err))
		}
	}
	return errors.Join(errs...)
}

// PushTries is how many deliveries a wake's push is tried in before it
// is given up.
const PushTries = 20

// notify sends p unless its member was told of its topic within the day.
// The day's note is taken before the send, so a send whose record fails
// is not repeated, and given back when the send fails. A push whose send
// failed PushTries times is given up. The caller holds noticeMu.
func (c *Consumer) notify(ctx context.Context, p *store.WakePush) error {
	now := c.cfg.Now()
	first, err := c.cfg.Store.NoteOnce(ctx, p.Member, p.Topic, now)
	if err != nil {
		return err
	}
	key := p.BatchID + "/" + p.Topic
	if first {
		msg, perr := c.noticePush(ctx, p, now)
		if perr == nil {
			perr = c.cfg.Notify.AssistantWake(ctx, p.Member, msg)
		}
		if perr != nil {
			perr = errors.Join(perr, c.cfg.Store.ForgetNote(ctx, p.Member, p.Topic, now))
			if c.pushTries[key]++; c.pushTries[key] < PushTries {
				return perr
			}
			delete(c.pushTries, key)
			return errors.Join(perr, fmt.Errorf("given up after %d tries", PushTries), c.cfg.Store.MarkWakePushed(ctx, p.BatchID, p.Topic, now))
		}
	}
	delete(c.pushTries, key)
	return c.cfg.Store.MarkWakePushed(ctx, p.BatchID, p.Topic, now)
}

func (c *Consumer) noticePush(ctx context.Context, p *store.WakePush, now time.Time) (push.AssistantWakePush, error) {
	limit := c.cfg.Limits.Wakes
	switch p.Topic {
	case store.WakeNoticeBudgetWarn:
		return push.WakeBudgetWarning(p.Used, limit), nil
	case store.WakeNoticeBudgetOver:
		use, err := c.cfg.Store.BudgetUse(ctx, p.Member, now)
		if err != nil {
			return push.AssistantWakePush{}, err
		}
		frees := now.Add(store.BudgetWindow)
		if use.WakeFrees != nil {
			frees = *use.WakeFrees
		}
		return push.WakeBudgetReached(limit, frees), nil
	case store.WakeNoticeSignedOut:
		return push.WakeSignedOut(), nil
	case store.WakeNoticeUsageLimit:
		return push.WakeUsageLimit(p.EndedAt.Add(UsageLimitHold)), nil
	case store.WakeNoticeStartFailed:
		return push.WakeStartFailed(), nil
	}
	return push.AssistantWakePush{}, fmt.Errorf("unknown push %q", p.Topic)
}

// budgetNotice is the push sending member's starting wake at at calls
// for, with the wakes counted: the limit once the wakes whose prompt was
// sent in the window, this one counted, reach it, and the warning from 80%
// of it.
func (c *Consumer) budgetNotice(ctx context.Context, member domain.MemberID, at time.Time) (store.WakePush, error) {
	used, err := c.budgetUsed(ctx, member, at)
	if err != nil {
		return store.WakePush{}, err
	}
	limit := c.cfg.Limits.Wakes
	switch {
	case used >= limit:
		return store.WakePush{Topic: store.WakeNoticeBudgetOver, Used: used}, nil
	case used*5 >= limit*4:
		return store.WakePush{Topic: store.WakeNoticeBudgetWarn, Used: used}, nil
	}
	return store.WakePush{}, nil
}

// budgetUsed counts member's wakes whose prompt was sent in the window
// before at, and the one starting: the charges then, less those of wakes
// a restart cut short before they sent.
func (c *Consumer) budgetUsed(ctx context.Context, member domain.MemberID, at time.Time) (int, error) {
	use, err := c.cfg.Store.BudgetUse(ctx, member, at)
	if err != nil {
		return 0, err
	}
	from := at.Add(-store.BudgetWindow)
	wakes, err := c.cfg.Store.MemberWakes(ctx, member, from.Add(-OldBatch-Deadline))
	if err != nil {
		return 0, err
	}
	used := use.Wakes
	for _, w := range wakes {
		if w.State == store.WakeInterrupted && w.SentAt == nil && w.StartedAt != nil && w.StartedAt.After(from) {
			used--
		}
	}
	return used, nil
}

// liftHolds releases the holds whose condition ended: a usage limit past
// its end, a sign-in recorded for the member's agent, or another agent; a
// signed-out hold follows the member to a new agent that has no sign-in
// either. A member whose hold cannot be read keeps it.
func (c *Consumer) liftHolds(ctx context.Context) error {
	holds, err := c.cfg.Store.WakeHolds(ctx)
	if err != nil {
		return fmt.Errorf("wake: lift holds: %w", err)
	}
	var errs []error
	for _, h := range holds {
		if err = c.liftHold(ctx, h); err != nil {
			errs = append(errs, fmt.Errorf("wake: lift the hold of %s: %w", h.Member, err))
		}
	}
	return errors.Join(errs...)
}

func (c *Consumer) liftHold(ctx context.Context, h *store.WakeHold) error {
	if h.Reason == store.WakeHoldUsageLimit {
		if memberevent.Holds(h, c.cfg.Now()) {
			return nil
		}
		return c.cfg.Store.ReleaseWakeHold(ctx, h)
	}
	agent, err := c.cfg.Agents.AssistantAgent(ctx, h.Member)
	if err != nil {
		return err
	}
	if h.Reason != store.WakeHoldSignedOut {
		if agent == h.Agent {
			return nil
		}
		return c.cfg.Store.ReleaseWakeHold(ctx, h)
	}
	in, err := c.cfg.Agents.AssistantSignedIn(ctx, h.Member, agent)
	switch {
	case err != nil:
		return err
	case in:
		return c.cfg.Store.ReleaseWakeHold(ctx, h)
	case agent != h.Agent:
		next := *h
		next.Agent, next.Error = agent, "no sign-in for "+agent
		return c.cfg.Store.HoldWakes(ctx, next)
	}
	return nil
}
