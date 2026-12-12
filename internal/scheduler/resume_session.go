package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ResumeOptions are a caller's say in the resume of an ended session.
type ResumeOptions struct {
	// Allowed is asked, with the session's row as it ended, before anything
	// of the session is written. Its error refuses the resume.
	Allowed func(ended *domain.Run) error
	// Account, when set, is the login the session's sandbox mounts from now
	// on, in place of the one it records. The caller checked that the
	// session may use it. A sandbox the session kept mounts the old login,
	// so a resume on another one builds a new sandbox.
	Account *domain.Account
	// Detach detaches a subsession whose parent has ended from that parent
	// in the write that reopens it, so a refusal leaves it attached.
	Detach bool
}

// Relaunch is ResumeSession with nothing more to check.
func (s *Scheduler) Relaunch(ctx context.Context, run domain.RunID, actor domain.MemberID) (*domain.Run, error) {
	return s.ResumeSession(ctx, run, actor, ResumeOptions{})
}

// ResumeSession reopens ended session run, in the sandbox it kept when it
// still has one, and otherwise in a new one built on its branch: it then
// answers at once with the open row, and the build goes on. The session
// opens as needing attention, and its agent's next turn moves it on. It
// makes no row and no branch, and its terminal report is superseded, so the
// reopened agent can report again. A refusal changes nothing. A session
// that is open is resumed as Resume does it, but one with no sandbox is
// answered as it is: its build, or the start error it left, shows on it.
func (s *Scheduler) ResumeSession(ctx context.Context, run domain.RunID, actor domain.MemberID, opts ResumeOptions) (*domain.Run, error) {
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
	if old.Harness == "codex" && opts.Account != nil && (old.AccountLogin.Added() || opts.Account.Login.Added()) {
		return nil, errors.New("select a named Codex login only on a new session")
	}
	if !old.Status.Terminal() {
		s.mu.Lock()
		entry := s.runs[run]
		live := entry != nil && !entry.status.Terminal()
		noSandbox := live && entry.noSandbox()
		s.mu.Unlock()
		if !live {
			return nil, fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
		}
		if !noSandbox {
			if err = s.Resume(ctx, run, actor); err != nil {
				return nil, err
			}
		}
		return s.freshen(ctx, old), nil
	}
	if old.Harness == "codex" && old.AccountLogin.Added() {
		if err = s.checkCodexReuse(ctx, old); err != nil {
			return nil, err
		}
	}
	if !old.Mode.Interactive() {
		return nil, fmt.Errorf("%w: a background session ends with its task and takes no further turn; launch a new session on its branch", ErrInvalidTransition)
	}
	if opts.Allowed != nil {
		if err = opts.Allowed(old); err != nil {
			return nil, err
		}
	}
	mounted := old.AccountMember()
	if opts.Account != nil {
		mounted = opts.Account.Member
	}
	if err = legacyHome(old, mounted); err != nil {
		return nil, fmt.Errorf("%w; it stays closed, so launch a new session", err)
	}
	var login *resumeLogin
	if opts.Account != nil && *opts.Account != old.Account() {
		login = &resumeLogin{account: *opts.Account}
		if login.perUse, err = s.LoginPerUse(ctx, old.HomeMember(), login.account, old.Harness); err != nil {
			return nil, err
		}
	}
	entry, err := s.keptSandbox(ctx, old)
	if err != nil {
		return nil, err
	}
	switch {
	case entry != nil && login != nil:
		if err = s.cfg.Store.CheckLiveSessionLimit(ctx, old.MemberID); err != nil {
			return nil, err
		}
		if err = s.expireRetained(ctx, entry); err != nil {
			return nil, err
		}
	case entry != nil:
		reopened, keptErr := s.resumeKept(ctx, old, entry, actor, opts.Detach)
		if !errors.Is(keptErr, errSandboxMissing) {
			return reopened, keptErr
		}
	}
	if old.Harness == "codex" && old.AccountLogin.Added() {
		if err = s.checkCodexWorkspace(ctx, old.WorkspaceID, old.AccountLogin); err != nil {
			return nil, err
		}
	}
	return s.resumeFresh(ctx, run, actor, login, opts.Detach)
}

// legacyHome refuses a sandbox for session run on account when run is a row
// from before account shares were narrowed and account is not its owner's:
// such a row records no home member, so the sandbox would mount the
// account's whole home.
func legacyHome(run *domain.Run, account domain.MemberID) error {
	if run.HomeMemberID != "" || run.MemberID == account {
		return nil
	}
	return fmt.Errorf("%w: session %s predates the narrowed account share, and its sandbox would mount the account owner's whole home", ErrInvalidTransition, run.ID)
}

// resumeLogin is a login a resume moves a session to, and whether it is billed
// per use.
type resumeLogin struct {
	account domain.Account
	perUse  bool
}

// keptSandbox is the record of the sandbox ended session old kept, when it
// can be resumed in it. One it kept and cannot use is removed first: its
// name is the session's, so no new sandbox is made beside it.
func (s *Scheduler) keptSandbox(ctx context.Context, old *domain.Run) (*supervised, error) {
	run := old.ID
	s.mu.Lock()
	entry := s.runs[run]
	adopted := false
	if entry == nil {
		fresh, ferr := s.cfg.Store.GetRun(ctx, run)
		sc, serr := s.readSidecar(run)
		if ferr == nil && serr == nil {
			serr = s.clampRetainedDeadlineLocked(fresh, &sc)
		}
		if ferr == nil && serr == nil && fresh.Status.Terminal() && (sc.Retained || sc.RetainedUntil != nil) && sc.ContainerID != "" {
			entry = s.entryFromSidecar(fresh, sc)
			entry.retained = true
			s.runs[run] = entry
			s.syncRunUserReservationsLocked()
			adopted = true
		}
	}
	if entry == nil {
		s.mu.Unlock()
		return nil, nil
	}
	retained := entry.retained
	usable := retained && !entry.destroyPending && !entry.evidencePending && s.cfg.RunContainerTTL >= 0 &&
		retainedReason(old.Status, old.Reason) && entry.retainedUntil != nil && time.Now().UTC().Before(*entry.retainedUntil)
	s.mu.Unlock()
	if adopted {
		// As recovery does: the adopted sandbox needs its one Wait owner, or
		// a natural exit leaves the row stranded.
		s.startSupervision(entry)
	}
	switch {
	case usable:
		return entry, nil
	case !retained:
		return nil, fmt.Errorf("%w: session %s is still ending; try again", ErrInvalidTransition, run)
	}
	if err := s.expireRetained(ctx, entry); err != nil {
		return nil, err
	}
	return nil, nil
}

// resumeKept reopens ended session old in the sandbox entry keeps for it:
// the frozen one is thawed with its agent, and one a sleep stopped starts
// again. A kept sandbox that cannot be used is removed and answered as
// errSandboxMissing, with the session still ended, for the caller to build
// one. One found removed once the row reopened is built in its place. Any
// other failure after the row reopened leaves the session open and its
// sandbox asleep with the error, to be woken again or closed.
func (s *Scheduler) resumeKept(ctx context.Context, old *domain.Run, entry *supervised, actor domain.MemberID, detach bool) (*domain.Run, error) {
	run := old.ID
	err := s.cfg.Store.CheckLiveSessionLimit(ctx, old.MemberID)
	if err != nil {
		return nil, err
	}
	// Outside lifecycleMu: the disk reclaim a reservation may run takes the
	// lock of each closed run it looks at, and leaves one being resumed.
	// A save under way finishes first, so the wake is measured on the memory
	// it wrote. A sleep that finishes before the lock is taken makes the run
	// reserve and take it again.
	admitted, err := s.admitStart(ctx)
	if err != nil {
		return nil, err
	}
	defer admitted()
	s.mu.Lock()
	entry.relaunching++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		entry.relaunching--
		s.mu.Unlock()
	}()
	reserved := false
	for {
		s.mu.Lock()
		sleeping, done := entry.sleeping, entry.sleepDone
		asleep := !entry.asleepSince.IsZero()
		cid := entry.containerID
		s.mu.Unlock()
		if sleeping {
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, fmt.Errorf("wait for the session to finish falling asleep: %w", ctx.Err())
			}
		}
		if asleep && !reserved {
			release, capErr := s.reserveWake(ctx, run, cid, true)
			if capErr != nil {
				return nil, capErr
			}
			defer release()
			defer s.needGuest(cid)()
			reserved = true
		}
		if lockErr := entry.lockLifecycle(ctx); lockErr != nil {
			return nil, lockErr
		}
		s.mu.Lock()
		asleep = !entry.asleepSince.IsZero()
		s.mu.Unlock()
		if !asleep || reserved {
			break
		}
		entry.lifecycleMu.Unlock()
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	fresh, ferr := s.cfg.Store.GetRun(ctx, run)
	deadline := entry.retainedUntil
	if ferr != nil {
		s.mu.Unlock()
		return nil, ferr
	}
	owned := s.runs[run] == entry && fresh.Status.Terminal()
	valid := owned && entry.retained && !entry.destroyPending && !entry.evidencePending &&
		fresh.Mode.Interactive() && retainedReason(fresh.Status, fresh.Reason) &&
		deadline != nil && time.Now().UTC().Before(*deadline)
	paused, cid, asleep := entry.paused, entry.containerID, !entry.asleepSince.IsZero()
	s.mu.Unlock()
	if valid && s.ompBeforeBroker(fresh) {
		return nil, fmt.Errorf("scheduler: omp session %s started before the server ran omp's auth broker; its VM would open %s's ~/.omp/agent/agent.db beside the broker, so it cannot reopen; launch a new session", fresh.ID, fresh.AccountMember())
	}
	if !valid {
		if !owned {
			return nil, retainedTransitionError()
		}
		if expireErr := s.expireRetainedLocked(ctx, entry, ""); expireErr != nil {
			return nil, expireErr
		}
		return nil, errSandboxMissing
	}
	// The limit is read again here, after any wait for a sleep or for
	// admission, so a refusal from the claim below is rare.
	if err = s.cfg.Store.CheckLiveSessionLimit(ctx, fresh.MemberID); err != nil {
		return nil, err
	}
	// Nothing in the sandbox runs again before its files hold no pack it
	// must not read. A session whose files cannot be set right stays ended.
	if err = s.clearForeignPack(ctx, entry); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	// StartedAt is on the row before the container is thawed. The sidecar
	// carries the same launch generation so a crash at either write boundary
	// can resume one finish-capture identity.
	identity := fmt.Sprintf("launch:%d", now.UnixNano())
	// archiveMu serializes this re-read-then-claim against SetArchived so the
	// two can never interleave, and s.mu does the same against Seen. The
	// record's closing report and turn end are cleared on disk, and the end
	// it reopens from written there, before the row reopens: a crash after
	// the claim cannot re-arm the reopened session with them.
	s.archiveMu.Lock()
	s.mu.Lock()
	latest, err := s.cfg.Store.GetRun(ctx, run)
	if err == nil && (s.runs[run] != entry || !latest.Mode.Interactive() || !retainedReason(latest.Status, latest.Reason)) {
		err = retainedTransitionError()
	}
	if err != nil {
		s.mu.Unlock()
		s.archiveMu.Unlock()
		return nil, err
	}
	reported, idleReason, idleShown, agentReport, parkedAt, relaunchedAt := entry.reported, entry.idleReason, entry.idleShown, entry.agentReport, entry.parkedAt, entry.relaunchedAt
	entry.reported = ""
	entry.idleReason, entry.idleShown = "", false
	entry.agentReport, entry.parkedAt = agentstatus.Report{}, time.Time{}
	entry.relaunchedAt = now
	entry.endedBefore = endedAs(latest)
	entry.endedBefore.RetainedUntil = deadline
	open := reopenedRow(latest, now)
	open.Detached = open.Detached || detach
	if err = s.writeSidecar(entry.sidecar()); err != nil {
		err = fmt.Errorf("scheduler: resume: record the end the session reopens from: %w", err)
	} else {
		err = s.cfg.Store.ClaimRunSandbox(ctx, open)
	}
	if err != nil {
		// A session the claim refused stays ended, as it was before.
		entry.reported, entry.idleReason, entry.idleShown, entry.agentReport, entry.parkedAt, entry.relaunchedAt = reported, idleReason, idleShown, agentReport, parkedAt, relaunchedAt
		entry.endedBefore = nil
		if restoreErr := s.writeSidecar(entry.sidecar()); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("scheduler: restore the ended session's record after a refused resume: %w", restoreErr))
		}
		s.mu.Unlock()
		s.archiveMu.Unlock()
		return nil, err
	}
	// A resume is a new execution lifetime even when the same container is
	// thawed. Its callbacks must not inherit an idle hold. A thawed agent
	// still shows the requests it had open. A closed session that slept kept
	// no memory: its agent starts again without them.
	if asleep {
		entry.pendingInputs = nil
		dropSudoLocked(entry, "the session was relaunched, so this command's request was withdrawn")
	}
	entry.inputPublishPending = false
	entry.postParkActivity = time.Time{}
	s.mu.Unlock()
	if latest.ArchivedAt != nil {
		s.publishArchived(ctx, open, actor)
	}
	s.archiveMu.Unlock()
	resumed := false
	// opened makes the record an open session's, asleep with cause when its
	// kept sandbox did not start.
	opened := func(cause error) {
		s.mu.Lock()
		entry.status, entry.reason, entry.activity, entry.cause = domain.RunNeedsAttention, "", open.Activity, ""
		entry.startedAt = now
		entry.evidenceIdentity = identity
		entry.retained, entry.retainedUntil = false, nil
		entry.destroyPending, entry.cleanupError = false, ""
		entry.captureRetry, entry.captureWaived = cleanupRetry{}, false
		entry.personPaused = false
		if cause == nil {
			entry.paused, entry.endedBefore = false, nil
			entry.asleepSince, entry.wakeErr, entry.wakeErrSince, entry.loadErr = time.Time{}, nil, time.Time{}, ""
		} else {
			entry.paused = true
			if entry.asleepSince.IsZero() {
				entry.asleepSince = now
			}
			entry.wakeErr, entry.wakeErrSince = cause, now
		}
		entry.inputPublishPending = len(entry.inputs()) != 0
		s.publish(ctx, events.Event{
			WorkspaceID: open.WorkspaceID, RunID: run, ActorID: actor,
			Payload: events.RunStatusPayload{From: old.Status, To: domain.RunNeedsAttention, Activity: open.Activity, StatusSeq: open.StatusSeq},
		})
		if werr := s.writeSidecar(entry.sidecar()); werr != nil {
			slog.Warn("scheduler: record the resumed session", "run", run, "error", werr)
		}
		if rerr := s.refreshActivityLocked(ctx, entry); rerr != nil {
			slog.Warn("scheduler: show the resumed session's open requests", "run", run, "error", rerr)
		}
		if entry.inputPublishPending {
			if perr := s.publishPendingInputLocked(ctx, entry); perr != nil {
				slog.Warn("scheduler: publish the resumed session's open requests", "run", run, "error", perr)
			}
		}
		s.publishRetentionLocked(run)
		s.mu.Unlock()
	}
	failed := func(cause error) (*domain.Run, error) {
		clean := context.WithoutCancel(ctx)
		s.cfg.Git.StopDiffWatch(run)
		_ = s.entryDriver(entry).Stop(clean, run)
		// A boot that started no agent said so on the record.
		s.acp.ended(run)
		if errors.Is(cause, runtime.ErrNotFound) {
			if endErr := s.MarkDevelopmentContainerEnded(clean, run); endErr != nil {
				slog.Warn("scheduler: record the terminals of a kept sandbox that was removed", "run", run, "error", endErr)
			}
			opened(cause)
			s.removeSandboxFiles(run)
			s.sandboxGone(entry, nil)
			s.goBuild(entry)
			return s.freshen(ctx, open), nil
		}
		// While the record still says the sandbox is a closed session's, so a
		// VM is stopped and not saved again.
		var stopErr error
		switch mustStop := resumed || !paused; {
		case mustStop && asleep:
			stopErr = s.stopAsleep(clean, entry)
		case mustStop:
			stopErr = s.cfg.Runtime.Pause(clean, cid)
		}
		if stopErr != nil && !errors.Is(stopErr, runtime.ErrNotFound) {
			cause = errors.Join(cause, fmt.Errorf("scheduler: stop the kept sandbox again: %w", stopErr))
		}
		opened(cause)
		s.publishSleep(entry)
		return nil, fmt.Errorf("the session is open and its sandbox did not start; wake it to try again, or close it: %w", cause)
	}

	// Only a resume the row took ends the waits: a refused one leaves them
	// as the ended session had them.
	if err = s.endRunWaits(ctx, run, "the run was relaunched"); err != nil {
		return failed(err)
	}
	// A sleeping session's VM is restored or started from its disk: a
	// restored agent survives, and a start from the disk gives the pack
	// in its command (setBootCommand).
	if !paused || !asleep {
		if err = s.packStandardSurviving(ctx, entry); err != nil {
			return failed(err)
		}
	}
	var woken woke
	if paused && asleep {
		if !reserved {
			return failed(retainedTransitionError())
		}
		waking := make(chan struct{})
		s.mu.Lock()
		entry.waking = waking
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			entry.waking = nil
			close(waking)
			s.mu.Unlock()
		}()
		if woken, err = s.startAsleep(ctx, entry); err != nil {
			return failed(err)
		}
		defer s.endStartPriority(cid)
		resumed = true
		if woken.restored {
			if err = s.packStandardSurviving(ctx, entry); err != nil {
				return failed(err)
			}
		}
	} else if paused {
		if err = s.cfg.Runtime.Resume(ctx, cid); err != nil {
			return failed(err)
		}
		resumed = true
		// The ACP driver will not exec into a container it thinks is frozen.
		s.mu.Lock()
		entry.paused = false
		s.mu.Unlock()
	}
	if err = s.checkMountedCodex(ctx, open, cid, entry.home); err != nil {
		return failed(err)
	}
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err != nil {
		return failed(err)
	}
	if err = s.entryDriver(entry).Resume(ctx, entry, att); err != nil {
		_ = att.Close()
		return failed(err)
	}
	if err = s.cfg.Git.StartDiffWatch(ctx, open.WorkspaceID, run); err != nil {
		return failed(err)
	}
	if err = s.reopenDevelopment(ctx, run); err != nil {
		return failed(err)
	}
	// Superseded only once nothing can fail the resume.
	if reports, ok := s.cfg.Store.(store.CoordTerminalReportStore); ok {
		if err = reports.SupersedeCoordTerminalReport(ctx, run); err != nil {
			return failed(fmt.Errorf("scheduler: resume: %w", err))
		}
	}
	opened(nil)
	s.acp.reportOpenError(run)
	s.syncWoken(ctx, entry)
	// A restore the agent refused set its error while the session was still
	// ended, which publishes nothing.
	if asleep || s.conversationWaits(run) {
		s.publishSleep(entry)
	}
	if woken.closed {
		s.noteWake(ctx, run, woken)
	}
	return s.freshen(ctx, open), nil
}

// reopenedRow is ended row r as a resume opens it at now: needing
// attention until its agent's next turn.
func reopenedRow(r *domain.Run, now time.Time) *domain.Run {
	open := *r
	open.Status, open.Reason, open.Activity = domain.RunNeedsAttention, "", domain.ActivityWaiting
	open.StartedAt, open.FinishedAt, open.StatusChangedAt = &now, nil, &now
	if open.Review != "" {
		open.Review, open.ReviewChangedAt = "", &now
	}
	return &open
}

// resumeFresh reopens ended session run, which keeps no sandbox, and starts
// the build of a new one, which goes on after it answers. The record with
// its intent is on disk before the row is claimed, so a crash between the
// two finds an intent on an ended session and never an open row with
// nothing. The call takes the launch's admission and hands it to the build.
// login, when set, is written to the reopened row for the build to mount.
func (s *Scheduler) resumeFresh(ctx context.Context, run domain.RunID, actor domain.MemberID, login *resumeLogin, detach bool) (*domain.Run, error) {
	admitted, err := s.admitStart(ctx)
	if err != nil {
		return nil, err
	}
	release, err := s.reserveLaunch(ctx, run, false, nil)
	admitted()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	s.archiveMu.Lock()
	s.mu.Lock()
	refuse := func(err error) (*domain.Run, error) {
		s.mu.Unlock()
		s.archiveMu.Unlock()
		release()
		return nil, err
	}
	if s.runs[run] != nil || s.pending[run] != nil {
		return refuse(fmt.Errorf("%w: session %s is still ending; try again", ErrInvalidTransition, run))
	}
	if s.sweeping[run] {
		return refuse(fmt.Errorf("%w: session %s's checkout is being removed; try again", ErrInvalidTransition, run))
	}
	latest, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return refuse(err)
	}
	if !latest.Status.Terminal() {
		return refuse(fmt.Errorf("%w: session %s is already open", ErrInvalidTransition, run))
	}
	switch left, readErr := s.readSidecar(run); {
	case readErr == nil && (left.ContainerID != "" || left.DestroyPending || left.EvidencePending):
		return refuse(fmt.Errorf("%w: session %s is still ending; try again", ErrInvalidTransition, run))
	case readErr != nil && !os.IsNotExist(readErr):
		return refuse(fmt.Errorf("scheduler: resume: read the session's record: %w", readErr))
	}
	entry := s.entryFromSidecar(latest, sidecar{
		RunID: string(run), WorkspaceID: string(latest.WorkspaceID), Mode: latest.Mode, AgentSessionID: latest.HarnessSessionID,
		RelaunchedAt: &now, EvidenceIdentity: fmt.Sprintf("launch:%d", now.UnixNano()),
		Starting: &startIntent{Step: protocol.SandboxStepStart}, EndedBefore: endedAs(latest),
	})
	entry.gone, entry.startClaim, entry.startedAt = true, release, now
	if err = s.writeSidecar(entry.sidecar()); err != nil {
		return refuse(fmt.Errorf("scheduler: resume: record the start: %w", err))
	}
	open := reopenedRow(latest, now)
	open.Detached = open.Detached || detach
	if err = s.cfg.Store.ClaimRunSandbox(ctx, open); err != nil {
		if rmErr := os.Remove(s.sidecarPath(run)); rmErr != nil && !os.IsNotExist(rmErr) {
			err = errors.Join(err, fmt.Errorf("scheduler: remove the record of a refused resume: %w", rmErr))
		}
		return refuse(err)
	}
	// The row names the chosen login before any build can read it; one that
	// cannot be written leaves the session open with that start error.
	var accountErr error
	if login != nil {
		if _, err = s.cfg.Store.SetRunAccount(ctx, run, login.account, login.perUse, store.RunAccountManualReason, now); err != nil {
			accountErr = fmt.Errorf("record the session's login: %w", err)
			entry.starting, entry.startErr = nil, publicRunStatusReason(accountErr.Error())
		}
	}
	entry.status, entry.reason, entry.activity = domain.RunNeedsAttention, "", open.Activity
	s.runs[run] = entry
	s.publish(ctx, events.Event{
		WorkspaceID: open.WorkspaceID, RunID: run, ActorID: actor,
		Payload: events.RunStatusPayload{From: latest.Status, To: domain.RunNeedsAttention, Activity: open.Activity, StatusSeq: open.StatusSeq},
	})
	s.publishRetentionLocked(run)
	s.mu.Unlock()
	if latest.ArchivedAt != nil {
		s.publishArchived(ctx, open, actor)
	}
	s.archiveMu.Unlock()
	if err = s.endRunWaits(ctx, run, "the run was relaunched"); err != nil {
		slog.Warn("scheduler: end the resumed session's waits", "run", run, "error", err)
	}
	if accountErr != nil {
		s.sandboxGone(entry, nil)
		s.handBackClaim(entry)
		return s.freshen(ctx, open), nil
	}
	if login != nil {
		s.publishAccount(ctx, run, latest.Account())
	}
	s.publishSleep(entry)
	s.goBuild(entry)
	return s.freshen(ctx, open), nil
}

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

// closeNoSandboxLocked closes entry's open session, which has no sandbox,
// by writing its status: there is nothing to stop or commit. The caller
// holds entry.lifecycleMu and s.mu, which this lets go of.
func (s *Scheduler) closeNoSandboxLocked(ctx context.Context, entry *supervised, spec closeSpec) error {
	run := entry.runID
	if err := s.transitionOutcomeLocked(ctx, run, entry.workspaceID, entry.status, spec.outcome, "closed", spec.actor, spec.cause()); err != nil {
		s.mu.Unlock()
		return err
	}
	delete(s.runs, run)
	s.publishRetentionLocked(run)
	s.mu.Unlock()
	spec.written()
	s.acp.ended(run)
	s.removeSidecar(run)
	s.closeDone(entry)
	if err := s.captureFinishEvidence(ctx, run, spec.outcome, "none"); err != nil {
		logEvidenceFailure(run, err)
		s.persistEvidencePending(run, "none", err)
		return err
	}
	return nil
}

// closeAsBefore closes entry's session by writing back the end a resume
// reopened it from, and reports whether it did: only while no sandbox has
// started for the session since, and the last try failed. A sandbox the
// session kept is kept again, as that end left it.
func (s *Scheduler) closeAsBefore(ctx context.Context, entry *supervised, spec closeSpec) (bool, error) {
	if err := entry.lockLifecycle(ctx); err != nil {
		return true, err
	}
	defer entry.lifecycleMu.Unlock()
	run := entry.runID
	s.mu.Lock()
	back := entry.endedBefore
	failed := entry.gone && entry.startErr != "" || !entry.gone && entry.wakeErr != nil && !entry.asleepSince.IsZero()
	if s.runs[run] != entry || back == nil || !failed || entry.starting != nil || entry.status.Terminal() || entry.finalizing {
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
	if !entry.gone {
		entry.retained, entry.retainedUntil, entry.paused = true, back.RetainedUntil, true
		entry.wakeErr, entry.wakeErrSince, entry.wakeFailures, entry.wakeRetryAt = nil, time.Time{}, 0, time.Time{}
		err = s.persistRetainedSidecar(entry.sidecar())
		s.publishRetentionLocked(run)
		s.mu.Unlock()
		s.publishSleep(entry)
		return true, err
	}
	delete(s.runs, run)
	s.publishRetentionLocked(run)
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
	from := row.Status
	row.Status, row.Reason, row.Activity = back.Status, back.Reason, ""
	row.StartedAt, row.FinishedAt, row.StatusChangedAt = back.StartedAt, back.FinishedAt, back.StatusChangedAt
	row.Review, row.ReviewChangedAt = back.Review, back.ReviewChangedAt
	if err = s.cfg.Store.UpdateRun(ctx, row); err != nil {
		return fmt.Errorf("scheduler: write back the earlier end of session %s: %w", entry.runID, err)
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
	stored := s.freshen(ctx, row)
	s.publish(ctx, events.Event{
		WorkspaceID: entry.workspaceID, RunID: entry.runID, ActorID: actor,
		Payload: events.RunStatusPayload{From: from, To: back.Status, Reason: back.Reason, StatusSeq: stored.StatusSeq,
			OutcomeUnseen: stored.OutcomeUnseen, FinishUnopened: stored.FinishUnopened, Review: stored.Review, ReviewChangedAt: stored.ReviewChangedAt},
	})
	return nil
}
