package scheduler

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
)

func (s *Scheduler) SwitchAgent(ctx context.Context, id domain.RunID, owner, target domain.MemberID, agent, handoff string, admit func(func() error) error) error {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if run.MemberID != owner {
		return fmt.Errorf("%w: only the session owner can switch its agent or account", permissions.ErrDenied)
	}
	awake, err := s.holdAwake(ctx, id)
	if err != nil {
		return err
	}
	defer awake()
	s.mu.Lock()
	entry := s.runs[id]
	s.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("%w: the session has no live sandbox", ErrInvalidTransition)
	}
	if err := entry.lockLifecycle(ctx); err != nil {
		return err
	}
	run, err = s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		entry.lifecycleMu.Unlock()
		return err
	}
	if run.Mode == domain.LaunchHeadless || (agent != run.Harness && !run.ACP) || (!run.ACP && handoff != "") {
		entry.lifecycleMu.Unlock()
		return fmt.Errorf("%w: changing agents or sending handoff notes requires Enhanced mode", ErrInvalidTransition)
	}
	if agent == run.Harness {
		agent = ""
	}
	err = admit(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.usageMovableLocked(entry, !run.ACP) || entry.finalizing || entry.moving || entry.exitObserved {
			return fmt.Errorf("%w: the session cannot switch agent or account in its current state", ErrInvalidTransition)
		}
		entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
		return nil
	})
	entry.lifecycleMu.Unlock()
	if err != nil {
		return err
	}
	moveCtx, cancel := context.WithTimeout(s.superCtx, usageMoveTimeout)
	defer cancel()
	outcome, reason := s.moveAccount(moveCtx, entry, accountMove{
		actor: owner, target: domain.AccountOf(target), agent: agent, handoff: handoff,
	})
	switch outcome {
	case usageContinued:
		return nil
	case usageShutdown:
		return s.superCtx.Err()
	case usageFailed:
		s.finalizeWithReason(entry, reason)
	default:
		s.releaseMoveClaim(entry)
	}
	return errors.New(reason)
}
