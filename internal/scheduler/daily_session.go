package scheduler

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// CurrentTurn is when the turn run's agent is in started; ok is false while
// the session is in none: not live, asleep, or between turns, whatever it
// waits on after one.
func (s *Scheduler) CurrentTurn(run domain.RunID) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[run]
	if e == nil || !e.status.Live() || e.asleep() || e.turnStartedAt.IsZero() || e.acp && e.betweenTurns {
		return time.Time{}, false
	}
	if e.activity == domain.ActivityWorking || e.activity == domain.ActivityNeedsYou && len(e.pendingInputs) > 0 || s.turnUnderSuccessLocked(e) {
		return e.turnStartedAt, true
	}
	return time.Time{}, false
}

// RetryPublishAsShown is RetryPublish of the branches a card showed: under
// the same hold as the try, it refuses when run's unpublished branches now
// read otherwise than shown, or when the try would commit, which only
// publishes commits already made.
func (s *Scheduler) RetryPublishAsShown(ctx context.Context, run *domain.Run, shown []protocol.RepublishBranch) ([]protocol.PublishRefusal, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), protocol.RunRepublishTimeout)
	defer cancel()
	defer context.AfterFunc(s.superCtx, cancel)()
	r, release, err := s.holdKept(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	now, err := s.publishRefusals(ctx, r)
	switch {
	case err != nil:
		release()
		return nil, err
	case !slices.Equal(protocol.RepublishBranches(now), shown):
		release()
		return nil, fmt.Errorf("%w: session %s's unpublished branches changed after the card was made; nothing was tried", store.ErrConflict, run.ID)
	case protocol.RepublishCommits(now):
		release()
		return nil, fmt.Errorf("%w: session %s has a failed commit, and publishing again from a card publishes only commits already made", ErrInvalidTransition, run.ID)
	}
	err = s.retryHeld(ctx, r)
	release()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("publish session %s's branches again: the try did not end within %s; the server tries again within the hour", run.ID, protocol.RunRepublishTimeout)
	}
	if err != nil {
		return nil, err
	}
	if r, err = s.cfg.Store.GetRun(ctx, run.ID); err != nil {
		return nil, fmt.Errorf("read session %s after publishing its branches again: %w", run.ID, err)
	}
	return s.publishRefusals(ctx, r)
}
