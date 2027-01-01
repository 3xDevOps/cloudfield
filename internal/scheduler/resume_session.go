package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// ResumeOptions are a caller's say in the resume of an ended session.
type ResumeOptions struct {
	// Allowed is asked, with the session's row as it ended, before anything
	// of the session is written. Its error refuses the resume.
	Allowed func(ended *domain.Run) error
	// Account, when set, is the login the session's sandbox mounts from now
	// on, in place of the one it records. The caller checked that the
	// session may use it.
	Account *domain.Account
	// Detach detaches a subsession whose parent has ended from that parent
	// in the write that reopens it, so a refusal leaves it attached.
	Detach bool
	// Elsewhere starts a session whose joined machine a person removed on
	// this server, from its last save. It is resumed as an ended session is.
	Elsewhere bool
}

// Relaunch is ResumeSession with nothing more to check.
func (s *Scheduler) Relaunch(ctx context.Context, run domain.RunID, actor domain.MemberID) (*domain.Run, error) {
	return s.ResumeSession(ctx, run, actor, ResumeOptions{})
}

// ResumeSession reopens ended session run in a new sandbox built on its
// branch: it answers at once with the open row, and the build goes on. The
// session opens as needing attention, and its agent's next turn moves it
// on. A Background session reopens as a Standard one, its agent on the
// conversation it recorded and never on its task again. It makes no row
// and no branch, and its terminal report is superseded, so the reopened
// agent can report again. A refusal changes nothing. A session that is
// open is resumed as Resume does it, but one with no sandbox is answered as
// it is: its build, or the start error it left, shows on it.
func (s *Scheduler) ResumeSession(ctx context.Context, run domain.RunID, actor domain.MemberID, opts ResumeOptions) (*domain.Run, error) {
	if err := s.checkCompute(); err != nil {
		return nil, err
	}
	if err := s.checkOperatorHold(ctx, run); err != nil {
		return nil, err
	}
	old, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	lock := s.workspaceLock(old.WorkspaceID)
	lock.RLock()
	defer lock.RUnlock()
	if old, err = s.cfg.Store.GetRun(ctx, run); err != nil {
		return nil, err
	}
	if !personalAccount(old) && (!old.Status.Terminal() || opts.Account == nil || old.HomeMemberID == "") ||
		opts.Account != nil && (opts.Account.Member != actor || actor != runLauncher(old)) {
		return nil, errForeignAccount
	}
	if old.Harness == "codex" && opts.Account != nil && (old.AccountLogin.Added() || opts.Account.Login.Added()) {
		return nil, errors.New("select a named Codex login only on a new session")
	}
	comes, err := s.comesHere(ctx, old, opts.Elsewhere)
	if err != nil {
		return nil, err
	}
	if !old.Status.Terminal() && !comes {
		s.mu.Lock()
		entry := s.runs[run]
		live := entry != nil && !entry.status.Terminal()
		noSandbox := live && (entry.noSandbox() || entry.starting != nil)
		// A person who asks for the start again after its build failed.
		again := opts.Elsewhere && live && entry.sandboxNoneLocked() && entry.waking == nil
		s.mu.Unlock()
		if !live {
			return nil, fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
		}
		switch {
		case again:
			s.goBuild(entry)
		case !noSandbox:
			if err = s.Resume(ctx, run, actor); err != nil {
				return nil, err
			}
		}
		return s.freshen(ctx, old), nil
	}
	if opts.Allowed != nil {
		if err = opts.Allowed(old); err != nil {
			return nil, err
		}
	}
	if old.Harness == "codex" && old.AccountLogin.Added() {
		if err = s.checkCodexReuse(ctx, old); err != nil {
			return nil, err
		}
	}
	var login *resumeLogin
	if opts.Account != nil && *opts.Account != old.Account() {
		login = &resumeLogin{account: *opts.Account}
		if !comes {
			if err = s.machineAccount(ctx, old, login.account.Member); err != nil {
				return nil, err
			}
		}
		if login.perUse, err = s.LoginPerUse(ctx, old.HomeMember(), login.account, old.Harness); err != nil {
			return nil, err
		}
	}
	if old.Harness == "codex" && old.AccountLogin.Added() {
		if err = s.checkCodexWorkspace(ctx, old.WorkspaceID, old.AccountLogin); err != nil {
			return nil, err
		}
	}
	// Taken before a move changes anything, and kept for the build.
	admitted, err := s.admitResume(ctx, run, actor)
	if err != nil {
		return nil, err
	}
	if comes {
		if err = s.moveHere(ctx, run, actor, nil); err != nil {
			admitted()
			return nil, err
		}
	}
	return s.resumeFresh(ctx, run, actor, login, opts.Detach, admitted)
}

// resumeLogin is a login a resume moves a session to, and whether it is billed
// per use.
type resumeLogin struct {
	account domain.Account
	perUse  bool
}

// reopenedRow is ended row r as a resume opens it at now: needing
// attention until its agent's next turn, in the mode it reopens in.
func reopenedRow(r *domain.Run, now time.Time) *domain.Run {
	open := *r
	open.Status, open.Reason, open.Activity = domain.RunNeedsAttention, "", domain.ActivityWaiting
	if open.Mode = r.Mode.Reopened(); open.Mode != r.Mode {
		open.ACP = false
	}
	open.StartedAt, open.FinishedAt, open.StatusChangedAt = &now, nil, &now
	if open.Review != "" {
		open.Review, open.ReviewChangedAt = "", &now
	}
	return &open
}

// admitResume takes the admission of a launch for the resume of run.
func (s *Scheduler) admitResume(ctx context.Context, run domain.RunID, actor domain.MemberID) (release func(), err error) {
	awake, err := s.admitAwake(ctx, domain.StartAsk{Run: run, Member: actor})
	if err != nil {
		return nil, err
	}
	reserved, err := s.reserveRestart(ctx, run)
	if err != nil {
		awake.release()
		return nil, err
	}
	return func() {
		reserved()
		awake.release()
	}, nil
}

// resumeFresh reopens ended session run and starts the build of a new
// sandbox, which goes on after it answers. A sandbox the session kept from
// an earlier server, whose end waits, is the build's first step: its work
// is saved and it is removed. The record with its intent is on disk before
// the row is claimed, so a crash between the two finds an intent on an
// ended session and never an open row with nothing. release gives back the
// launch's admission, which the call hands to the build. login, when set,
// is written to the reopened row for the build to mount.
func (s *Scheduler) resumeFresh(ctx context.Context, run domain.RunID, actor domain.MemberID, login *resumeLogin, detach bool, release func()) (*domain.Run, error) {
	now := time.Now().UTC()
	s.archiveMu.Lock()
	s.mu.Lock()
	refuse := func(err error) (*domain.Run, error) {
		s.mu.Unlock()
		s.archiveMu.Unlock()
		release()
		return nil, err
	}
	entry := s.runs[run]
	if entry != nil && (entry.end == nil || entry.endDone != nil || entry.end.WorkerEnd != nil) || s.pending[run] != nil {
		return refuse(fmt.Errorf("%w: session %s is still ending; try again", ErrInvalidTransition, run))
	}
	// Under the lock the build's start is recorded under, so a hold set
	// since the first check refuses before anything is recorded.
	if held := s.heldForLocked(ctx, run); held != nil {
		return refuse(held)
	}
	if err := s.settleExpiredLocked(ctx, run); err != nil {
		slog.Warn("scheduler: resume: settle the session's expired state", "run", run, "error", err)
	}
	latest, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return refuse(err)
	}
	if !latest.Status.Terminal() {
		return refuse(fmt.Errorf("%w: session %s is already open", ErrInvalidTransition, run))
	}
	if beside := s.placeBesideLocked(ctx, run); beside != nil {
		return refuse(beside)
	}
	if latest.Status == domain.RunInterrupted && latest.Reason == store.RestoreBeforeCheckout {
		return refuse(fmt.Errorf("%w: %w", ErrInvalidTransition, &protocol.Error{
			Code: protocol.CodeInvalidState, Message: "The backup was taken before checkout finished. Start a new session.",
		}))
	}
	open := reopenedRow(latest, now)
	open.Detached = open.Detached || detach
	// saving is the end of the kept sandbox, held from the drain for the
	// build; undo gives it back after a refusal.
	var saving chan struct{}
	undo := func() error {
		s.refused.Delete(run)
		return os.Remove(s.sidecarPath(run))
	}
	if entry != nil {
		saving = s.claimEndLocked(entry)
		startedAt, relaunchedAt, end := entry.startedAt, entry.relaunchedAt, entry.end
		mode, acp := entry.launchMode, entry.acp
		entry.launchMode, entry.acp = open.Mode, open.ACP
		// A restart before this step is done finds the end recorded and runs
		// it, moving the session back to how it ended: this note says why.
		cut := *end
		cut.Note = resumeCutNote + "the server restarted"
		entry.end = &cut
		entry.starting, entry.endedBefore, entry.relaunchedAt = &startIntent{Step: protocol.SandboxStepSaveEarlier}, endedAs(latest), now
		undo = func() error {
			entry.starting, entry.endedBefore, entry.startClaim, entry.end = nil, nil, nil, end
			entry.startedAt, entry.relaunchedAt, entry.endDone = startedAt, relaunchedAt, nil
			entry.launchMode, entry.acp = mode, acp
			close(saving)
			return s.writeSidecar(entry.sidecar())
		}
	} else {
		switch left, readErr := s.readSidecar(run); {
		case readErr == nil && (left.ContainerID != "" || left.DestroyPending || left.EvidencePending):
			return refuse(fmt.Errorf("%w: session %s is still ending; try again", ErrInvalidTransition, run))
		case readErr != nil && !os.IsNotExist(readErr):
			return refuse(fmt.Errorf("scheduler: resume: read the session's record: %w", readErr))
		}
		turns, since, readErr := s.cfg.Store.RunRefusals(ctx, run, latest.HarnessSessionID)
		if readErr != nil {
			return refuse(fmt.Errorf("scheduler: resume: %w", readErr))
		}
		entry = s.entryFromSidecar(latest, sidecar{
			RefusedTurns: turns, RefusedSince: since,
			RunID: string(run), WorkspaceID: string(latest.WorkspaceID), Mode: open.Mode, AgentSessionID: latest.HarnessSessionID,
			RelaunchedAt: &now, EvidenceIdentity: fmt.Sprintf("launch:%d", now.UnixNano()),
			Starting: &startIntent{Step: protocol.SandboxStepStart}, EndedBefore: endedAs(latest),
		})
		entry.gone = true
	}
	entry.startClaim, entry.startedAt = release, now
	if err = s.writeSidecar(entry.sidecar()); err != nil {
		err = fmt.Errorf("scheduler: resume: record the start: %w", err)
	} else {
		err = s.cfg.Store.ClaimRunSandbox(ctx, open)
	}
	if err != nil {
		if undoErr := undo(); undoErr != nil && !os.IsNotExist(undoErr) {
			err = errors.Join(err, fmt.Errorf("scheduler: put back the record of a refused resume: %w", undoErr))
		}
		return refuse(err)
	}
	// The row names the chosen login before any build can read it; one that
	// cannot be written leaves the session open with that start error.
	var accountErr error
	if login != nil {
		if _, err = s.cfg.Store.SetRunAccount(ctx, run, login.account, login.perUse, store.RunAccountManualReason, now); err != nil {
			accountErr = fmt.Errorf("record the session's login: %w", err)
			entry.startErr = publicRunStatusReason(accountErr.Error())
			if saving == nil {
				entry.starting = nil
			}
		}
	}
	if entry.refusedTurns != 0 && (open.Mode != latest.Mode || login != nil && accountErr == nil && login.account != latest.Account()) {
		s.clearRefusalsLocked(entry)
	}
	entry.status, entry.reason, entry.activity = domain.RunNeedsAttention, "", open.Activity
	s.runs[run] = entry
	s.publish(ctx, events.Event{
		WorkspaceID: open.WorkspaceID, RunID: run, ActorID: actor,
		Payload: events.RunStatusPayload{From: latest.Status, To: domain.RunNeedsAttention, Activity: open.Activity, StatusSeq: open.StatusSeq},
	})
	if open.Mode != latest.Mode {
		s.publish(ctx, events.Event{WorkspaceID: open.WorkspaceID, RunID: run, ActorID: actor, Payload: events.RunModePayload{Mode: open.Mode, Previous: latest.Mode}})
	}
	s.mu.Unlock()
	if latest.ArchivedAt != nil {
		s.publishArchived(ctx, open, actor)
	}
	s.archiveMu.Unlock()
	if err = s.endRunWaits(ctx, run, "the run was relaunched"); err != nil {
		slog.Warn("scheduler: end the resumed session's waits", "run", run, "error", err)
	}
	if login != nil && accountErr == nil {
		s.publishAccount(ctx, run, latest.Account())
	}
	switch {
	case saving != nil:
		s.publishSleep(entry)
		s.goMove(func() { s.buildAfterEarlierWork(entry, saving) })
	case accountErr != nil:
		s.sandboxGone(entry, nil)
		s.handBackClaim(entry)
	default:
		s.publishSleep(entry)
		s.goBuild(entry)
	}
	return s.freshen(ctx, open), nil
}

// buildAfterEarlierWork builds the new sandbox of entry's session once the
// sandbox it kept has had its work saved and is removed. saving closes as
// that first step lets go of the kept sandbox's end.
func (s *Scheduler) buildAfterEarlierWork(entry *supervised, saving chan struct{}) {
	if s.saveEarlierWork(entry, saving) {
		s.mu.Lock()
		failed := entry.startErr != ""
		s.mu.Unlock()
		if !failed {
			s.goBuild(entry)
			return
		}
	}
	s.handBackClaim(entry)
}

// saveEarlierWork is the step "Saving earlier work": the end entry's
// session recorded for the sandbox it kept, without the status, which the
// resume reopened, and without the checkout, which the build takes up, kept
// as it is when the VM did not boot. It reports whether that sandbox is
// gone; one that could not be removed puts the session back as it ended,
// for the drain to try again.
func (s *Scheduler) saveEarlierWork(entry *supervised, saving chan struct{}) bool {
	defer func() {
		s.mu.Lock()
		entry.endDone = nil
		s.mu.Unlock()
		close(saving)
	}()
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	run := entry.runID
	ctx, release, ok := s.holdForEnd(runtime.ForCapture(context.WithoutCancel(s.superCtx)), run)
	if !ok {
		return false
	}
	defer release()
	s.mu.Lock()
	intent := *entry.end
	cid, asleep := entry.containerID, !entry.asleepSince.IsZero()
	down := asleep || entry.exitObserved
	still := down || entry.paused
	s.mu.Unlock()
	s.stopForEnd(ctx, entry, cid, still, false)
	freeVM := func() {}
	defer func() { freeVM() }()
	if intent.Step == protocol.SandboxStepSave {
		var stopped bool
		if freeVM, _, stopped, _ = s.saveForEnd(ctx, entry, &intent, cid, asleep, false, down); stopped {
			if s.superCtx.Err() == nil {
				s.mu.Lock()
				why := entry.end.BootError
				s.mu.Unlock()
				s.endResumeAsBefore(ctx, entry, errors.New(why))
			}
			return false
		}
		s.updateEnd(entry, func(i *endIntent) { i.Step, i.Published = protocol.SandboxStepRemove, intent.Published })
	}
	if err := s.StopDevelopmentRun(ctx, run); err != nil {
		slog.Warn("scheduler: stop the development resources of the sandbox a resumed session kept", "run", run, "error", err)
	}
	// As the end does: what no boot saved of a helper goes with the VM.
	if down && !s.endHelpersOf(ctx, entry, &intent, true) {
		s.endResumeAsBefore(ctx, entry, errors.New("the places of the subsessions beside the session were not freed"))
		return false
	}
	if cid != "" {
		if err := s.destroyDevelopmentContainer(ctx, run, cid); err != nil {
			s.retryEnd(entry, fmt.Errorf("remove the sandbox: %w", err))
			s.endResumeAsBefore(ctx, entry, err)
			return false
		}
	}
	freeVM()
	freeVM = func() {}
	s.sizeLost(context.WithoutCancel(ctx), run, cid)
	now := time.Now().UTC()
	s.mu.Lock()
	entry.end, entry.finalizing = nil, false
	entry.evidenceIdentity = fmt.Sprintf("launch:%d", now.UnixNano())
	s.mu.Unlock()
	s.sandboxGone(entry, nil)
	return true
}

// endResumeAsBefore ends entry's session as it was before the resume, whose
// first step could not boot or remove the sandbox it kept for cause: that
// end is left to the drain, which tries again.
func (s *Scheduler) endResumeAsBefore(ctx context.Context, entry *supervised, cause error) {
	s.mu.Lock()
	err := s.endAsBeforeLocked(ctx, entry, entry.endedBefore, "")
	if err == nil {
		entry.starting, entry.endedBefore = nil, nil
		err = s.writeSidecar(entry.sidecar())
	}
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: end the session again after its resume could not remove the sandbox it kept", "run", entry.runID, "error", err)
	}
	s.publishSleep(entry)
	s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, resumeCutNote+cause.Error())
}

// resumeCutNote, with the cause, notes a resume whose first step did not
// save and remove the sandbox the session kept.
const resumeCutNote = "Cloudfield could not save and remove the sandbox this session kept, so the session did not resume; resume it to try again: "

// goBuild builds the sandbox of entry's session, which a person's resume
// reopened with none, after that call answered.
func (s *Scheduler) goBuild(entry *supervised) {
	s.goMove(func() {
		if err := s.wake(context.WithValue(s.superCtx, resuming{}, true), entry); err != nil {
			slog.Info("scheduler: the sandbox of a resumed session did not start", "run", entry.runID, "error", err)
		}
		s.handBackClaim(entry)
	})
}

// handBackClaim lets go of the admission a resume took for the build of
// entry's sandbox, when no build ran to take it over.
func (s *Scheduler) handBackClaim(entry *supervised) {
	s.mu.Lock()
	claim := entry.startClaim
	entry.startClaim = nil
	s.mu.Unlock()
	if claim != nil {
		claim()
	}
}

// closeAsBefore closes entry's session by writing back the end a resume
// reopened it from, and reports whether it did: only while no sandbox has
// started for the session since, and the last try failed.
func (s *Scheduler) closeAsBefore(ctx context.Context, entry *supervised, spec closeSpec) (bool, error) {
	if err := entry.lockLifecycle(ctx); err != nil {
		return true, err
	}
	defer entry.lifecycleMu.Unlock()
	run := entry.runID
	s.mu.Lock()
	back := entry.endedBefore
	if s.runs[run] != entry || back == nil || !entry.gone || entry.startErr == "" || entry.starting != nil || entry.status.Terminal() || entry.finalizing {
		s.mu.Unlock()
		return false, nil
	}
	err := s.closeRefusalLocked(ctx, run, spec)
	if err == nil {
		err = s.endAsBeforeLocked(ctx, entry, back, spec.actor)
	}
	if err != nil {
		s.mu.Unlock()
		return true, err
	}
	entry.endedBefore = nil
	delete(s.runs, run)
	s.refused.Delete(run)
	s.mu.Unlock()
	s.acp.ended(run)
	s.removeSidecar(run)
	s.closeDone(entry)
	return true, nil
}

// endAsBeforeLocked writes back the end back records on entry's session,
// which a resume reopened and no sandbox started for since. The caller
// holds s.mu.
func (s *Scheduler) endAsBeforeLocked(ctx context.Context, entry *supervised, back *endedBefore, actor domain.MemberID) error {
	row, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return err
	}
	from, mode, acp := row.Status, row.Mode, row.ACP
	if back.Mode != "" {
		row.Mode, row.ACP = back.Mode, back.ACP
	}
	row.Status, row.Reason, row.Activity = back.Status, back.Reason, ""
	row.StartedAt, row.FinishedAt, row.StatusChangedAt = back.StartedAt, back.FinishedAt, back.StatusChangedAt
	row.Review, row.ReviewChangedAt = back.Review, back.ReviewChangedAt
	if err = s.cfg.Store.UpdateRun(ctx, row); err != nil {
		return fmt.Errorf("scheduler: write back the earlier end of session %s: %w", entry.runID, err)
	}
	// UpdateRun writes the mode but not acp.
	if row.ACP != acp {
		if err = s.cfg.Store.SetRunMode(ctx, entry.runID, row.Mode, row.ACP); err != nil {
			slog.Warn("scheduler: write back whether the session runs over ACP", "run", entry.runID, "error", err)
		}
	}
	s.judgeExposed(ctx, entry.runID, back.Status)
	// UpdateRun cleared outcome_unseen and set finish_unopened with the
	// status change.
	if back.OutcomeUnseen {
		if _, flagErr := s.cfg.Store.FinishRunReported(ctx, entry.runID, back.Status, back.Reason, "", nil, nil); flagErr != nil {
			slog.Warn("scheduler: mark the earlier outcome unseen again", "run", entry.runID, "error", flagErr)
		}
	}
	if !back.FinishUnopened {
		if _, flagErr := s.cfg.Store.ClearRunFinishUnopened(ctx, entry.runID); flagErr != nil {
			slog.Warn("scheduler: mark the earlier finish opened again", "run", entry.runID, "error", flagErr)
		}
	}
	if back.ArchivedAt != nil {
		if _, archiveErr := s.cfg.Store.SetRunArchived(ctx, entry.runID, back.ArchivedAt); archiveErr != nil {
			slog.Warn("scheduler: archive the session again", "run", entry.runID, "error", archiveErr)
		}
	}
	entry.status, entry.reason = back.Status, back.Reason
	entry.launchMode, entry.acp = row.Mode, row.ACP
	stored := s.freshen(ctx, row)
	s.publish(ctx, events.Event{
		WorkspaceID: entry.workspaceID, RunID: entry.runID, ActorID: actor,
		Payload: events.RunStatusPayload{From: from, To: back.Status, Reason: back.Reason, StatusSeq: stored.StatusSeq,
			OutcomeUnseen: stored.OutcomeUnseen, FinishUnopened: stored.FinishUnopened, Review: stored.Review, ReviewChangedAt: stored.ReviewChangedAt},
	})
	if row.Mode != mode {
		s.publish(ctx, events.Event{WorkspaceID: entry.workspaceID, RunID: entry.runID, ActorID: actor, Payload: events.RunModePayload{Mode: row.Mode, Previous: mode}})
	}
	return nil
}
