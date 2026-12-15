package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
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

// decideStart is decideConfinement for a launch or a sandbox start. A run
// held to a carried start that cannot be one starts as an ordinary session
// when its owner allowed one start; otherwise its owner is asked to, and
// the *carry.HeldError stays the start's error. A start that goes ahead
// carried, or allowed, withdraws the start requests of the held start it
// ends.
func (s *Scheduler) decideStart(ctx context.Context, entry *supervised, run *domain.Run, ws *domain.Workspace, member *domain.Member) error {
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
		if err == nil && carried {
			s.withdrawStarts(ctx, starts, run.ID)
		}
		return err
	}
	allowed, takeErr := starts.TakeStart(ctx, run.ID)
	if takeErr != nil {
		return fmt.Errorf("scheduler: read whether the owner let the session start: %w", takeErr)
	}
	if allowed {
		s.mu.Lock()
		entry.confined = carry.Confinement{Reason: held.Reason}
		s.mu.Unlock()
		s.withdrawStarts(ctx, starts, run.ID)
		return nil
	}
	// The refusal stays the start's error whether or not the request could
	// be raised.
	if _, raiseErr := starts.RequestStart(ctx, *run, held.Reason); raiseErr != nil {
		slog.Warn("scheduler: ask the owner to start a held session", "run", run.ID, "error", raiseErr)
	}
	return err
}

// withdrawStarts withdraws run's start requests for a start that goes
// ahead; the start goes ahead whether or not they could be withdrawn.
func (s *Scheduler) withdrawStarts(ctx context.Context, starts CarryStarts, run domain.RunID) {
	if err := starts.WithdrawStarts(ctx, run); err != nil {
		slog.Warn("scheduler: withdraw the start requests of a session that started", "run", run, "error", err)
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
	err := s.transitionLocked(context.WithoutCancel(ctx), entry.runID, entry.workspaceID, domain.RunProvisioning, domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+entry.startErr, "")
	s.mu.Unlock()
	s.publishSleep(entry)
	if err != nil {
		slog.Warn("scheduler: hold a launched session for its owner", "run", entry.runID, "error", err)
		return false
	}
	return true
}

// StartAgain builds a new sandbox for open session run, as a person's
// resume of a session with none does.
func (s *Scheduler) StartAgain(_ context.Context, run domain.RunID) error {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: session %s is not open", ErrNoLiveEnvironment, run)
	}
	s.goBuild(entry)
	return nil
}
