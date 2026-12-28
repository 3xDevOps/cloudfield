package wake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// backoff is how long the events of a wake that could not start or run
// wait before the next, by the attempts they had.
var backoff = []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute}

const heldOffText = "held since you turned the Assistant off: review what resumes in Settings → Assistant, then choose Resume these"

// errHeldOff refuses a send while the member's Assistant is held after Off.
var errHeldOff = errors.New(heldOffText)

// wake takes cand from claim to end. ctx is cancelled with a *stopCause
// when the member or the breaker stops the wake, and with any other cause
// when the server shuts down, which leaves the wake for Recover; it is
// checked between steps and bounds the one-off, and the store writes use
// bg, which outlives it.
func (c *Consumer) wake(ctx context.Context, cand candidate) error {
	bg := context.WithoutCancel(ctx)
	member, batch := cand.member, cand.batch
	claimed := fence{from: store.WakeClaimed}
	if c.tooOld(cand) {
		if err := c.claim(bg, &cand); err != nil {
			return ignoreConflict(err)
		}
		return c.settle(bg, member, c.skipping(claimed, member, batch, tooOldText(cand)))
	}
	deny, err := c.ineligible(bg, member, batch)
	if err != nil {
		return err
	}
	if err = c.claim(bg, &cand); err != nil {
		return ignoreConflict(err)
	}
	if deny != nil {
		return c.settle(bg, member, func(ctx context.Context) error {
			return c.end(ctx, batch, member, claimed, store.WakeEnd{State: store.WakeSkipped, Reason: deny.reason, Unhandled: store.MemberEventInbox,
				Refund: true, Notice: deny.notice, Hold: deny.hold})
		})
	}
	if ctx.Err() != nil {
		return c.settle(bg, member, c.halted(ctx, claimed, member, batch))
	}
	if c.tooOld(cand) {
		return c.settle(bg, member, c.skipping(claimed, member, batch, tooOldText(cand)))
	}
	start, err := c.cfg.Store.StartWake(bg, batch, c.cfg.Now(), c.cfg.Limits.Wakes)
	var held *store.WakeHeldError
	switch {
	case errors.As(err, &held):
		return c.settle(bg, member, c.heldEnd(claimed, member, batch, held))
	case err != nil:
		return ignoreConflict(err)
	case !start.Started:
		return nil
	}
	end := c.run(ctx, bg, cand, start)
	if end == nil {
		return nil
	}
	return c.settle(bg, member, c.honour(member, batch, end))
}

// run takes cand's started wake to the end of its one-off and returns how
// the wake ends, nil to leave it for Recover.
func (c *Consumer) run(ctx, bg context.Context, cand candidate, start store.WakeStart) func(context.Context) error {
	member, batch := cand.member, cand.batch
	try, starting := fence{attempt: start.Attempt}, fence{attempt: start.Attempt, from: store.WakeStarting}
	if ctx.Err() != nil {
		return c.halted(ctx, try, member, batch)
	}
	state, err := c.cfg.Store.WakeState(bg, member, batch)
	if errors.Is(err, store.ErrWakeNothingLeft) {
		return func(context.Context) error { return nil }
	}
	if err != nil {
		return c.failing(starting, member, batch, err)
	}
	prompt, err := c.cfg.Pack(bg, member, state)
	if err != nil {
		return c.failing(starting, member, batch, err)
	}
	level := cmp.Or(cand.level, "outside")
	if err = c.cfg.Contexts.OpenWake(bg, member, batch, level, cand.tree); err != nil {
		return c.failing(starting, member, batch, err)
	}
	spec := Spec{Batch: batch, Member: member, TreeRoot: cand.tree, Level: level, Prompt: prompt, Methods: Methods, Deadline: Deadline,
		Started: func(identity string) error { return c.cfg.Store.RecordWakeExec(bg, batch, start.Attempt, identity) },
		Sent:    func() error { return c.sent(ctx, bg, member, batch, start.Attempt, len(prompt)) }}
	if ctx.Err() != nil {
		return c.halted(ctx, try, member, batch)
	}
	res, err := c.cfg.Runner.RunOneOff(ctx, member, spec)
	if ctx.Err() != nil {
		return c.halted(ctx, try, member, batch)
	}
	if err != nil {
		return c.notStarted(starting, member, batch, err)
	}
	return c.ended(try, member, batch, state, res)
}

// sent decides, just before the prompt is sent, whether it may be: the
// cancel list, then the hold after Off and the sign-in, then the store's
// Pause, Off, hold and revoke in the write that marks it sent.
func (c *Consumer) sent(ctx, bg context.Context, member domain.MemberID, batch string, attempt, size int) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	since, err := c.cfg.HeldSince(bg, member)
	if err != nil {
		return err
	}
	if since != nil {
		return errHeldOff
	}
	agent, err := c.cfg.Agents.AssistantAgent(bg, member)
	if err != nil {
		return err
	}
	in, err := c.cfg.Agents.AssistantSignedIn(bg, member, agent)
	if err != nil {
		return err
	}
	if !in {
		return &SignedOutError{Agent: agent, Err: fmt.Errorf("no sign-in for %s", agent)}
	}
	now := c.cfg.Now()
	push, err := c.budgetNotice(bg, member, now)
	if err != nil {
		return err
	}
	if err = c.cfg.Store.MarkWakeSent(bg, batch, attempt, now, size, push); err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.busy, member)
	c.mu.Unlock()
	return nil
}

func (c *Consumer) claim(ctx context.Context, cand *candidate) error {
	if cand.claimed {
		return nil
	}
	if _, err := c.cfg.Store.ClaimWake(ctx, cand.batch, c.cfg.Now()); err != nil {
		return err
	}
	cand.claimed = true
	return nil
}

func (c *Consumer) tooOld(cand candidate) bool { return c.cfg.Now().Sub(cand.due) > OldBatch }

func tooOldText(cand candidate) string {
	return "too old to prepare: closed at " + cand.due.UTC().Format("2006-01-02 15:04 UTC")
}

func ignoreConflict(err error) error {
	if errors.Is(err, store.ErrConflict) {
		return nil
	}
	return err
}

// denial is why a batch may not wake, and the push its skip calls for.
// denial is why a batch may not wake: the reason its wake ends with, and
// the push and hold that end records, if any.
type denial struct {
	reason, notice string
	hold           *store.WakeHold
}

// ineligible is why member's batch may not wake now, nil when it may: the
// eligibility of every workspace its events name, then the sign-in of the
// member's agent, whose absence holds their wakes from the wake's end.
func (c *Consumer) ineligible(ctx context.Context, member domain.MemberID, batch string) (*denial, error) {
	wss, err := c.cfg.Store.WakeBatchWorkspaces(ctx, batch)
	if err != nil {
		return nil, err
	}
	if len(wss) == 0 {
		wss = []domain.WorkspaceID{""}
	}
	for _, ws := range wss {
		e, eerr := c.cfg.Eligible.Eligible(ctx, member, ws)
		if eerr != nil {
			return nil, eerr
		}
		if !e.Wake {
			return &denial{reason: e.Reason}, nil
		}
	}
	agent, err := c.cfg.Agents.AssistantAgent(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("wake: the agent of %s: %w", member, err)
	}
	in, err := c.cfg.Agents.AssistantSignedIn(ctx, member, agent)
	if err != nil {
		return nil, fmt.Errorf("wake: the sign-in of %s: %w", member, err)
	}
	if in {
		return nil, nil
	}
	h := store.WakeHold{Member: member, Reason: store.WakeHoldSignedOut, Agent: agent, Error: "no sign-in for " + agent, Since: c.cfg.Now()}
	return &denial{reason: memberevent.HoldText(&h), notice: store.WakeNoticeSignedOut, hold: &h}, nil
}

// halted is how batch's wake ends after ctx was cancelled: as the member's
// or the breaker's stop says, or nil for a shutdown.
func (c *Consumer) halted(ctx context.Context, f fence, member domain.MemberID, batch string) func(context.Context) error {
	var stop *stopCause
	if !errors.As(context.Cause(ctx), &stop) {
		return nil
	}
	return func(ctx context.Context) error {
		return c.end(ctx, batch, member, f, store.WakeEnd{State: stop.state, Ended: EndedCancelled, Reason: stop.reason,
			Unhandled: store.MemberEventInbox, Refund: true})
	}
}

// heldEnd is how batch's wake ends that the store refused for held.
func (c *Consumer) heldEnd(f fence, member domain.MemberID, batch string, held *store.WakeHeldError) func(context.Context) error {
	reason := ""
	switch held.Cause {
	case store.WakeHeldPaused:
		reason = ErrPaused.Error()
	case store.WakeHeldOff:
		reason = ErrTurnedOff.Error()
	case store.WakeHeldRevoked:
		reason = Revoked(held.Workspace).Error()
	default:
		return c.skipping(f, member, batch, memberevent.HoldText(held.Hold))
	}
	return func(ctx context.Context) error {
		return c.end(ctx, batch, member, f, store.WakeEnd{State: store.WakeCancelled, Ended: EndedCancelled, Reason: reason,
			Unhandled: store.MemberEventInbox, Refund: true})
	}
}

func (c *Consumer) skipping(f fence, member domain.MemberID, batch, reason string) func(context.Context) error {
	return func(ctx context.Context) error {
		return c.end(ctx, batch, member, f, store.WakeEnd{State: store.WakeSkipped, Reason: reason, Unhandled: store.MemberEventInbox, Refund: true})
	}
}

// holding ends batch's wake as e says with its unhandled events in the
// inbox, holding h's member's wakes from that end on.
func (c *Consumer) holding(f fence, h store.WakeHold, batch string, e store.WakeEnd) func(context.Context) error {
	e.Unhandled, e.Hold = store.MemberEventInbox, &h
	return func(ctx context.Context) error { return c.end(ctx, batch, h.Member, f, e) }
}

// failing is how a started wake ends whose one-off did not start: its
// charge is refunded and its events wait for a retry.
func (c *Consumer) failing(f fence, member domain.MemberID, batch string, cause error) func(context.Context) error {
	return func(ctx context.Context) error {
		return c.retry(ctx, f, member, batch, store.WakeEnd{State: store.WakeFailed, Ended: EndedFailed, Error: cause.Error(), Refund: true,
			Notice: store.WakeNoticeStartFailed})
	}
}

// retry ends batch's wake as e says with its unhandled events back to open
// after the backoff of their attempts. A wake the read finds with nothing
// left has ended skipped.
func (c *Consumer) retry(ctx context.Context, f fence, member domain.MemberID, batch string, e store.WakeEnd) error {
	s, err := c.cfg.Store.WakeState(ctx, member, batch)
	if errors.Is(err, store.ErrWakeNothingLeft) {
		return nil
	}
	if err != nil {
		return err
	}
	attempts := 0
	for _, ev := range s.Events {
		attempts = max(attempts, ev.Attempts)
	}
	next := c.cfg.Now().Add(backoff[min(attempts, len(backoff)-1)])
	e.Unhandled, e.NotBefore = store.MemberEventOpen, &next
	return c.end(ctx, batch, member, f, e)
}

// notStarted is how batch's wake ends whose one-off returned err without a
// result.
func (c *Consumer) notStarted(f fence, member domain.MemberID, batch string, err error) func(context.Context) error {
	var unsupported *UnsupportedError
	var signedOut *SignedOutError
	var held *store.WakeHeldError
	now := c.cfg.Now()
	switch {
	case errors.Is(err, ErrBusy):
		c.mu.Lock()
		c.busy[member] = busyMark{batch: batch, text: err.Error(), at: now}
		c.mu.Unlock()
		return func(ctx context.Context) error {
			return ignoreConflict(c.cfg.Store.RequeueWake(ctx, batch, f.attempt, c.cfg.Now()))
		}
	case errors.As(err, &held):
		return c.heldEnd(f, member, batch, held)
	case errors.Is(err, errHeldOff):
		return c.skipping(f, member, batch, heldOffText)
	case errors.Is(err, store.ErrConflict):
		return func(context.Context) error { return nil }
	case errors.As(err, &unsupported):
		h := store.WakeHold{Member: member, Reason: store.WakeHoldUnsupported, Agent: unsupported.Agent, Error: err.Error(), Since: now}
		return c.holding(f, h, batch, store.WakeEnd{State: store.WakeSkipped, Reason: memberevent.HoldText(&h), Error: err.Error(), Refund: true})
	case errors.As(err, &signedOut):
		h := store.WakeHold{Member: member, Reason: store.WakeHoldSignedOut, Agent: signedOut.Agent, Error: err.Error(), Since: now}
		return c.holding(f, h, batch, store.WakeEnd{State: store.WakeFailed, Ended: EndedFailed, Reason: memberevent.HoldText(&h), Error: err.Error(),
			Refund: true, Notice: store.WakeNoticeSignedOut})
	case errors.Is(err, ErrOff):
		return c.skipping(f, member, batch, "the Assistant is off: Settings → Assistant → Use the Assistant")
	}
	return c.failing(f, member, batch, err)
}

// ended is how batch's wake ends whose one-off started and returned res.
func (c *Consumer) ended(f fence, member domain.MemberID, batch string, state *store.WakeState, res Result) func(context.Context) error {
	e := store.WakeEnd{Ended: res.Ended, Error: res.Error, Agent: res.Agent, Reply: res.Reply, Refund: true, Unsent: res.Unsent}
	switch res.Ended {
	case EndedDone:
		return func(ctx context.Context) error {
			handled, err := c.handled(ctx, member, batch)
			if err != nil {
				return err
			}
			e.State, e.Unhandled = store.WakeDone, store.MemberEventInbox
			if len(handled) < len(state.Events) {
				e.Reason = "the turn prepared nothing for it"
			}
			return c.end(ctx, batch, member, f, e)
		}
	case EndedCancelled:
		e.State, e.Reason, e.Unhandled = store.WakeCancelled, "you stopped this turn", store.MemberEventInbox
		return func(ctx context.Context) error { return c.end(ctx, batch, member, f, e) }
	case EndedUsageLimit:
		until := c.cfg.Now().Add(UsageLimitHold)
		h := store.WakeHold{Member: member, Reason: store.WakeHoldUsageLimit, Agent: res.Agent, Error: res.Error, Since: c.cfg.Now(), Until: &until}
		e.State, e.Reason, e.Notice = store.WakeFailed, memberevent.HoldText(&h), store.WakeNoticeUsageLimit
		return c.holding(f, h, batch, e)
	case EndedDeadline:
		e.State, e.Reason = store.WakeFailed, "the turn ran past 10 minutes and was stopped"
	default:
		e.State = store.WakeFailed
	}
	return func(ctx context.Context) error { return c.retry(ctx, f, member, batch, e) }
}
