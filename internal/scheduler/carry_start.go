package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// SetCarryStarts sets what asks the owner of a held start to let it start
// as an ordinary session.
func (s *Scheduler) SetCarryStarts(c CarryStarts) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.CarryStarts = c
}

func (s *Scheduler) carryStarts() CarryStarts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.CarryStarts
}

// decideStart is decideConfinement for a launch, a sandbox start or a
// move. A run held to a carried start that cannot be one starts as an
// ordinary session when its owner allowed one start; otherwise the
// *carry.HeldError stays the start's error, and its caller asks the owner
// once the session is held (askToStart). A start that goes ahead carried,
// allowed or after a held start withdraws the start requests of the held
// start it ends; it reads only what is in memory to tell whether it ends
// one, so an ordinary start makes no carry read or write.
func (s *Scheduler) decideStart(ctx context.Context, entry *supervised, run *domain.Run, ws *domain.Workspace, member *domain.Member) error {
	s.mu.Lock()
	entry.allowedStart = false
	s.mu.Unlock()
	err := s.decideConfinement(ctx, entry, run, ws, member)
	starts := s.carryStarts()
	if starts == nil {
		return err
	}
	held, ok := errors.AsType[*carry.HeldError](err)
	if !ok {
		s.mu.Lock()
		carried := entry.confined.Confined
		s.mu.Unlock()
		if err == nil && (carried || run.HeldForOwnerAt != nil || domain.CarriedRefusal(run.Reason)) {
			s.withdrawStarts(ctx, starts, run.ID)
		}
		return err
	}
	allowed, takeErr := starts.TakeStart(ctx, run.ID)
	if takeErr != nil {
		return fmt.Errorf("scheduler: read whether the owner let the session start: %w", takeErr)
	}
	if !allowed {
		return err
	}
	s.mu.Lock()
	entry.confined = carry.Confinement{Reason: held.Reason}
	entry.allowedStart = true
	s.mu.Unlock()
	s.withdrawStarts(ctx, starts, run.ID)
	return nil
}

// withdrawStarts withdraws run's start requests for a start that goes
// ahead; the start goes ahead whether or not they could be withdrawn.
func (s *Scheduler) withdrawStarts(ctx context.Context, starts CarryStarts, run domain.RunID) {
	if err := starts.WithdrawStarts(ctx, run); err != nil {
		slog.Warn("scheduler: withdraw the start requests of a session that started", "run", run, "error", err)
	}
}

// askToStart asks the owner of run, whose start was held because of why,
// to let it start as an ordinary session. Its callers call it once the
// session is held, so an answer finds it held. The refusal stays the
// start's error whether or not the request could be raised.
func (s *Scheduler) askToStart(ctx context.Context, id domain.RunID, why reason.Reason) {
	starts := s.carryStarts()
	if starts == nil {
		return
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err == nil {
		_, err = starts.RequestStart(ctx, *run, why)
	}
	if err != nil {
		slog.Warn("scheduler: ask the owner to start a held session", "run", id, "error", err)
	}
}

// askHeld asks the owner of each recovered session held for them to
// start it, when the last server held it and did not ask.
func (s *Scheduler) askHeld(ctx context.Context, runs []*domain.Run) {
	starts := s.carryStarts()
	if starts == nil {
		return
	}
	for _, r := range runs {
		if r.Status != domain.RunNeedsAttention || r.HeldForOwnerAt == nil || !domain.CarriedRefusal(r.Reason) {
			continue
		}
		if err := starts.RequestHeldStart(ctx, *r); err != nil {
			slog.Warn("scheduler: recovery: ask the owner to start a held session", "run", r.ID, "error", err)
		}
	}
}

// holdLaunch leaves a launched run whose start was held open with no
// sandbox, needing attention with held as its start error, and reports
// whether it did: a run being stopped is not held.
func (s *Scheduler) holdLaunch(ctx context.Context, entry *supervised, held error) bool {
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.status != domain.RunProvisioning || entry.killStandsLocked() || entry.destroyPending {
		s.mu.Unlock()
		return false
	}
	s.sandboxGoneLocked(entry, held)
	err := s.transitionOutcomeLocked(context.WithoutCancel(ctx), entry.runID, entry.workspaceID, domain.RunProvisioning, domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+entry.startErr, "", causeHeld)
	s.mu.Unlock()
	s.noteUsage("held")
	s.publishSleep(entry)
	if err != nil {
		slog.Warn("scheduler: hold a launched session for its owner", "run", entry.runID, "error", err)
		return false
	}
	return true
}

// StartAgain builds a new sandbox for open session run, as a person's
// resume of a session with none does, once a build of it under way has
// ended: that build may have been held before the start was allowed.
func (s *Scheduler) StartAgain(_ context.Context, run domain.RunID) error {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: session %s is not open", ErrNoLiveEnvironment, run)
	}
	s.goMove(func() {
		ctx := context.WithValue(s.superCtx, resuming{}, true)
		err := s.buildEnded(ctx, entry)
		if err == nil {
			err = s.wake(ctx, entry)
		}
		if err != nil {
			slog.Info("scheduler: the sandbox of a session its owner let start did not start", "run", run, "error", err)
		}
	})
	return nil
}

// buildEnded waits until no build or wake of entry's sandbox is under way.
func (s *Scheduler) buildEnded(ctx context.Context, entry *supervised) error {
	for {
		s.mu.Lock()
		done := entry.waking
		s.mu.Unlock()
		if done == nil {
			return nil
		}
		select {
		case <-done:
		case <-ctx.Done():
			return fmt.Errorf("wait for the session's start under way: %w", ctx.Err())
		}
	}
}
