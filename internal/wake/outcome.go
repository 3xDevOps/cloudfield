package wake

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// backoff is how long the events of a wake that could not start or run
// wait before the next, by the attempts they had.
var backoff = []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute}

// wake takes cand from claim to end. ctx is cancelled with a cause when
// the member pauses, revokes or turns the Assistant off; it is checked
// between steps and bounds the one-off, and the store writes use bg, which
// outlives it.
func (c *Consumer) wake(ctx context.Context, cand candidate) error {
	bg := context.WithoutCancel(ctx)
	member, batch := cand.member, cand.batch
	skip := func(reason string) error {
		return c.end(bg, batch, member, store.WakeEnd{State: store.WakeSkipped, Reason: reason, Unhandled: store.MemberEventInbox, Refund: true})
	}
	claim := func() error {
		if cand.claimed {
			return nil
		}
		if _, err := c.cfg.Store.ClaimWake(bg, batch, c.cfg.Now()); err != nil {
			return err
		}
		cand.claimed = true
		return nil
	}
	if now := c.cfg.Now(); now.Sub(cand.due) > OldBatch {
		if err := claim(); err != nil {
			return ignoreConflict(err)
		}
		return skip("too old to prepare: closed at " + cand.due.UTC().Format("2006-01-02 15:04 UTC"))
	}
	reason, err := c.ineligible(bg, member, batch)
	if err != nil {
		return err
	}
	if err = claim(); err != nil {
		return ignoreConflict(err)
	}
	if reason != "" {
		return skip(reason)
	}
	if cancelled(ctx) {
		return c.cancelled(bg, ctx, member, batch)
	}
	start, err := c.cfg.Store.StartWake(bg, batch, c.cfg.Now(), c.cfg.Limits.Wakes)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil
		}
		return err
	}
	if !start.Started {
		if start.State == store.WakeOverBudget {
			return c.overBudget(bg, member)
		}
		return nil
	}
	if cancelled(ctx) {
		return c.cancelled(bg, ctx, member, batch)
	}
	state, err := c.cfg.Store.WakeState(bg, member, batch)
	if err != nil {
		return c.failed(bg, member, batch, err)
	}
	prompt, err := c.cfg.Pack(bg, member, state)
	if err != nil {
		return c.failed(bg, member, batch, err)
	}
	if err = c.cfg.Contexts.OpenWake(bg, member, batch, cand.level, cand.tree); err != nil {
		return c.failed(bg, member, batch, err)
	}
	spec := Spec{Batch: batch, Member: member, TreeRoot: cand.tree, Level: cand.level, Prompt: prompt, Methods: Methods, Deadline: Deadline,
		Started: func(identity string) error { return c.cfg.Store.RecordWakeExec(bg, batch, start.Attempt, identity) },
		Sent: func() error {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			if serr := c.cfg.Store.MarkWakeSent(bg, batch, start.Attempt, c.cfg.Now(), len(prompt), ""); serr != nil {
				return serr
			}
			c.mu.Lock()
			delete(c.busy, member)
			c.mu.Unlock()
			if perr := c.budgetPushes(bg, member, start.Used); perr != nil {
				slog.Warn("wake: budget push", "member", member, "error", perr)
			}
			return nil
		}}
	if cancelled(ctx) {
		return c.cancelled(bg, ctx, member, batch)
	}
	res, err := c.cfg.Runner.RunOneOff(ctx, member, spec)
	if err != nil {
		return c.notStarted(bg, ctx, member, batch, start.Attempt, err)
	}
	return c.ended(bg, ctx, member, batch, state, res)
}

func ignoreConflict(err error) error {
	if errors.Is(err, store.ErrConflict) {
		return nil
	}
	return err
}

func cancelled(ctx context.Context) bool { return ctx.Err() != nil }

// ineligible is why member's batch may not wake now, "" when it may: the
// eligibility of every workspace its events name, then the sign-in of the
// member's agent.
func (c *Consumer) ineligible(ctx context.Context, member domain.MemberID, batch string) (string, error) {
	wss, err := c.cfg.Store.WakeBatchWorkspaces(ctx, batch)
	if err != nil {
		return "", err
	}
	if len(wss) == 0 {
		wss = []domain.WorkspaceID{""}
	}
	for _, ws := range wss {
		e, eerr := c.cfg.Eligible.Eligible(ctx, member, ws)
		if eerr != nil {
			return "", eerr
		}
		if !e.Wake {
			return e.Reason, nil
		}
	}
	agent, err := c.cfg.Agents.AssistantAgent(ctx, member)
	if err != nil {
		return "", fmt.Errorf("wake: the agent of %s: %w", member, err)
	}
	in, err := c.cfg.Agents.AssistantSignedIn(ctx, member, agent)
	if err != nil {
		return "", fmt.Errorf("wake: the sign-in of %s: %w", member, err)
	}
	if in {
		return "", nil
	}
	h := store.WakeHold{Member: member, Reason: store.WakeHoldSignedOut, Agent: agent, Error: "no sign-in for " + agent, Since: c.cfg.Now()}
	if err = c.hold(ctx, h, push.WakeSignedOut()); err != nil {
		return "", err
	}
	return memberevent.HoldText(&h), nil
}

// hold holds member's wakes as h says and sends p once a day.
func (c *Consumer) hold(ctx context.Context, h store.WakeHold, p push.AssistantWakePush) error {
	if err := c.cfg.Store.HoldWakes(ctx, h); err != nil {
		return err
	}
	if p.Topic == "" {
		return nil
	}
	return c.pushOnce(ctx, h.Member, p)
}

func (c *Consumer) pushOnce(ctx context.Context, member domain.MemberID, p push.AssistantWakePush) error {
	first, err := c.cfg.Store.NoteOnce(ctx, member, p.Topic, c.cfg.Now())
	if err != nil || !first {
		return err
	}
	return c.cfg.Notify.AssistantWake(ctx, member, p)
}

// budgetPushes tells member, once a day each, that their wakes reached 80%
// of the budget or all of it, used counting the one just sent.
func (c *Consumer) budgetPushes(ctx context.Context, member domain.MemberID, used int) error {
	limit := c.cfg.Limits.Wakes
	if used >= limit {
		return c.overBudget(ctx, member)
	}
	if used*5 >= limit*4 {
		return c.pushOnce(ctx, member, push.WakeBudgetWarning(used, limit))
	}
	return nil
}

func (c *Consumer) overBudget(ctx context.Context, member domain.MemberID) error {
	use, err := c.cfg.Store.BudgetUse(ctx, member, c.cfg.Now())
	if err != nil {
		return err
	}
	frees := c.cfg.Now().Add(store.BudgetWindow)
	if use.WakeFrees != nil {
		frees = *use.WakeFrees
	}
	return c.pushOnce(ctx, member, push.WakeBudgetReached(c.cfg.Limits.Wakes, frees))
}

// cancelled ends batch's wake for the cause ctx was cancelled with.
func (c *Consumer) cancelled(bg, ctx context.Context, member domain.MemberID, batch string) error {
	reason := "you stopped this turn"
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		reason = cause.Error()
	}
	return c.end(bg, batch, member, store.WakeEnd{State: store.WakeCancelled, Ended: EndedCancelled, Reason: reason,
		Unhandled: store.MemberEventInbox, Refund: true})
}

// failed ends a started wake whose one-off did not start: its charge is
// refunded and its events wait for a retry.
func (c *Consumer) failed(bg context.Context, member domain.MemberID, batch string, cause error) error {
	if err := c.retry(bg, member, batch, store.WakeEnd{State: store.WakeFailed, Ended: EndedFailed, Error: cause.Error(), Refund: true}); err != nil {
		return err
	}
	return c.pushOnce(bg, member, push.WakeStartFailed())
}

// retry ends batch's wake as e says with its unhandled events back to open
// after the backoff of their attempts.
func (c *Consumer) retry(ctx context.Context, member domain.MemberID, batch string, e store.WakeEnd) error {
	attempts := 0
	if s, err := c.cfg.Store.WakeState(ctx, member, batch); err == nil {
		for _, ev := range s.Events {
			attempts = max(attempts, ev.Attempts)
		}
	}
	next := c.cfg.Now().Add(backoff[min(attempts, len(backoff)-1)])
	e.Unhandled, e.NotBefore = store.MemberEventOpen, &next
	return c.end(ctx, batch, member, e)
}

// notStarted ends batch's wake whose one-off returned err without a
// result.
func (c *Consumer) notStarted(bg, ctx context.Context, member domain.MemberID, batch string, attempt int, err error) error {
	var unsupported *UnsupportedError
	var signedOut *SignedOutError
	switch {
	case cancelled(ctx):
		return c.cancelled(bg, ctx, member, batch)
	case errors.Is(err, ErrBusy):
		c.mu.Lock()
		c.busy[member] = c.cfg.Now()
		c.mu.Unlock()
		return ignoreConflict(c.cfg.Store.RequeueWake(bg, batch, attempt))
	case errors.As(err, &unsupported):
		h := store.WakeHold{Member: member, Reason: store.WakeHoldUnsupported, Agent: unsupported.Agent, Error: err.Error(), Since: c.cfg.Now()}
		if herr := c.hold(bg, h, push.AssistantWakePush{}); herr != nil {
			return herr
		}
		return c.end(bg, batch, member, store.WakeEnd{State: store.WakeSkipped, Reason: memberevent.HoldText(&h), Error: err.Error(),
			Unhandled: store.MemberEventInbox, Refund: true})
	case errors.As(err, &signedOut):
		h := store.WakeHold{Member: member, Reason: store.WakeHoldSignedOut, Agent: signedOut.Agent, Error: err.Error(), Since: c.cfg.Now()}
		if herr := c.hold(bg, h, push.WakeSignedOut()); herr != nil {
			return herr
		}
		return c.end(bg, batch, member, store.WakeEnd{State: store.WakeFailed, Ended: EndedFailed, Reason: memberevent.HoldText(&h), Error: err.Error(),
			Unhandled: store.MemberEventInbox, Refund: true})
	case errors.Is(err, ErrOff):
		return c.end(bg, batch, member, store.WakeEnd{State: store.WakeSkipped, Reason: "the Assistant is off: Settings → Assistant → Use the Assistant",
			Error: err.Error(), Unhandled: store.MemberEventInbox, Refund: true})
	}
	return c.failed(bg, member, batch, err)
}

// ended ends batch's wake whose one-off started and returned res.
func (c *Consumer) ended(bg, ctx context.Context, member domain.MemberID, batch string, state *store.WakeState, res Result) error {
	e := store.WakeEnd{Ended: res.Ended, Error: res.Error, Agent: res.Agent, Reply: res.Reply, Refund: true}
	switch res.Ended {
	case EndedDone:
		e.State, e.Unhandled = store.WakeDone, store.MemberEventInbox
		handled, err := c.handled(bg, member, batch)
		if err != nil {
			return err
		}
		if len(handled) < len(state.Events) {
			e.Reason = "the turn prepared nothing for it"
		}
		return c.end(bg, batch, member, e)
	case EndedCancelled:
		return c.cancelled(bg, ctx, member, batch)
	case EndedUsageLimit:
		until := c.cfg.Now().Add(UsageLimitHold)
		h := store.WakeHold{Member: member, Reason: store.WakeHoldUsageLimit, Agent: res.Agent, Error: res.Error, Since: c.cfg.Now(), Until: &until}
		if err := c.hold(bg, h, push.WakeUsageLimit(until)); err != nil {
			return err
		}
		e.State, e.Reason, e.Unhandled = store.WakeFailed, memberevent.HoldText(&h), store.MemberEventInbox
		return c.end(bg, batch, member, e)
	case EndedDeadline:
		e.State, e.Reason = store.WakeFailed, "the turn ran past 10 minutes and was stopped"
	default:
		e.State = store.WakeFailed
	}
	return c.retry(bg, member, batch, e)
}

// liftHolds releases the holds whose condition ended: a usage limit past
// its end, a sign-in recorded for the member's agent, or another agent.
func (c *Consumer) liftHolds(ctx context.Context) error {
	holds, err := c.cfg.Store.WakeHolds(ctx)
	if err != nil {
		return fmt.Errorf("wake: lift holds: %w", err)
	}
	now := c.cfg.Now()
	for _, h := range holds {
		lift := false
		switch h.Reason {
		case store.WakeHoldUsageLimit:
			lift = !memberevent.Holds(h, now)
		default:
			agent, aerr := c.cfg.Agents.AssistantAgent(ctx, h.Member)
			if aerr != nil {
				return fmt.Errorf("wake: lift the hold of %s: %w", h.Member, aerr)
			}
			lift = agent != h.Agent
			if !lift && h.Reason == store.WakeHoldSignedOut {
				if lift, err = c.cfg.Agents.AssistantSignedIn(ctx, h.Member, agent); err != nil {
					return fmt.Errorf("wake: lift the hold of %s: %w", h.Member, err)
				}
			}
		}
		if lift {
			if err = c.cfg.Store.ReleaseWakeHold(ctx, h); err != nil {
				return fmt.Errorf("wake: lift holds: %w", err)
			}
		}
	}
	return nil
}
