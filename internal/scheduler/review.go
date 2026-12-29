package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Review records what actor did with a run's outcome. complete accepts it:
// a live run closes as completed the way CloseRun closes one, the end
// writing the acceptance with the status, and a completed run only records
// the acceptance. later puts a reported success
// off and leaves the run where it is; not-yet withdraws it from a live run,
// which then awaits no review. After either, a new success report asks
// again.
// reportedOnly completes a live run only when its reported success awaits
// review, judged here and again by closeRun under the run's lifecycle lock,
// which Relaunch also holds, so a run completed and reopened in between is
// not closed; a completed run's acceptance requires it still completed
// under s.mu.
func (s *Scheduler) Review(ctx context.Context, run domain.RunID, actor domain.MemberID, action string, reportedOnly bool) (*domain.Run, error) {
	var awaiting []domain.RunReview
	if reportedOnly {
		awaiting = []domain.RunReview{domain.ReviewReady}
	}
	return s.review(ctx, run, actor, action, awaiting, nil, nil)
}

// ReviewFinished is Review's complete of a run in Finished: review, for
// Mark all complete: a live run's review must be one of awaiting.
// confirmed is asked under s.mu wherever the close or the acceptance is
// decided, and the run's lifecycle lock for a live run's close, with
// whether the run is paused; its error refuses it. It does not wait for a
// live run's end, which goes on and writes the acceptance, so one call can
// close many runs inside a caller's time limit; the run it returns is
// still live then. A session whose agent works on under its success is
// refused with ErrWorksOn.
func (s *Scheduler) ReviewFinished(ctx context.Context, run domain.RunID, actor domain.MemberID, awaiting []domain.RunReview, confirmed func(paused bool) error) (*domain.Run, error) {
	ctx = context.WithValue(ctx, answerKey{}, time.Now())
	works := func() error { return fmt.Errorf("%w: session %s", ErrWorksOn, run) }
	if sess := s.acp.session(run); sess != nil && sess.State().TurnInFlight {
		return nil, works()
	}
	return s.review(ctx, run, actor, protocol.RunReviewComplete, awaiting, nil, func(paused bool) error {
		if entry := s.runs[run]; entry != nil && s.worksUnderSuccessLocked(entry) {
			return works()
		}
		return confirmed(paused)
	})
}

// CloseForParent closes a child run as actor when its parent closed with
// outcome: as CloseRun, or for a completed parent as Review's complete.
// attached is asked under the locks the close or the acceptance commits
// under, and its error refuses it.
func (s *Scheduler) CloseForParent(ctx context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus, attached func() error) error {
	if outcome == domain.RunCompleted {
		_, err := s.review(ctx, run, actor, protocol.RunReviewComplete, nil, attached, nil)
		return err
	}
	spec := humanClose(outcome, actor)
	spec.allowed = attached
	return refusedAs(s.closeByMember(ctx, run, spec), attached)
}

// refusedAs is allowed's refusal when err is a write that found the child
// detached, and err otherwise.
func refusedAs(err error, allowed func() error) error {
	if allowed != nil && errors.Is(err, store.ErrConflict) {
		if refusal := allowed(); refusal != nil {
			return refusal
		}
	}
	return err
}

// review is Review; allowed guards a parent's close of its child, and
// confirmed a Mark all complete's.
func (s *Scheduler) review(ctx context.Context, run domain.RunID, actor domain.MemberID, action string, awaiting []domain.RunReview, allowed func() error, confirmed func(paused bool) error) (*domain.Run, error) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	switch action {
	case protocol.RunReviewLater:
		if r.Review != domain.ReviewReady && r.Review != domain.ReviewLater {
			return nil, fmt.Errorf("%w: session %s has no reported success to review later", ErrInvalidTransition, run)
		}
		return s.setReview(ctx, run, actor, nil, domain.ReviewLater, domain.ReviewReady)
	case protocol.RunReviewNotYet:
		if r.Review != domain.ReviewReady && r.Review != domain.ReviewLater {
			return nil, fmt.Errorf("%w: session %s has no reported success to mark not finished", ErrInvalidTransition, run)
		}
		return s.setReview(ctx, run, actor, nil, "", domain.ReviewReady, domain.ReviewLater)
	case protocol.RunReviewComplete:
	default:
		return nil, fmt.Errorf("%w: review action must be %q, %q or %q, got %q", ErrInvalidTransition,
			protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet, action)
	}
	switch {
	case r.Review == domain.ReviewAccepted:
		return r, nil
	case r.Status.Live() && awaiting != nil && !slices.Contains(awaiting, r.Review):
		return nil, fmt.Errorf("%w: session %s", ErrReviewNotReported, run)
	case r.Status.Live():
		spec := humanClose(domain.RunCompleted, actor)
		spec.awaiting = awaiting
		spec.allowed, spec.confirmed = allowed, confirmed
		spec.accept = true
		var closed, ending bool
		spec.wrote, spec.ending = &closed, &ending
		if err := s.closeRun(ctx, run, spec); err != nil {
			return nil, refusedAs(err, allowed)
		}
		if err := s.dismissFinished(ctx, run, actor); err != nil {
			return nil, err
		}
		if ending {
			return s.cfg.Store.GetRun(ctx, run)
		}
		if !closed && confirmed != nil {
			// It closed meanwhile, not by this close.
			return s.acceptConfirmed(ctx, run, actor, confirmed)
		}
		fresh, err := s.setReview(ctx, run, actor, allowed, domain.ReviewAccepted, "", domain.ReviewReady, domain.ReviewLater)
		if err != nil && closed && allowed != nil && allowed() != nil {
			// The close took effect while attached; only the acceptance is refused.
			return s.cfg.Store.GetRun(ctx, run)
		}
		return fresh, err
	case r.Status != domain.RunCompleted:
		return nil, fmt.Errorf("%w: a %s session cannot be marked complete", ErrInvalidTransition, r.Status)
	case confirmed != nil:
		return s.acceptConfirmed(ctx, run, actor, confirmed)
	}
	return s.setReview(ctx, run, actor, allowed, domain.ReviewAccepted, "", domain.ReviewReady, domain.ReviewLater)
}

// acceptConfirmed accepts a completed run's outcome once confirmed, asked
// under s.mu, allows it.
func (s *Scheduler) acceptConfirmed(ctx context.Context, run domain.RunID, actor domain.MemberID, confirmed func(paused bool) error) (*domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if refusal := confirmed(s.pausedLocked(run)); refusal != nil {
		return nil, refusal
	}
	return s.setReviewLocked(ctx, run, actor, nil, domain.ReviewAccepted, "", domain.ReviewReady, domain.ReviewLater)
}

// setReview moves the run's review and announces it. s.mu orders the write
// and its event against the run.status events that also carry the review,
// and against a Relaunch that reopens the run between its close and here.
// Only a completed run is accepted and only a live one is not finished yet:
// a completed run that dropped its review would read as an ordinary close.
// allowed, when set, is asked under s.mu, and its error refuses the move.
func (s *Scheduler) setReview(ctx context.Context, run domain.RunID, actor domain.MemberID, allowed func() error, review domain.RunReview, from ...domain.RunReview) (*domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setReviewLocked(ctx, run, actor, allowed, review, from...)
}

// setReviewLocked is setReview for a caller that holds s.mu.
func (s *Scheduler) setReviewLocked(ctx context.Context, run domain.RunID, actor domain.MemberID, allowed func() error, review domain.RunReview, from ...domain.RunReview) (*domain.Run, error) {
	if allowed != nil {
		if err := allowed(); err != nil {
			return nil, err
		}
	}
	if review == domain.ReviewAccepted || review == "" {
		current, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return nil, err
		}
		if review == domain.ReviewAccepted && current.Status != domain.RunCompleted {
			return nil, fmt.Errorf("%w: session %s is %s, not completed", ErrInvalidTransition, run, current.Status)
		}
		if review == "" && !current.Status.Live() {
			return nil, fmt.Errorf("%w: session %s is %s; relaunch it to keep working", ErrInvalidTransition, run, current.Status)
		}
	}
	write := s.cfg.Store.SetRunReview
	if allowed != nil {
		write = s.cfg.Store.SetAttachedRunReview
	}
	stamp, changed, err := write(ctx, run, review, from...)
	if err != nil {
		return nil, err
	}
	if entry := s.runs[run]; changed && review == "" && entry != nil {
		// The member withdrew the success, so the agent's next turn no
		// longer runs under it.
		entry.answeredAt = time.Now().UTC()
		if err = s.writeSidecar(entry.sidecar()); err != nil {
			slog.Warn("scheduler: record the withdrawn success", "run", run, "error", err)
		}
	}
	if !changed && allowed != nil {
		if refusal := allowed(); refusal != nil {
			return nil, refusal
		}
	}
	fresh, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	if !changed {
		if fresh.Review != review {
			return nil, fmt.Errorf("%w: session %s review is %q", ErrInvalidTransition, run, fresh.Review)
		}
		return fresh, nil
	}
	s.publish(ctx, events.Event{
		WorkspaceID: fresh.WorkspaceID,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.RunReviewPayload{Review: stamp.Review, ReviewChangedAt: stamp.ReviewChangedAt, StatusSeq: stamp.StatusSeq},
	})
	return fresh, nil
}
