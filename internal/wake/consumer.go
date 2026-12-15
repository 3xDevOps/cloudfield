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

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberevent"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	Keep = 30 * 24 * time.Hour
	// maxInRow and maxStopped end a wake whose calls needed the member.
	maxInRow   = 3
	maxStopped = 10
	dueLimit   = 64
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
// is, for a failed one.
type Result struct {
	Agent, Ended, Error, Reply string
}

// The errors of a one-off that did not start.
var (
	// ErrBusy: the Assistant runs a person's turn or another one-off.
	ErrBusy = errors.New("wake: the Assistant is busy")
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
	RequeueWake(ctx context.Context, batch string, attempt int) error
	RecordWakeExec(ctx context.Context, batch string, attempt int, identity string) error
	MarkWakeSent(ctx context.Context, batch string, attempt int, at time.Time, promptBytes int) error
	PlaceUnplacedEvents(ctx context.Context, at time.Time) error
	NoteWakeCall(ctx context.Context, batch string, t store.WakeTry, card string) (int, int, error)
	EndWake(ctx context.Context, batch string, at time.Time, e store.WakeEnd) (bool, error)
	PruneWakes(ctx context.Context, before time.Time) (int64, error)
	WakeState(ctx context.Context, member domain.MemberID, batch string) (*store.WakeState, error)
	HoldWakes(ctx context.Context, h store.WakeHold) error
	WakeHold(ctx context.Context, member domain.MemberID) (*store.WakeHold, error)
	WakeHolds(ctx context.Context) ([]*store.WakeHold, error)
	ReleaseWakeHold(ctx context.Context, h *store.WakeHold) error
	BudgetUse(ctx context.Context, member domain.MemberID, at time.Time) (store.BudgetUse, error)
	NoteOnce(ctx context.Context, member domain.MemberID, topic string, at time.Time) (bool, error)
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

	mu sync.Mutex
	// live is the cancel list: the wake each member has in progress.
	live map[domain.MemberID]*entry
	// busy is when a member's wake last found the Assistant busy.
	busy map[domain.MemberID]time.Time
}

type entry struct {
	batch  string
	cancel context.CancelCauseFunc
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
	return &Consumer{cfg: cfg, live: map[domain.MemberID]*entry{}, busy: map[domain.MemberID]time.Time{}}, nil
}

// Run recovers the wakes a restart cut short, then ticks until ctx ends.
func (c *Consumer) Run(ctx context.Context) error {
	defer c.Wait()
	if err := c.Recover(ctx); err != nil {
		return err
	}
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
// its exec and never sends its prompt again; its unhandled events return
// to open, and its charge stays.
func (c *Consumer) Recover(ctx context.Context) error {
	live, err := c.cfg.Store.LiveWakes(ctx)
	if err != nil {
		return fmt.Errorf("wake: recover: %w", err)
	}
	for _, w := range live {
		if err = c.cfg.Runner.StopOneOffExec(ctx, w.Member, w.ExecIdentity); err != nil {
			return fmt.Errorf("wake: recover %s: stop its exec: %w", w.BatchID, err)
		}
		handled, err := c.handled(ctx, w.Member, w.BatchID)
		if err != nil {
			return fmt.Errorf("wake: recover %s: %w", w.BatchID, err)
		}
		if _, err = c.cfg.Store.EndWake(ctx, w.BatchID, c.cfg.Now(), store.WakeEnd{State: store.WakeInterrupted,
			Reason: "the server restarted during this turn; it was not sent again", Unhandled: store.MemberEventOpen, Handled: handled}); err != nil {
			return fmt.Errorf("wake: recover %s: %w", w.BatchID, err)
		}
	}
	return nil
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

// Tick lifts the holds whose condition ended, then starts a wake for each
// claimed wake and due batch of a member with none in progress.
func (c *Consumer) Tick(ctx context.Context) error {
	if err := c.cfg.Store.PlaceUnplacedEvents(ctx, c.cfg.Now()); err != nil {
		return fmt.Errorf("wake: tick: %w", err)
	}
	if err := c.liftHolds(ctx); err != nil {
		return err
	}
	claimed, err := c.cfg.Store.ClaimedWakes(ctx)
	if err != nil {
		return fmt.Errorf("wake: tick: %w", err)
	}
	var cands []candidate
	for _, w := range claimed {
		cands = append(cands, candidate{batch: w.BatchID, member: w.Member, tree: w.TreeRoot, level: w.Level, due: w.Due, claimed: true})
	}
	due, err := c.cfg.Store.DueWakeBatches(ctx, c.cfg.Now(), dueLimit)
	if err != nil {
		return fmt.Errorf("wake: tick: %w", err)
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
		})
	}
	return nil
}

// add puts cand on the cancel list unless its member has a wake in
// progress.
func (c *Consumer) add(ctx context.Context, cand candidate) (context.Context, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live[cand.member] != nil {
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

// Cancel ends member's wake in progress, claimed, starting or running, for
// cause: a wake cancelled before its prompt was sent never sends it. Its
// unhandled events go to the inbox.
func (c *Consumer) Cancel(ctx context.Context, member domain.MemberID, cause error) error {
	c.mu.Lock()
	if e := c.live[member]; e != nil {
		e.cancel(cause)
	}
	c.mu.Unlock()
	wakes, err := c.cfg.Store.MemberWakes(ctx, member, c.cfg.Now().Add(-Keep))
	if err != nil {
		return fmt.Errorf("wake: cancel the wake of %s: %w", member, err)
	}
	for _, w := range wakes {
		if w.State != store.WakeClaimed && w.State != store.WakeStarting && w.State != store.WakeRunning {
			continue
		}
		if err = c.end(ctx, w.BatchID, member, store.WakeEnd{State: store.WakeCancelled, Ended: EndedCancelled, Reason: cause.Error(),
			Unhandled: store.MemberEventInbox, Refund: true}); err != nil {
			return fmt.Errorf("wake: cancel the wake of %s: %w", member, err)
		}
	}
	return nil
}

// NoteCall counts a call wake batch's turn made and, at 3 parked or refused
// calls in a row or 10 in the wake, stops it. It reports whether the wake
// was stopped.
func (c *Consumer) NoteCall(ctx context.Context, batch string, t store.WakeTry, card string) (bool, error) {
	inRow, total, err := c.cfg.Store.NoteWakeCall(ctx, batch, t, card)
	if err != nil {
		return false, fmt.Errorf("wake: note a call of %s: %w", batch, err)
	}
	reason := ""
	switch {
	case inRow >= maxInRow:
		reason = fmt.Sprintf("stopped after %d steps in a row needed you", maxInRow)
	case total >= maxStopped:
		reason = fmt.Sprintf("stopped after %d steps needed you", maxStopped)
	default:
		return false, nil
	}
	w, err := c.cfg.Store.GetWake(ctx, batch)
	if err != nil {
		return false, fmt.Errorf("wake: stop %s: %w", batch, err)
	}
	if err = c.end(ctx, batch, w.Member, store.WakeEnd{State: store.WakeStopped, Ended: EndedCancelled, Reason: reason,
		Unhandled: store.MemberEventInbox}); err != nil {
		return false, fmt.Errorf("wake: stop %s: %w", batch, err)
	}
	c.mu.Lock()
	if e := c.live[w.Member]; e != nil && e.batch == batch {
		e.cancel(errors.New(reason))
	}
	c.mu.Unlock()
	return true, nil
}

// end ends batch's wake as e says, with the needs its turn handled.
func (c *Consumer) end(ctx context.Context, batch string, member domain.MemberID, e store.WakeEnd) error {
	handled, err := c.handled(ctx, member, batch)
	if err != nil {
		return err
	}
	e.Handled = handled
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
