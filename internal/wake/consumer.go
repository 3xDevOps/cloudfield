// Package wake starts the turns a member's Assistant takes on its own: one
// per closed wake batch, as a one-off session with the batch's pack as its
// prompt, alone, within a deadline, and cancelled by the member's Pause,
// revoke or Off.
package wake

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The limits of a wake.
const (
	// Deadline is how long a wake turn may run.
	Deadline = 10 * time.Minute
	// OldBatch is how long after its batch closed a wake may still start.
	OldBatch = 60 * time.Minute
	// UsageLimitHold is how long a usage limit holds a member's wakes.
	UsageLimitHold = 60 * time.Minute
	// TickEvery is how often the consumer looks for batches to wake.
	TickEvery = 15 * time.Second
	// Keep is how long ended wakes are kept.
	Keep     = 30 * 24 * time.Hour
	dueLimit = 64
)

// How a one-off ended, in Result.Ended.
const (
	EndedDone       = "done"
	EndedDeadline   = "deadline"
	EndedCancelled  = "cancelled"
	EndedUsageLimit = "usage_limit"
	EndedFailed     = "failed"
)

// Spec is the one-off of a wake. Started stores the exec the one-off runs
// in; Sent is called just before the prompt is sent and, on an error, the
// one-off stops without sending it.
type Spec struct {
	Batch    string
	Member   domain.MemberID
	TreeRoot domain.RunID
	Level    string
	Prompt   string
	Methods  []string
	Deadline time.Duration
	Started  func(identity string) error
	Sent     func() error
}

// Result is how a one-off that started ended: Error is the real error, as
// is, for a failed one. Unsent says none of its prompt was written.
type Result struct {
	Agent, Ended, Error, Reply string
	Unsent                     bool
}

// The errors of a one-off that did not start.
var (
	// ErrBusy: the Assistant runs a person's turn or another one-off.
	ErrBusy = errors.New("assistant: the Assistant is busy with your conversation; the one-off waits for its turn to end")
	// ErrOff: the member's Assistant is off.
	ErrOff = errors.New("wake: the Assistant is off")
)

// UnsupportedError is a one-off refused because Agent cannot run one.
type UnsupportedError struct {
	Agent string
	Err   error
}

func (e *UnsupportedError) Error() string { return e.Err.Error() }
func (e *UnsupportedError) Unwrap() error { return e.Err }

// SignedOutError is a one-off refused because Agent has no sign-in.
type SignedOutError struct {
	Agent string
	Err   error
}

func (e *SignedOutError) Error() string { return e.Err.Error() }
func (e *SignedOutError) Unwrap() error { return e.Err }

// Runner runs one-off sessions of a member's Assistant.
type Runner interface {
	RunOneOff(ctx context.Context, member domain.MemberID, spec Spec) (Result, error)
	// StopOneOffExec stops the exec identity names; with "" it removes
	// the member's Assistant containers.
	StopOneOffExec(ctx context.Context, member domain.MemberID, identity string) error
}

// Agents tells which agent a member's Assistant runs and whether it has a
// sign-in for an agent.
type Agents interface {
	AssistantAgent(ctx context.Context, member domain.MemberID) (string, error)
	AssistantSignedIn(ctx context.Context, member domain.MemberID, agent string) (bool, error)
}

// Contexts opens the context a wake reads at: opening it again keeps it.
type Contexts interface {
	OpenWake(ctx context.Context, member domain.MemberID, batch, level string, tree domain.RunID) error
}

// Notifier sends a member's Assistant pushes.
type Notifier interface {
	AssistantWake(ctx context.Context, member domain.MemberID, p push.AssistantWakePush) error
}

// Eligibility tells whether a member's events in a workspace may wake
// their Assistant now.
type Eligibility interface {
	Eligible(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (memberevent.Eligibility, error)
}

// Store is what the consumer keeps.
type Store interface {
	DueWakeBatches(ctx context.Context, now time.Time, limit int) ([]*store.WakeBatch, error)
	WakeBatchWorkspaces(ctx context.Context, batch string) ([]domain.WorkspaceID, error)
	WakeBatches(ctx context.Context, member domain.MemberID) ([]*store.WakeBatch, error)
	ClaimWake(ctx context.Context, batch string, at time.Time) (*store.Wake, error)
	ClaimedWakes(ctx context.Context) ([]*store.Wake, error)
	GetWake(ctx context.Context, batch string) (*store.Wake, error)
	LiveWakes(ctx context.Context) ([]*store.Wake, error)
	MemberWakes(ctx context.Context, member domain.MemberID, since time.Time) ([]*store.Wake, error)
	StartWake(ctx context.Context, batch string, at time.Time, limit int) (store.WakeStart, error)
	RequeueWake(ctx context.Context, batch string, attempt int, at time.Time) error
	RecordWakeExec(ctx context.Context, batch string, attempt int, identity string) error
	MarkWakeSent(ctx context.Context, batch string, attempt int, at time.Time, promptBytes int, push store.WakePush) error
	PlaceUnplacedEvents(ctx context.Context, at time.Time) error
	NoteWakeCall(ctx context.Context, batch string, t store.WakeTry, card string) (store.WakeCalls, error)
	EndWake(ctx context.Context, batch string, at time.Time, e store.WakeEnd) (bool, error)
	PruneWakes(ctx context.Context, before time.Time) (int64, error)
	WakeState(ctx context.Context, member domain.MemberID, batch string) (*store.WakeState, error)
	HoldWakes(ctx context.Context, h store.WakeHold) error
	WakeHold(ctx context.Context, member domain.MemberID) (*store.WakeHold, error)
	WakeHolds(ctx context.Context) ([]*store.WakeHold, error)
	ReleaseWakeHold(ctx context.Context, h *store.WakeHold) error
	BudgetUse(ctx context.Context, member domain.MemberID, at time.Time) (store.BudgetUse, error)
	NoteOnce(ctx context.Context, member domain.MemberID, topic string, at time.Time) (bool, error)
	CancelMemberWakes(ctx context.Context, member domain.MemberID, reason string, at time.Time) ([]string, error)
	ForgetNote(ctx context.Context, member domain.MemberID, topic string, at time.Time) error
	PendingWakePushes(ctx context.Context) ([]*store.WakePush, error)
	MarkWakePushed(ctx context.Context, batch, topic string, at time.Time) error
	PruneBudgetCharges(ctx context.Context, before time.Time) (int64, error)
	WaitingMemberEvents(ctx context.Context, member domain.MemberID) ([]*store.MemberEvent, error)
	MissedMemberEvents(ctx context.Context, member domain.MemberID, since time.Time) (int, error)
	GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error)
}

// Config is what a Consumer needs. Pack renders a wake's state as its
// prompt; Handled lists the needs a wake recorded a pick for or parked a
// card for; HeldSince is when the member's Assistant was held after Off,
// nil for not held.
type Config struct {
	Store     Store
	Runner    Runner
	Agents    Agents
	Contexts  Contexts
	Notify    Notifier
	Eligible  Eligibility
	Pack      func(ctx context.Context, member domain.MemberID, s *store.WakeState) (string, error)
	Handled   func(ctx context.Context, member domain.MemberID, batch string) (map[string]bool, error)
	HeldSince func(ctx context.Context, member domain.MemberID) (*time.Time, error)
	Limits    store.BudgetLimits
	Now       func() time.Time
}

// Consumer starts wake turns.
type Consumer struct {
	cfg Config
	wg  sync.WaitGroup
	// noticeMu keeps one delivery of the pending pushes at a time, and
	// guards pushTries, the failed sends of each pending push.
	noticeMu  sync.Mutex
	pushTries map[string]int

	mu sync.Mutex
	// live is the cancel list: the wake each member has in progress.
	live map[domain.MemberID]*entry
	// busy is the claim each member's wake last found the Assistant busy for.
	busy map[domain.MemberID]busyMark
	// unfinished is the end of a member's wake that failed to be recorded;
	// it is tried again at each tick, and the member wakes again only once
	// it is.
	unfinished map[domain.MemberID]*pending
	// recovered is whether Recover has read the wakes a restart left live;
	// until it has, a tick tries it again and starts nothing. Recover and
	// Tick run on one goroutine.
	recovered bool
}

type entry struct {
	batch  string
	cancel context.CancelCauseFunc
}

type busyMark struct {
	batch, text string
	at          time.Time
}

type pending struct {
	end func(context.Context) error
}

// New returns a consumer of cfg.
func New(cfg Config) (*Consumer, error) {
	if cfg.Store == nil || cfg.Runner == nil || cfg.Agents == nil || cfg.Contexts == nil || cfg.Notify == nil || cfg.Eligible == nil ||
		cfg.Pack == nil || cfg.Handled == nil || cfg.HeldSince == nil || cfg.Limits.Wakes < 1 {
		return nil, errors.New("wake: the consumer needs every part of its config")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Consumer{cfg: cfg, live: map[domain.MemberID]*entry{}, busy: map[domain.MemberID]busyMark{},
		unfinished: map[domain.MemberID]*pending{}, pushTries: map[string]int{}}, nil
}

// Run ticks until ctx ends, the first tick recovering the wakes a restart
// cut short. When ctx ends, the wakes in progress are left as they are for
// the next start to recover.
func (c *Consumer) Run(ctx context.Context) error {
	defer c.Wait()
	tick := time.NewTicker(TickEvery)
	defer tick.Stop()
	var pruned time.Time
	for {
		if err := c.Tick(ctx); err != nil {
			slog.Error("wake: tick", "error", err)
		}
		if now := c.cfg.Now(); now.Sub(pruned) >= time.Hour {
			pruned = now
			if err := c.prune(ctx, now); err != nil {
				slog.Error("wake: prune", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (c *Consumer) prune(ctx context.Context, now time.Time) error {
	if _, err := c.cfg.Store.PruneWakes(ctx, now.Add(-Keep)); err != nil {
		return err
	}
	_, err := c.cfg.Store.PruneBudgetCharges(ctx, now.Add(-store.BudgetWindow))
	return err
}

// Wait waits for the wakes the consumer started.
func (c *Consumer) Wait() { c.wg.Wait() }

// Recover ends every wake a restart found starting or running: it stops
// its exec and never sends its prompt again. A wake the member or the
// breaker stopped ends as that stop says, its events to the inbox; any
// other is interrupted, its unhandled events back to open, and its charge
// stays. It tries every wake and returns the errors of those it could not
// end, which each tick tries again.
func (c *Consumer) Recover(ctx context.Context) error {
	live, err := c.cfg.Store.LiveWakes(ctx)
	if err != nil {
		return fmt.Errorf("wake: recover: %w", err)
	}
	c.recovered = true
	var errs []error
	for _, w := range live {
		if err = c.settle(ctx, w.Member, c.recovering(w)); err != nil {
			errs = append(errs, fmt.Errorf("wake: recover %s: %w", w.BatchID, err))
		}
	}
	return errors.Join(errs...)
}

// recovering is the end of w, retried until it is recorded; it stops w's
// exec only until that has succeeded once, since a later stop with no
// identity would stop the member's next conversation.
func (c *Consumer) recovering(w *store.Wake) func(context.Context) error {
	stopped := false
	return func(ctx context.Context) error {
		if !stopped {
			if err := c.cfg.Runner.StopOneOffExec(ctx, w.Member, w.ExecIdentity); err != nil {
				return fmt.Errorf("stop its exec: %w", err)
			}
			stopped = true
		}
		return c.honour(w.Member, w.BatchID, func(ctx context.Context) error {
			return c.end(ctx, w.BatchID, w.Member, fence{attempt: w.Attempt, from: w.State}, store.WakeEnd{State: store.WakeInterrupted,
				Reason: "the server restarted during this turn; it was not sent again", Unhandled: store.MemberEventOpen})
		})(ctx)
	}
}

// settle runs end, the end of member's wake, and keeps it to try again at
// each tick when it fails.
func (c *Consumer) settle(ctx context.Context, member domain.MemberID, end func(context.Context) error) error {
	if end == nil {
		return nil
	}
	if err := end(ctx); err != nil {
		c.mu.Lock()
		c.unfinished[member] = &pending{end: end}
		c.mu.Unlock()
		return err
	}
	return nil
}

func (c *Consumer) retryUnfinished(ctx context.Context) error {
	c.mu.Lock()
	todo := make(map[domain.MemberID]*pending, len(c.unfinished))
	for m, p := range c.unfinished {
		todo[m] = p
	}
	c.mu.Unlock()
	var errs []error
	for m, p := range todo {
		if err := p.end(ctx); err != nil {
			errs = append(errs, fmt.Errorf("wake: end the wake of %s: %w", m, err))
			continue
		}
		c.mu.Lock()
		if c.unfinished[m] == p {
			delete(c.unfinished, m)
		}
		c.mu.Unlock()
	}
	return errors.Join(errs...)
}

// candidate is a batch the consumer may wake.
type candidate struct {
	batch   string
	member  domain.MemberID
	tree    domain.RunID
	level   string
	due     time.Time
	claimed bool
}

// Tick recovers the wakes a restart left live until it has read them,
// starting nothing before, then ends the wakes whose end failed before, lifts the holds whose
// condition ended, sends the pushes wakes left, then starts a wake for each
// claimed wake and due batch of a member with none in progress. A failure
// of one member's part does not stop the others; Tick returns them all.
func (c *Consumer) Tick(ctx context.Context) error {
	var errs []error
	if !c.recovered {
		errs = append(errs, c.Recover(ctx))
		if !c.recovered {
			return errors.Join(errs...)
		}
	}
	errs = append(errs, c.retryUnfinished(ctx))
	if err := c.cfg.Store.PlaceUnplacedEvents(ctx, c.cfg.Now()); err != nil {
		return errors.Join(append(errs, fmt.Errorf("wake: tick: %w", err))...)
	}
	errs = append(errs, c.liftHolds(ctx), c.deliver(ctx))
	claimed, err := c.cfg.Store.ClaimedWakes(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("wake: tick: %w", err))...)
	}
	var cands []candidate
	taken := map[domain.MemberID]bool{}
	for _, w := range claimed {
		cands = append(cands, candidate{batch: w.BatchID, member: w.Member, tree: w.TreeRoot, level: w.Level, due: w.Due, claimed: true})
		taken[w.Member] = true
	}
	due, err := c.due(ctx, taken)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("wake: tick: %w", err))...)
	}
	for _, b := range due {
		d := *b.ClosedAt
		if b.NotBefore != nil && b.NotBefore.After(d) {
			d = *b.NotBefore
		}
		cands = append(cands, candidate{batch: b.ID, member: b.MemberID, tree: b.TreeRoot, level: b.Level, due: d})
	}
	for _, cand := range cands {
		wctx, ok := c.add(ctx, cand)
		if !ok {
			continue
		}
		c.wg.Go(func() {
			defer c.remove(cand.member)
			if err := c.wake(wctx, cand); err != nil {
				slog.Error("wake: turn", "batch", cand.batch, "member", cand.member, "error", err)
			}
			if err := c.deliver(context.WithoutCancel(wctx)); err != nil {
				slog.Error("wake: push", "member", cand.member, "error", err)
			}
		})
	}
	return errors.Join(errs...)
}

// due lists the first due batch of each member with no wake in progress,
// no unfinished end and none in taken, reading further until it finds one
// or has read them all.
func (c *Consumer) due(ctx context.Context, taken map[domain.MemberID]bool) ([]*store.WakeBatch, error) {
	for limit := dueLimit; ; limit *= 2 {
		due, err := c.cfg.Store.DueWakeBatches(ctx, c.cfg.Now(), limit)
		if err != nil {
			return nil, err
		}
		var free []*store.WakeBatch
		c.mu.Lock()
		for _, b := range due {
			if !taken[b.MemberID] && c.live[b.MemberID] == nil && c.unfinished[b.MemberID] == nil {
				free = append(free, b)
			}
		}
		c.mu.Unlock()
		if len(free) > 0 || len(due) < limit {
			return free, nil
		}
	}
}

// add puts cand on the cancel list unless its member has a wake in
// progress or an unfinished end.
func (c *Consumer) add(ctx context.Context, cand candidate) (context.Context, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live[cand.member] != nil || c.unfinished[cand.member] != nil {
		return nil, false
	}
	wctx, cancel := context.WithCancelCause(ctx)
	c.live[cand.member] = &entry{batch: cand.batch, cancel: cancel}
	return wctx, true
}

func (c *Consumer) remove(member domain.MemberID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.live[member]; e != nil {
		e.cancel(nil)
		delete(c.live, member)
	}
}

// The causes the consumer cancels a wake for; their text is its end reason.
var (
	ErrPaused    = errors.New("you paused your Assistant")
	ErrTurnedOff = errors.New("you turned the Assistant off")
)

// Revoked is the cause of a wake cancelled by a grant revoke in workspace
// ws.
func Revoked(ws string) error { return fmt.Errorf("you revoked the grant in workspace %s", ws) }

// stopCause is a stop the member or the breaker made: its wake ends as
// state, for reason, once its one-off has stopped.
type stopCause struct{ state, reason string }

func (s *stopCause) Error() string { return s.reason }

// Cancel ends member's wakes for cause: a claimed one at once, a starting
// or running one once its one-off has stopped, and none sends its prompt
// after Cancel returns. Their unhandled events go to the inbox.
func (c *Consumer) Cancel(ctx context.Context, member domain.MemberID, cause error) error {
	_, err := c.cfg.Store.CancelMemberWakes(ctx, member, cause.Error(), c.cfg.Now())
	c.stop(member, "", &stopCause{state: store.WakeCancelled, reason: cause.Error()})
	if err != nil {
		return fmt.Errorf("wake: cancel the wake of %s: %w", member, err)
	}
	return nil
}

// stop cancels member's wake in progress, if it is batch's or batch is "".
func (c *Consumer) stop(member domain.MemberID, batch string, cause *stopCause) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.live[member]; e != nil && (batch == "" || e.batch == batch) {
		e.cancel(cause)
	}
}

// NoteCall counts a call wake batch's turn made and, at the store's limits
// of calls that needed the member, stops it. It reports whether the turn
// must stop: the call stopped the wake, or the wake no longer runs.
func (c *Consumer) NoteCall(ctx context.Context, batch string, t store.WakeTry, card string) (bool, error) {
	calls, err := c.cfg.Store.NoteWakeCall(ctx, batch, t, card)
	if errors.Is(err, store.ErrConflict) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("wake: note a call of %s: %w", batch, err)
	}
	if calls.Stopped == "" {
		return false, nil
	}
	c.stop(calls.Member, batch, &stopCause{state: store.WakeStopped, reason: calls.Stopped})
	return true, nil
}

// honour wraps end, the end of member's wake batch, so a stop recorded on
// the wake wins.
func (c *Consumer) honour(member domain.MemberID, batch string, end func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		w, err := c.cfg.Store.GetWake(ctx, batch)
		if err != nil {
			return err
		}
		if w.StopState != "" {
			return c.end(ctx, batch, member, fence{attempt: w.Attempt, from: w.State}, store.WakeEnd{State: w.StopState, Ended: EndedCancelled, Reason: w.StopReason,
				Unhandled: store.MemberEventInbox, Refund: true})
		}
		return end(ctx)
	}
}

// fence is the try of a wake and the state it was last seen in, "" for
// any live one: an end of a wake no longer in them ends nothing.
type fence struct {
	attempt int
	from    string
}

// end ends batch's wake as e says, within f, with the needs its turn
// handled.
func (c *Consumer) end(ctx context.Context, batch string, member domain.MemberID, f fence, e store.WakeEnd) error {
	handled, err := c.handled(ctx, member, batch)
	if err != nil {
		return err
	}
	e.Handled, e.Attempt, e.From = handled, f.attempt, f.from
	_, err = c.cfg.Store.EndWake(ctx, batch, c.cfg.Now(), e)
	return err
}

func (c *Consumer) handled(ctx context.Context, member domain.MemberID, batch string) ([]string, error) {
	got, err := c.cfg.Handled(ctx, member, batch)
	if err != nil {
		return nil, fmt.Errorf("needs handled by wake %s: %w", batch, err)
	}
	out := make([]string, 0, len(got))
	for k, ok := range got {
		if ok {
			out = append(out, k)
		}
	}
	return out, nil
}
