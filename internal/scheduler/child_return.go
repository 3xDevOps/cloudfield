package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	keptBeside     = "it runs in its parent's VM, and its conversation could not be opened again after it ended"
	keptHosting    = "a subsession of it runs in its VM"
	keptIsolated   = "it is an Isolated session, whose conversation goes with its sandbox"
	keptUnopenable = "its agent could not open this conversation again after it ended"
	keptElsewhere  = "its sandbox is on another machine, where this server cannot check its files"
	keptAsleep     = "its sandbox is asleep, so its files cannot be checked"
	keptProtected  = "it is protected"
	keptTyped      = "someone typed in its terminal after it reported, and that may still wait for an answer"
	keptUnsaved    = "it has work that is on no branch: "
	keptUnsure     = "it may have work that is on no branch: "
	keptUnchecked  = "its work could not be checked: "
)

// returnClaim is what the write that ends a returned subsession records.
// adopt is set for a success from before returns were recorded.
type returnClaim struct {
	report string
	saved  []domain.SavedCheckout
	adopt  bool
}

// ReturnToParent ends run, an attached subsession of parent whose success
// report stands and was shown, once every checkout of it is proven to hold
// only work a branch has, and perhaps files git ignores. A checkout with such
// files stays on the server after the end, for the subsession's next
// sandbox. It commits and publishes nothing before that.
// The proof is made twice: with the agent idle, so a subsession with
// unsaved work is never disturbed, and again with its sandbox frozen,
// where the end is written before anything can run. A sandbox whose second
// proof or end is refused is thawed as it was. still is asked of what each
// proof found, the second time in the same step as that write, and its
// error refuses the return. A domain.KeptOpenError is the reason
// the subsession stays open; domain.ErrReturnLater asks for another try.
func (s *Scheduler) ReturnToParent(ctx context.Context, run, parent domain.RunID, report string, adopt bool, still func(saved []domain.SavedCheckout) error) error {
	s.mu.Lock()
	entry := s.runs[run]
	var used time.Time
	if entry != nil {
		used = entry.lastUsed
	}
	s.mu.Unlock()
	if entry == nil || !entry.lifecycleMu.TryLock() {
		return domain.ErrReturnLater
	}
	defer entry.lifecycleMu.Unlock()
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	above, err := s.cfg.Store.GetRun(ctx, parent)
	if errors.Is(err, store.ErrNotFound) {
		// A deleted parent has no branch to hold work: the subsession's own does.
		above, err = r, nil
	}
	if err != nil {
		return err
	}
	read, err := s.readTimed(ctx, entry)
	if err != nil {
		return err
	}
	if err = s.returnable(entry, r, read, report); err != nil {
		return err
	}
	saved, err := s.proveReturn(ctx, r, above)
	if err != nil {
		return err
	}
	if err = still(saved); err != nil {
		return err
	}
	// Ahead of the freeze, which then has little left to write. What fails
	// here, such as a file that goes meanwhile, counts once nothing moves.
	_ = s.syncIgnored(ctx, saved)
	cid, err := s.freezeForReturn(ctx, entry)
	if err != nil {
		return err
	}
	saved, err = s.proveReturn(ctx, r, above)
	if err == nil {
		if err = s.cfg.Git.PinSaved(ctx, saved); err == nil {
			err = s.syncIgnored(ctx, saved)
		}
		if err == nil {
			// Before the end is written: every cleanup after it asks.
			err = s.cfg.Git.KeepIgnored(saved)
		}
		if err == nil {
			err = s.writeReturn(ctx, entry, read, returnClaim{report: report, saved: saved, adopt: adopt}, used, still)
		}
		if err != nil {
			// A failed write may still have ended it: then the record stands.
			if now, readErr := s.cfg.Store.GetRun(context.WithoutCancel(ctx), run); readErr == nil && !now.Status.Terminal() {
				err = errors.Join(err, s.cfg.Git.ForgetReturn(saved))
			}
		}
	}
	if err != nil {
		s.thawAfterReturn(ctx, entry, cid)
		return err
	}
	intent := endIntent{Outcome: domain.RunCompleted, Reason: reportedSuccessReason, Cause: causeReported, Prefix: completedCommitPrefix}
	if _, err = s.startEnd(entry, intent, nil); err != nil && !errors.Is(err, errEnding) {
		// The session has ended all the same: a kill, a close or the next
		// server removes the sandbox of an ended session.
		slog.Warn("scheduler: remove the sandbox of a returned subsession", "run", run, "error", err)
	}
	return nil
}

// returnable is nil while entry's session rests on report, with nothing at
// work or asked in it, and can be opened again where it left off.
func (s *Scheduler) returnable(entry *supervised, r *domain.Run, read timedRead, report string) error {
	if s.agentAtWork(entry) || s.holdsPrompts(entry.runID) {
		return domain.ErrReturnLater
	}
	lines := s.terminalLines(entry.runID, s.terminalKeys(entry.runID))
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.returnableLocked(entry, r, read, report, lines)
}

// terminalLines is when a person last submitted a line in a session's
// terminal, when they began the one they have not submitted, and when they
// last typed in a shell opened beside it.
type terminalLines struct{ submitted, drafting, shell time.Time }

// terminalKeys are run's terminal and the shells opened beside it.
func (s *Scheduler) terminalKeys(run domain.RunID) []ptyhost.SessionKey {
	return append([]ptyhost.SessionKey{ptyhost.RunSession(run)}, s.cfg.PTY.ActiveSessions(string(ptyhost.RunShellSession(run, "")))...)
}

func (s *Scheduler) terminalLines(run domain.RunID, keys []ptyhost.SessionKey) terminalLines {
	main := ptyhost.RunSession(run)
	lines := terminalLines{submitted: s.cfg.PTY.Submitted(main), drafting: s.cfg.PTY.Drafting(main)}
	for _, key := range keys {
		for _, t := range []time.Time{s.cfg.PTY.Submitted(key), s.cfg.PTY.Drafting(key)} {
			if key != main && t.After(lines.shell) {
				lines.shell = t
			}
		}
	}
	return lines
}

// typed reports whether a line may wait for the agent of e's Standard
// session: one submitted since its report or begun, or any after a restart,
// which forgets them. The caller holds Scheduler.mu.
func (e *supervised) typed(lines terminalLines) bool {
	return e.launchMode == domain.LaunchTUI &&
		(e.promptsLost || e.injectedAt.After(e.idleReportAt) || lines.submitted.After(e.idleReportAt) || !lines.drafting.IsZero())
}

// holdsPrompts reports whether messages wait for the next agent of run. The
// caller does not hold s.mu, which park's callers take under the hold's lock.
func (s *Scheduler) holdsPrompts(run domain.RunID) bool {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	return s.parked[run] != nil
}

func (s *Scheduler) returnableLocked(entry *supervised, r *domain.Run, read timedRead, report string, lines terminalLines) error {
	switch {
	case s.runs[entry.runID] != entry || entry.status != domain.RunNeedsAttention || entry.activity != domain.ActivityFinished,
		entry.idleReportID != report || !entry.idleShown || entry.idleReason != reportedSuccessReason,
		// A turn can run under a success that still shows.
		s.worksUnderSuccessLocked(entry) || entry.betweenTurns,
		entry.awake > entry.conns,
		s.heldLocked(entry.runID) != nil,
		entry.changeHoldLocked() != "",
		entry.gone || entry.paused || entry.personPaused || entry.memberPausing > 0,
		read.card || holdsCardLocked(entry) || entry.asks() || entry.atPrompt():
		return domain.ErrReturnLater
	case entry.helper != nil:
		return &domain.KeptOpenError{Reason: keptBeside}
	case entry.sharesVMLocked():
		return &domain.KeptOpenError{Reason: keptHosting}
	case read.remote:
		return &domain.KeptOpenError{Reason: keptElsewhere}
	case read.isolated:
		return &domain.KeptOpenError{Reason: keptIsolated}
	case !entry.reopens(read):
		return &domain.KeptOpenError{Reason: keptUnopenable}
	case entry.typed(lines), lines.shell.After(entry.idleReportAt):
		return &domain.KeptOpenError{Reason: keptTyped}
	case r.Protected:
		return &domain.KeptOpenError{Reason: keptProtected}
	case !entry.asleepSince.IsZero():
		return &domain.KeptOpenError{Reason: keptAsleep, Check: true}
	}
	return nil
}

func (s *Scheduler) proveReturn(ctx context.Context, r, parent *domain.Run) ([]domain.SavedCheckout, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.uncarriedCheck)
	defer cancel()
	refused, err := s.cfg.Store.ListPublishRefusals(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	s.publishRefusedMu.Lock()
	refused = append(refused, s.publishRefused[r.ID]...)
	s.publishRefusedMu.Unlock()
	// A checkout kept at an earlier end says nothing of what it holds now.
	refused = slices.DeleteFunc(refused, checkoutKept)
	if len(refused) > 0 {
		return nil, &domain.KeptOpenError{Reason: keptUnsaved + "branch " + refused[0].Branch + " could not be published", Check: true}
	}
	saved, err := s.cfg.Git.ProveSaved(ctx, r, parent)
	var work *gitengine.UnsavedError
	switch {
	case err == nil:
		return saved, nil
	case errors.As(err, &work):
		prefix := keptUnsaved
		if work.Unsure {
			prefix = keptUnsure
		}
		return nil, &domain.KeptOpenError{Reason: prefix + boundedError(work.Reason), Check: true}
	case s.superCtx.Err() != nil:
		return nil, domain.ErrReturnLater
	}
	return nil, &domain.KeptOpenError{Reason: keptUnchecked + boundedError(gitengine.ReasonText(err)), Check: true}
}

func (s *Scheduler) syncIgnored(ctx context.Context, saved []domain.SavedCheckout) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.uncarriedCheck)
	defer cancel()
	return s.cfg.Git.SyncIgnored(ctx, saved)
}

// freezeForReturn stops every process of entry's sandbox where it stands,
// so its files hold still for the last proof. The record says so first: a
// server that starts after a crash thaws it.
func (s *Scheduler) freezeForReturn(ctx context.Context, entry *supervised) (runtime.ID, error) {
	s.mu.Lock()
	cid := entry.containerID
	if s.runs[entry.runID] != entry || cid == "" || entry.changeHoldLocked() != "" {
		s.mu.Unlock()
		return "", domain.ErrReturnLater
	}
	entry.proving = true
	err := s.writeSidecar(entry.sidecar())
	if err != nil {
		entry.proving = false
	}
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if err = s.cfg.Runtime.Pause(ctx, cid); err != nil {
		s.thawAfterReturn(ctx, entry, cid)
		return "", fmt.Errorf("scheduler: freeze subsession %s to check its work: %w", entry.runID, err)
	}
	return cid, nil
}

// thawAfterReturn runs entry's sandbox on after a return that did not end
// it. One that does not thaw reads as paused, for a person to resume.
func (s *Scheduler) thawAfterReturn(ctx context.Context, entry *supervised, cid runtime.ID) {
	thawCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryStepTimeout)
	defer cancel()
	info, err := s.cfg.Runtime.Inspect(thawCtx, cid)
	if err == nil && info.Paused {
		err = s.cfg.Runtime.Resume(thawCtx, cid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry {
		return
	}
	entry.proving = false
	if err != nil && !errors.Is(err, runtime.ErrNotFound) {
		slog.Warn("scheduler: thaw a subsession whose return did not end it", "run", entry.runID, "error", err)
		entry.paused, entry.personPaused = true, true
	}
	if err = s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: record that a subsession's return did not end it", "run", entry.runID, "error", err)
	}
}

// thawLeftProof thaws the sandbox a server that stopped during a return left
// frozen, and returns the record as it then stands.
func (s *Scheduler) thawLeftProof(ctx context.Context, run domain.RunID, sc sidecar, cid runtime.ID) sidecar {
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if err == nil && info.Paused {
		err = s.cfg.Runtime.Resume(ctx, cid)
	}
	sc.Proving = false
	if err != nil && !errors.Is(err, runtime.ErrNotFound) {
		slog.Warn("scheduler: thaw a subsession the last server was checking", "run", run, "error", err)
		sc.Paused, sc.PersonPaused = true, true
	}
	if err = s.writeSidecar(sc); err != nil {
		slog.Warn("scheduler: record that the check of a subsession is over", "run", run, "error", err)
	}
	return sc
}

// writeReturn ends entry's session in the store with claim, unless anything
// the first check read has changed, a member controls the session, or a
// person used it after used: a prompt marks its use before it is handed on
// or held. The locks are taken in the order a person's input takes them:
// the control of the session, its terminals' input, Scheduler.mu. So a line
// a terminal accepted is seen here, and one that comes later is refused.
func (s *Scheduler) writeReturn(ctx context.Context, entry *supervised, read timedRead, claim returnClaim, used time.Time, still func(saved []domain.SavedCheckout) error) error {
	if s.agentAtWork(entry) || s.holdsPrompts(entry.runID) {
		return domain.ErrReturnLater
	}
	keys := s.terminalKeys(entry.runID)
	write := func() error {
		lines := s.terminalLines(entry.runID, keys)
		// It can have been protected since the first check. The write asks
		// again, for a protection that lands behind this read.
		r, err := s.cfg.Store.GetRun(ctx, entry.runID)
		if err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err = s.returnableLocked(entry, r, read, claim.report, lines); err != nil {
			return err
		}
		if !entry.lastUsed.Equal(used) {
			return domain.ErrReturnLater
		}
		if err = still(claim.saved); err != nil {
			return err
		}
		entry.returned = &claim
		err = s.transitionOutcomeLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunCompleted, reportedSuccessReason, "", causeReturned)
		entry.returned = nil
		if errors.Is(err, store.ErrConflict) {
			return domain.ErrReturnLater
		}
		if err != nil {
			return err
		}
		// Frozen for the proof, and now for the end.
		entry.proving, entry.paused = false, true
		return nil
	}
	seal := func() error {
		ran, err := s.cfg.PTY.SealInput(keys, write)
		if !ran {
			return domain.ErrReturnLater
		}
		return err
	}
	var err error
	if s.cfg.Control == nil {
		err = seal()
	} else {
		err = s.cfg.Control.TryAdmitSnapshot(string(entry.runID), func(_ control.Snapshot, held bool) error {
			if held {
				return domain.ErrReturnLater
			}
			return seal()
		})
	}
	if errors.Is(err, control.ErrAdmissionBusy) {
		return domain.ErrReturnLater
	}
	if err != nil {
		return err
	}
	note := returnedNote
	if slices.ContainsFunc(claim.saved, func(c domain.SavedCheckout) bool { return len(c.Ignored) > 0 }) {
		note = returnedIgnoredNote
	}
	s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, note)
	return nil
}

const returnedNote = "This subsession reported success and all its work is on a branch, so Cloudfield ended it and removed its sandbox. A message from its parent session opens it again in the same conversation."

const returnedIgnoredNote = "This subsession reported success and all its commits are on a branch, so Cloudfield ended it and removed its sandbox. It keeps the checkout for the files git ignores. A message from its parent session opens it again in the same conversation, with those files."

// CheckSaved reports whether run can be opened again with the commits it was
// returned with, and whether its own branches hold them.
func (s *Scheduler) CheckSaved(ctx context.Context, run *domain.Run, saved []domain.SavedCheckout) (onBranch bool, err error) {
	return s.cfg.Git.CheckSaved(ctx, run, saved)
}

// BesideParent reports whether open run runs in another session's VM, or did
// until that VM ended.
func (s *Scheduler) BesideParent(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.helper != nil
}

// ReturnReport is what a dry run of ReturnToParent finds for run, an open
// attached subsession of parent resting on success report: the commits its
// checkouts are proven at, or the error ReturnToParent would answer. It
// freezes and changes nothing.
func (s *Scheduler) ReturnReport(ctx context.Context, run, parent domain.RunID, report string) ([]domain.SavedCheckout, error) {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if entry == nil || !entry.lifecycleMu.TryLock() {
		return nil, domain.ErrReturnLater
	}
	defer entry.lifecycleMu.Unlock()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	above, err := s.cfg.Store.GetRun(ctx, parent)
	if errors.Is(err, store.ErrNotFound) {
		// A deleted parent has no branch to hold work: the subsession's own does.
		above, err = r, nil
	}
	if err != nil {
		return nil, err
	}
	read, err := s.readTimed(ctx, entry)
	if err != nil {
		return nil, err
	}
	if err = s.returnable(entry, r, read, report); err != nil {
		return nil, err
	}
	return s.proveReturn(ctx, r, above)
}

// finishReturned is the store write of causeReturned.
func (s *Scheduler) finishReturned(claim returnClaim) func(context.Context, domain.RunID, domain.RunStatus, string, domain.RunActivity, *time.Time, *time.Time) (store.RunStatusStamp, error) {
	return func(ctx context.Context, run domain.RunID, _ domain.RunStatus, reason string, _ domain.RunActivity, _, ended *time.Time) (store.RunStatusStamp, error) {
		return s.cfg.Store.FinishRunReturned(ctx, run, claim.report, reason, claim.saved, claim.adopt, *ended)
	}
}
