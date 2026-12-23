package children

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// maxResumeTries is how often a resume a parent's message asked for is
// refused, for another reason than room, before the parent is told.
const maxResumeTries = 3

// loadKept reads which subsessions are kept open, for their next change to
// have them checked again.
func (s *Service) loadKept(ctx context.Context) error {
	kept, err := s.cfg.Store.ChildReturnsInState(ctx, domain.ChildReturnKept)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range kept {
		s.kept[r.Run] = true
	}
	return nil
}

// goReturns runs one pass over the subsessions that reported success and
// those their parent's message is bringing back, off the reconcile loop: a
// check reads whole checkouts. A pass that still runs takes the next one's
// place.
func (s *Service) goReturns(ctx context.Context) {
	s.mu.Lock()
	busy := s.returning
	s.returning = true
	s.mu.Unlock()
	if busy {
		return
	}
	s.passes.Go(func() {
		defer func() {
			s.mu.Lock()
			s.returning = false
			s.mu.Unlock()
		}()
		if err := s.settleReopened(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("subsessions: settle subsessions opened again", "error", err)
		}
		if err := s.resumeReturned(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("subsessions: resume returned subsessions", "error", err)
		}
		if err := s.returnFinished(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("subsessions: return finished subsessions", "error", err)
		}
		if err := s.tellParents(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("subsessions: tell parents of their finished subsessions", "error", err)
		}
	})
}

// returnFinished ends each subsession whose success its parent can read and
// whose work is on a branch, and keeps every other one open with the reason.
func (s *Service) returnFinished(ctx context.Context) error {
	pending, err := s.cfg.Store.ChildReturnsInState(ctx, domain.ChildReturnPending)
	if err != nil {
		return err
	}
	for _, r := range pending {
		c, err := s.cfg.Store.GetChild(ctx, r.Run)
		if err != nil {
			return err
		}
		report, err := s.cfg.Store.LatestCoordReport(ctx, r.Run)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		// A report is published once it is in its parent's inbox.
		if report.ID != r.Report || report.PublishedAt == nil {
			continue
		}
		still := s.stillReturnable(ctx, r.Run)
		// Asked first, so a subsession a member controls is not read at
		// every pass.
		if s.controlled(r.Run) || still(nil) != nil {
			continue
		}
		s.mu.Lock()
		s.checking[r.Run] = false
		s.mu.Unlock()
		err = s.cfg.Runs.ReturnToParent(ctx, r.Run, c.ParentRunID, r.Report, false, still)
		var kept *domain.KeptOpenError
		switch {
		case err == nil:
			s.publish(ctx, c.ParentRunID, "")
		case errors.As(err, &kept):
			if err = s.keep(ctx, c, r, kept); err != nil {
				return err
			}
		case errors.Is(err, domain.ErrReturnLater) || ctx.Err() != nil:
		default:
			// Said once and tried again when something changes, not at
			// every pass.
			slog.Warn("subsessions: return a finished subsession", "child", r.Run, "error", err)
			if err = s.keep(ctx, c, r, &domain.KeptOpenError{Reason: domain.KeptUnchecked + err.Error(), Check: true}); err != nil {
				return err
			}
		}
		s.mu.Lock()
		delete(s.checking, r.Run)
		s.mu.Unlock()
	}
	return nil
}

func (s *Service) controlled(run domain.RunID) bool {
	return s.cfg.Controlled != nil && s.cfg.Controlled(run)
}

// stillReturnable refuses a return once the subsession is detached. It runs
// inside the scheduler's locks, where Controlled must not be asked: a
// member's input takes the two the other way round.
func (s *Service) stillReturnable(ctx context.Context, run domain.RunID) func([]domain.SavedCheckout) error {
	attached := s.stillAttached(ctx, run)
	return func([]domain.SavedCheckout) error {
		if attached() != nil {
			return domain.ErrReturnLater
		}
		return nil
	}
}

// keep records why c stays open, with the notice its parent gets once for
// each report, and has it checked again at once when something of it changed
// during the check that found the reason.
func (s *Service) keep(ctx context.Context, c *domain.ChildReservation, r *domain.ChildReturn, kept *domain.KeptOpenError) error {
	cli := s.cfg.Runs.RunCLI(ctx, c.ParentRunID)
	msg := fmt.Sprintf("Subsession %s (%s) reported success and stays open: %s.", c.RunID, c.Purpose, truncateSummary(kept.Reason)) +
		"\nIt does not hold up your own success report."
	if kept.Check {
		msg += "\nTo have it save what matters and report again: "
	} else {
		msg += "\nIt still reads your messages: "
	}
	msg += cli + " send --to " + string(c.RunID) + " --body <text>" +
		"\nTo end it: " + cli + " subsession cancel --run-id " + string(c.RunID) + ". That commits its files to its branch and deletes the files git ignores."
	moved, err := s.cfg.Store.KeepChild(ctx, c.RunID, r.Report, kept.Reason, msg)
	if err != nil {
		return err
	}
	s.mu.Lock()
	again := s.checking[c.RunID]
	delete(s.checking, c.RunID)
	if moved && !again {
		s.kept[c.RunID] = true
	}
	s.mu.Unlock()
	if !moved {
		return nil
	}
	if kept.Reason != r.Reason {
		// Its parent's page lists it, and has no event of its own for this.
		s.publish(ctx, c.RunID, "")
		s.publish(ctx, c.ParentRunID, "")
	}
	if again {
		if _, err = s.cfg.Store.RecheckChild(ctx, c.RunID); err != nil {
			return err
		}
		s.Kick()
	}
	return nil
}

// tellParents sends each notice a parent is owed, until its inbox has taken
// it: a full inbox or a restart only puts it off.
func (s *Service) tellParents(ctx context.Context) error {
	owed, err := s.cfg.Store.OwedChildNotices(ctx)
	if err != nil {
		return err
	}
	for _, n := range owed {
		if err = s.mailTo(ctx, n.Run, n.Parent, n.Body, n.Key, n.Waits()); err != nil && !errors.Is(err, store.ErrIdempotencyConflict) {
			continue
		}
		if err = s.cfg.Store.ChildNoticeTold(ctx, n.Run, n.Key); err != nil {
			return err
		}
	}
	return nil
}

// recheck has the kept subsessions ev can have changed the work of checked
// again: the one it is about, and with a branch that moved those of the
// session whose branch it is. One whose check still runs is checked again
// once that has answered (keep). It reports whether there was a kept one.
func (s *Service) recheck(ctx context.Context, ev events.Event) (again bool) {
	runs := []domain.RunID{ev.RunID}
	s.mu.Lock()
	none := len(s.kept) == 0 && len(s.checking) == 0
	s.mu.Unlock()
	if none {
		return false
	}
	if ev.Payload != nil && ev.Payload.EventType() == events.TypeGitBranch && ev.RunID != "" {
		kids, err := s.cfg.Store.ListChildren(ctx, ev.RunID)
		if err != nil {
			slog.Warn("subsessions: read the subsessions of a session whose branch moved", "run", ev.RunID, "error", err)
		}
		for _, c := range kids {
			runs = append(runs, c.RunID)
		}
	}
	for _, run := range runs {
		s.mu.Lock()
		kept := s.kept[run]
		if _, checks := s.checking[run]; checks {
			s.checking[run] = true
		}
		s.mu.Unlock()
		if !kept {
			continue
		}
		if _, err := s.cfg.Store.RecheckChild(ctx, run); err != nil {
			slog.Warn("subsessions: check a kept subsession again", "child", run, "error", err)
			continue
		}
		s.mu.Lock()
		delete(s.kept, run)
		s.mu.Unlock()
		again = true
	}
	return again
}

// ResumeRefusal reports whether ended session child is a subsession that
// returned to parent, which a message from parent opens again, and if so
// why it cannot be now. Nothing is written.
func (s *Service) ResumeRefusal(ctx context.Context, child *domain.Run, parent domain.RunID) (returned bool, refusal error) {
	r, err := s.cfg.Store.ChildReturn(ctx, child.ID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	c, err := s.cfg.Store.GetChild(ctx, child.ID)
	if err != nil {
		return false, err
	}
	if c.Detached || c.ParentRunID != parent || r.State != domain.ChildReturnReturned && r.State != domain.ChildReturnResuming {
		return false, nil
	}
	if _, err = s.cfg.Runs.CheckSaved(ctx, child, r.Saved); err != nil {
		return true, err
	}
	return true, s.cfg.Reopen(ctx, child, parent, true)
}

// resumeReturned opens again each subsession a parent's message was stored
// for. One the server has no room for, or whose end still runs, is tried at
// every pass; one refused
// for good stays ended, and its parent is told why its message was not
// delivered.
func (s *Service) resumeReturned(ctx context.Context) error {
	resuming, err := s.cfg.Store.ChildReturnsInState(ctx, domain.ChildReturnResuming)
	if err != nil {
		return err
	}
	for _, r := range resuming {
		child, err := s.cfg.Store.GetRun(ctx, r.Run)
		if err != nil {
			return err
		}
		// The end that returned it still removes its sandbox, or it is open
		// and starting one.
		if child.SandboxReleasedAt == nil || s.cfg.Runs.Sandbox(r.Run).State != protocol.SandboxNone {
			continue
		}
		if !child.Status.Terminal() {
			s.goStartAgain(ctx, child)
			continue
		}
		returned, err := s.ResumeRefusal(ctx, child, child.ParentRunID)
		if err == nil && returned {
			err = s.cfg.Reopen(ctx, child, child.ParentRunID, false)
		} else if err == nil {
			err = denied("it is no longer a subsession of session %s", child.ParentRunID)
		}
		if err == nil {
			s.mu.Lock()
			delete(s.resumeTries, r.Run)
			s.mu.Unlock()
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		// Given up meanwhile, as by its parent's cancel, or open already.
		if errors.Is(err, store.ErrConflict) || s.cfg.Runs.CapacityRefused(err) || errors.Is(err, domain.ErrReturnLater) {
			continue
		}
		s.mu.Lock()
		s.resumeTries[r.Run]++
		again := s.resumeTries[r.Run] < maxResumeTries && !refusedForGood(err)
		if !again {
			delete(s.resumeTries, r.Run)
		}
		s.mu.Unlock()
		if again {
			continue
		}
		if err = s.dropResume(ctx, child, err); err != nil {
			return err
		}
	}
	return nil
}

// goStartAgain has the sandbox of child, open with none since its last start
// failed, started for its parent's new message. The start takes as long as
// its setup script, so no pass waits for it.
func (s *Service) goStartAgain(ctx context.Context, child *domain.Run) {
	s.mu.Lock()
	busy := s.starting[child.ID]
	s.starting[child.ID] = true
	s.mu.Unlock()
	if busy {
		return
	}
	s.passes.Go(func() {
		defer func() {
			s.mu.Lock()
			delete(s.starting, child.ID)
			s.mu.Unlock()
			s.Kick()
		}()
		returned, err := s.ResumeRefusal(ctx, child, child.ParentRunID)
		if err == nil && returned {
			err = s.cfg.Reopen(ctx, child, child.ParentRunID, false)
		} else if err == nil {
			err = denied("it is no longer a subsession of session %s", child.ParentRunID)
		}
		if err == nil || ctx.Err() != nil || s.cfg.Runs.CapacityRefused(err) || errors.Is(err, domain.ErrReturnLater) {
			return
		}
		if err = s.unopened(ctx, child, err.Error()); err != nil && ctx.Err() == nil {
			slog.Warn("subsessions: record that a subsession did not start again", "child", child.ID, "error", err)
		}
	})
}

func refusedForGood(err error) bool {
	var pe *protocol.Error
	return errors.Is(err, permissions.ErrDenied) || errors.As(err, &pe) && pe.Code == protocol.CodeDenied
}

// dropResume gives up a resume the server refuses, and its messages with it.
func (s *Service) dropResume(ctx context.Context, child *domain.Run, cause error) error {
	cli := s.cfg.Runs.RunCLI(ctx, child.ParentRunID)
	msg := fmt.Sprintf("Subsession %s (%s) did not open again for your message, which it never received: %s.", child.ID, child.ChildPurpose, truncateSummary(cause.Error())) +
		"\nTo go on from its saved work: " + cli + " subsession fetch --run-id " + string(child.ID) + ", then start a new subsession."
	_, err := s.cfg.Store.DropChildResume(ctx, child.ID, msg)
	return err
}

// unopened records why child, open again, has no sandbox, and what its
// parent is told of it once.
func (s *Service) unopened(ctx context.Context, child *domain.Run, why string) error {
	cli := s.cfg.Runs.RunCLI(ctx, child.ParentRunID)
	msg := fmt.Sprintf("Subsession %s (%s) could not start again: %s.", child.ID, child.ChildPurpose, truncateSummary(why)) +
		"\nYour messages wait in its inbox. Cloudfield tries again when you send it another one, or when a person resumes it: " + cli + " send --to " + string(child.ID) + " --body <text>" +
		"\nIts saved work: " + cli + " subsession fetch --run-id " + string(child.ID)
	return s.cfg.Store.KeepUnopened(ctx, child.ID, why, msg)
}

// settleReopened follows each subsession that was opened again until its
// sandbox runs. One whose sandbox did not start keeps its messages and is
// tried again only for a new one of its parent, or by a person.
func (s *Service) settleReopened(ctx context.Context) error {
	for _, state := range []domain.ChildReturnState{domain.ChildReturnOpening, domain.ChildReturnUnopened} {
		rows, err := s.cfg.Store.ChildReturnsInState(ctx, state)
		if err != nil {
			return err
		}
		for _, r := range rows {
			child, err := s.cfg.Store.GetRun(ctx, r.Run)
			if err != nil {
				return err
			}
			sandbox := s.cfg.Runs.Sandbox(r.Run)
			switch {
			case child.Status.Terminal() || sandbox.State == protocol.SandboxAwake || sandbox.State == protocol.SandboxAsleep:
				err = s.cfg.Store.ForgetReopened(ctx, r.Run)
			case state == domain.ChildReturnOpening && sandbox.State == protocol.SandboxNone && sandbox.Error != "":
				err = s.unopened(ctx, child, sandbox.Error)
			}
			if err != nil {
				return err
			}
		}
	}
	_, err := s.cfg.Store.RetryUnopened(ctx)
	return err
}

// ReopenFailed is why open subsession child has no sandbox after it was
// opened again, when a message parent sent at has it tried again; empty when
// child is not in that state, or the message is from before it.
func (s *Service) ReopenFailed(ctx context.Context, child, parent domain.RunID, sent time.Time) (string, error) {
	r, err := s.cfg.Store.ChildReturn(ctx, child)
	if errors.Is(err, store.ErrNotFound) || err == nil && r.Reason == "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	c, err := s.cfg.Store.GetChild(ctx, child)
	tried := r.State == domain.ChildReturnResuming || r.State == domain.ChildReturnUnopened && sent.After(r.UpdatedAt)
	if err != nil || c.Detached || c.ParentRunID != parent || !tried {
		return "", err
	}
	return r.Reason, nil
}

// savedWork reports whether r is a returned subsession, all of whose work
// was on a branch when it ended, and the commit it was proven at when its
// own branch does not hold it.
func (s *Service) savedWork(ctx context.Context, r *domain.Run) (returned bool, lost *domain.SavedCheckout, err error) {
	ret, err := s.cfg.Store.ChildReturn(ctx, r.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && len(ret.Saved) == 0 {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if onBranch, checkErr := s.cfg.Runs.CheckSaved(ctx, r, ret.Saved); onBranch && checkErr == nil {
		return true, nil, nil
	}
	return true, &ret.Saved[0], nil
}
