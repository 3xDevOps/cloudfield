package carry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// startWindow is how long an allowed start may be taken by a start of the
// session.
const startWindow = time.Hour

// Starter starts a stopped session again.
type Starter interface {
	StartAgain(ctx context.Context, run domain.RunID) error
}

// SetStarter sets what starts a session its owner allowed to start with
// their GitHub login.
func (s *Service) SetStarter(st Starter) { s.starter = st }

// RequestStart asks the owner of run's tree to start run, which cannot
// start as a carried session because of why, as an ordinary session with
// their GitHub login. The session stays stopped while the request waits.
func (s *Service) RequestStart(ctx context.Context, run domain.Run, why reason.Reason) (string, error) {
	r := Request{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: RequestStart, Result: string(why)}
	last, err := s.store.NewestCarryStart(ctx, run.ID, time.Time{})
	switch {
	case err == nil && RequestState(last.State) == RequestFailed:
		r.Failed = last.Failed
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", fmt.Errorf("carry: read the start requests of %s: %w", run.ID, err)
	}
	return s.Raise(ctx, r)
}

// maxFailed is the most runes of a failed start's error a start request
// keeps.
const maxFailed = 300

// FailStart records, on the start request the newest start of run took,
// that the start failed with err, screened for secrets and cut to
// maxFailed runes; the next start request of run shows it.
func (s *Service) FailStart(ctx context.Context, run domain.RunID, err error) error {
	failed := []rune(secretscreen.Text(err.Error()))
	if len(failed) > maxFailed {
		failed = append(failed[:maxFailed-1], '…')
	}
	if err := s.store.FailCarryStart(ctx, run, string(failed)); err != nil {
		return fmt.Errorf("carry: record the failed start of %s: %w", run, err)
	}
	return nil
}

// RequestHeldStart recovers the held start of run, held for its owner
// because of run.HeldReason. When its newest start request was allowed
// within startWindow and not taken, it starts run, whose start takes
// that allowance. Otherwise it raises a start request when none was raised
// since its status last changed, which each held start moves, or when the
// one raised was allowed and the window has passed.
func (s *Service) RequestHeldStart(ctx context.Context, run domain.Run) error {
	last, err := s.store.NewestCarryStart(ctx, run.ID, time.Time{})
	switch {
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("carry: read the start requests of %s: %w", run.ID, err)
	case err == nil && RequestState(last.State) == RequestAllowed && !last.DecidedAt.Before(s.now().Add(-startWindow)):
		if s.starter == nil {
			return nil
		}
		if err = s.starter.StartAgain(ctx, run.ID); err != nil {
			return fmt.Errorf("carry: start session %s: %w", run.ID, err)
		}
		return nil
	}
	var since time.Time
	if run.StatusChangedAt != nil {
		since = *run.StatusChangedAt
	}
	last, err = s.store.NewestCarryStart(ctx, run.ID, since)
	switch {
	case err == nil && RequestState(last.State) != RequestAllowed:
		return nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("carry: read the start requests of %s: %w", run.ID, err)
	}
	_, err = s.RequestStart(ctx, run, reason.Reason(run.HeldReason))
	return err
}

// TakeStart reports whether a start of run may go ahead with its owner's
// GitHub login, and uses up the allowance: one allowed request lets one
// start through within startWindow of the answer.
func (s *Service) TakeStart(ctx context.Context, run domain.RunID) (bool, error) {
	id, err := s.store.ConsumeCarryStart(ctx, run, s.now().Add(-startWindow))
	if err != nil {
		return false, fmt.Errorf("carry: take the allowed start of %s: %w", run, err)
	}
	return id != "", nil
}

// WithdrawStarts withdraws run's start requests, waiting or allowed and
// not taken: a start request belongs to the held start it was raised for,
// which a start of run that goes ahead ends.
func (s *Service) WithdrawStarts(ctx context.Context, run domain.RunID) error {
	gone, err := s.store.WithdrawCarryStarts(ctx, run, s.now())
	if err != nil {
		return fmt.Errorf("carry: withdraw the start requests of %s: %w", run, err)
	}
	var errs []error
	for _, r := range gone {
		errs = append(errs, s.sessions.HideRequest(ctx, run, r.ID))
	}
	return errors.Join(errs...)
}

// startAllowed tells the session and the timeline that by allowed r, then
// starts the session.
func (s *Service) startAllowed(ctx context.Context, run *domain.Run, r Request, name string, by domain.MemberID) error {
	words := reason.Reason(r.Result).Words()
	err := errors.Join(
		s.sessions.Message(ctx, run.ID, fmt.Sprintf("%s let this session start as an ordinary session, with their GitHub login. It could not start as a carried session: %s.", name, words), r.ID+":"+string(r.State)),
		s.sessions.Note(ctx, run.ID, by, fmt.Sprintf("%s let this session start once as an ordinary session, with their GitHub login (%s).", name, words), false))
	if s.starter != nil {
		if startErr := s.starter.StartAgain(ctx, run.ID); startErr != nil {
			err = errors.Join(err, fmt.Errorf("carry: start session %s: %w", run.ID, startErr))
		}
	}
	return err
}
