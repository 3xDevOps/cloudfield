package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	retainedCloseReason       = "closed" + domain.RetainedReasonSuffix
	retainedExpiredReason     = "retained container expired"
	retainedUnavailableReason = "retained container unavailable"
	retainedReclaimedReason   = "retained container reclaimed for disk space"
	recoveryPTYRetryInitial   = 10 * time.Millisecond
	recoveryPTYRetryMax       = 250 * time.Millisecond
	defaultExitProbeTimeout   = 2 * time.Second
	runRecoveryConcurrency    = 4
	// recoveryStepTimeout bounds each step of startup recovery that waits
	// for an answer from inside one session's container, which may never
	// come.
	recoveryStepTimeout = 30 * time.Second
)

func retainedTransitionError() error {
	return fmt.Errorf("%w: %s", ErrInvalidTransition, retainedUnavailableReason)
}

// Relaunch reopens the exact retained TUI run and container. It never creates
// a run row, checkout, branch, or replacement container. The run's terminal
// report is superseded, so the reopened agent can report again.
func (s *Scheduler) Relaunch(ctx context.Context, run domain.RunID, actor domain.MemberID) (*domain.Run, error) {
	old, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	lock := s.workspaceLock(old.WorkspaceID)
	lock.RLock()
	defer lock.RUnlock()
	old, err = s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	if !old.Mode.Interactive() || !retainedReason(old.Status, old.Reason) {
		return nil, retainedTransitionError()
	}

	// A negative retention policy is an explicit no-retention mode. A
	// durable sidecar still owns its container (and coordination assets)
	// until destruction is confirmed, but it must never be adopted.
	if s.cfg.RunContainerTTL < 0 {
		s.mu.Lock()
		entry := s.runs[run]
		s.mu.Unlock()
		if entry != nil && entry.retained {
			if derr := s.expireRetained(ctx, entry); derr != nil {
				return nil, errors.Join(retainedTransitionError(), derr)
			}
		} else if entry == nil {
			sc, serr := s.readSidecar(run)
			if serr == nil && (sc.Retained || sc.RetainedUntil != nil) && sc.ContainerID != "" {
				if entry := s.installRetainedDestroyOwner(ctx, old, sc); entry != nil {
					if derr := s.expireRetained(ctx, entry); derr != nil {
						return nil, errors.Join(retainedTransitionError(), derr)
					}
				}
			}
		}
		return nil, retainedTransitionError()
	}

	s.mu.Lock()
	entry := s.runs[run]
	adopted := false
	if entry == nil {
		fresh, ferr := s.cfg.Store.GetRun(ctx, run)
		sc, serr := s.readSidecar(run)
		if ferr == nil && serr == nil {
			serr = s.clampRetainedDeadlineLocked(fresh, &sc)
		}
		if ferr == nil && serr == nil && fresh.Status.Terminal() &&
			(sc.Retained || sc.RetainedUntil != nil) && sc.Mode.Interactive() && sc.ContainerID != "" {
			entry = s.entryFromSidecar(fresh, sc)
			entry.retained = true
			s.runs[run] = entry
			s.syncRunUserReservationsLocked()
			adopted = true
		}
	}
	s.mu.Unlock()
	if entry == nil {
		return nil, retainedTransitionError()
	}
	if adopted {
		// Sidecar fallback adoption must have the same single Wait owner as
		// normal recovery, otherwise a natural exit leaves the row stranded.
		s.startSupervision(entry)
	}
	if err = s.cfg.Store.CheckLiveSessionLimit(ctx, old.MemberID); err != nil {
		return nil, err
	}
	if old.HomeMemberID == "" && old.MemberID != old.AccountMember() {
		return nil, fmt.Errorf("%w: session %s predates the narrowed account share, and its container still mounts the account owner's whole home; it stays closed, so launch a new session",
			ErrInvalidTransition, run)
	}
	// Outside lifecycleMu: the disk reclaim a reservation may run takes the
	// lock of each closed run it looks at, and leaves one being relaunched.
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
	valid := s.runs[run] == entry && entry.retained && !entry.destroyPending && !entry.evidencePending &&
		fresh.Mode.Interactive() && retainedReason(fresh.Status, fresh.Reason) &&
		deadline != nil && time.Now().UTC().Before(*deadline)
	paused, cid, asleep := entry.paused, entry.containerID, !entry.asleepSince.IsZero()
	s.mu.Unlock()
	if valid && s.ompBeforeBroker(fresh) {
		return nil, fmt.Errorf("scheduler: omp session %s started before the server ran omp's auth broker; its VM would open %s's ~/.omp/agent/agent.db beside the broker, so it cannot reopen; launch a new session", fresh.ID, fresh.AccountMember())
	}
	if !valid {
		if entry.destroyPending || deadline == nil || !time.Now().UTC().Before(*deadline) {
			if deadline == nil || entry.destroyPending {
				s.mu.Lock()
				if s.runs[run] == entry && entry.retained {
					s.markRetainedDestroyDueLocked(entry)
				}
				s.mu.Unlock()
			}
			if expireErr := s.expireRetainedLocked(ctx, entry, ""); expireErr != nil {
				return nil, expireErr
			}
		}
		return nil, retainedTransitionError()
	}
	// This reopens existing compute, not a provisioning operation: Resume
	// only thaws the retained processes. Do not reserve startup capacity or
	// fall back to Start if the runtime can no longer resume this container.
	// A container a sleep stopped starts again instead, as a launch does.

	// Re-read so a stale snapshot cannot clobber metadata. The sidecar's
	// closing report and turn end are cleared on disk before the row reopens,
	// so a crash after promotion cannot re-arm the reopened run with them.
	// The limit is read again here, after any wait for a sleep or for
	// admission, so a refusal from the row's own check below is rare; that
	// refusal puts back what this clears.
	if err = s.cfg.Store.CheckLiveSessionLimit(ctx, fresh.MemberID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	s.mu.Lock()
	sameEntry := s.runs[run] == entry
	reported, idleReason, idleShown, agentReport, parkedAt, relaunchedAt := entry.reported, entry.idleReason, entry.idleShown, entry.agentReport, entry.parkedAt, entry.relaunchedAt
	var clearErr error
	if sameEntry {
		entry.reported = ""
		entry.idleReason, entry.idleShown = "", false
		entry.agentReport, entry.parkedAt = agentstatus.Report{}, time.Time{}
		entry.relaunchedAt = now
		clearErr = s.writeSidecar(entry.sidecar())
	}
	s.mu.Unlock()
	if !sameEntry {
		return nil, retainedTransitionError()
	}
	if clearErr != nil {
		return nil, fmt.Errorf("scheduler: relaunch: clear the reported outcome: %w", clearErr)
	}
	// archiveMu serializes this re-read-then-promote against SetArchived
	// so the two can never interleave. s.mu does the same against Seen, so
	// the flags a rollback restores are the ones this promotion clears.
	s.archiveMu.Lock()
	s.mu.Lock()
	latest, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		s.mu.Unlock()
		s.archiveMu.Unlock()
		return nil, err
	}
	if !latest.Mode.Interactive() || !retainedReason(latest.Status, latest.Reason) {
		s.mu.Unlock()
		s.archiveMu.Unlock()
		return nil, retainedTransitionError()
	}
	fresh = latest

	// StartedAt is persisted on the run row before the container is thawed.
	// The sidecar carries the same launch generation so a crash at either
	// write boundary can resume one finish-capture identity.
	relaunchIdentity := fmt.Sprintf("launch:%d", now.UnixNano())
	terminalRow := *fresh
	runningRow := *fresh
	runningRow.Status = domain.RunRunning
	runningRow.Reason = ""
	runningRow.Activity = domain.ActivityWorking
	runningRow.StartedAt = &now
	runningRow.FinishedAt = nil
	runningRow.StatusChangedAt = &now
	if runningRow.Review != "" {
		runningRow.Review, runningRow.ReviewChangedAt = "", &now
	}
	wasArchived := fresh.ArchivedAt != nil
	if wasArchived {
		if _, clearErr := s.cfg.Store.SetRunArchived(ctx, run, nil); clearErr != nil {
			s.mu.Unlock()
			s.archiveMu.Unlock()
			return nil, fmt.Errorf("scheduler: clear archived session before relaunch: %w", clearErr)
		}
		runningRow.ArchivedAt = nil
	}
	if updateErr := s.cfg.Store.UpdateRun(ctx, &runningRow); updateErr != nil {
		// A row the limit refused stays closed, as the session was before.
		if limit := (*store.LiveSessionLimitError)(nil); errors.As(updateErr, &limit) && s.runs[run] == entry {
			entry.reported, entry.idleReason, entry.idleShown, entry.agentReport, entry.parkedAt, entry.relaunchedAt = reported, idleReason, idleShown, agentReport, parkedAt, relaunchedAt
			if restoreErr := s.writeSidecar(entry.sidecar()); restoreErr != nil {
				updateErr = errors.Join(updateErr, fmt.Errorf("scheduler: restore the closed session's sidecar after a failed relaunch: %w", restoreErr))
			}
		}
		if wasArchived {
			// No restore was published, so clients still show the run as
			// archived; put the original timer back to match.
			if _, rearchiveErr := s.cfg.Store.SetRunArchived(context.WithoutCancel(ctx), run, fresh.ArchivedAt); rearchiveErr != nil {
				updateErr = errors.Join(updateErr, fmt.Errorf("scheduler: re-archive session after failed relaunch: %w", rearchiveErr))
			}
		}
		s.mu.Unlock()
		s.archiveMu.Unlock()
		return nil, updateErr
	}
	s.mu.Unlock()
	if wasArchived {
		s.publishArchived(ctx, &runningRow, actor)
	}
	s.archiveMu.Unlock()
	// A relaunch is a new execution lifetime even when the same container is
	// thawed. Its callbacks must not inherit an idle hold. A thawed agent
	// still shows the requests it had open. A closed session that slept kept
	// no memory: its agent starts again without them, and a rollback must
	// not save them.
	s.mu.Lock()
	entry.agentReport = agentstatus.Report{}
	if asleep {
		entry.pendingInputs = nil
		dropSudoLocked(entry, "the session was relaunched, so this command's request was withdrawn")
	}
	entry.inputPublishPending = false
	entry.parkedAt, entry.postParkActivity = time.Time{}, time.Time{}
	s.mu.Unlock()
	resumed := false
	var woken woke
	rollback := func(cause error) error {
		s.cfg.Git.StopDiffWatch(run)
		_ = s.entryDriver(entry).Stop(context.WithoutCancel(ctx), run)
		// A boot that started no agent said so on the record of a session
		// that is closed again.
		s.acp.ended(run)
		mustPause := resumed || !paused
		var pauseErr error
		switch {
		case mustPause && asleep:
			if perr := s.stopAsleep(context.WithoutCancel(ctx), entry); perr != nil && !errors.Is(perr, runtime.ErrNotFound) {
				pauseErr = fmt.Errorf("scheduler: relaunch rollback stop: %w", perr)
			}
		case mustPause:
			if perr := s.cfg.Runtime.Pause(context.WithoutCancel(ctx), cid); perr != nil &&
				!errors.Is(perr, runtime.ErrNotFound) {
				pauseErr = fmt.Errorf("scheduler: relaunch rollback pause: %w", perr)
			}
		}

		var activeSidecar sidecar
		active := false
		s.mu.Lock()

		// The promoted row is the source of truth until its terminal
		// replacement is durably restored. Keep the owner and sidecar
		// aligned with that row while the replacement is attempted.
		if s.runs[run] == entry {
			entry.status = domain.RunRunning
			entry.startedAt = now
			entry.evidenceIdentity = relaunchIdentity
			entry.paused = pauseErr == nil
			entry.retained = false
			entry.retainedUntil = nil
			entry.destroyPending = false
			entry.cleanupError = ""
			activeSidecar = entry.sidecar()
			active = true
		}
		s.mu.Unlock()
		if !active {
			return errors.Join(cause, errors.New("scheduler: relaunch rollback owner was replaced"))
		}

		activeSidecarErr := s.writeSidecar(activeSidecar)
		joinRollback := func(errs ...error) error {
			all := []error{cause}
			if activeSidecarErr != nil {
				all = append(all, fmt.Errorf("scheduler: relaunch rollback sidecar: %w", activeSidecarErr))
			}
			all = append(all, errs...)
			return errors.Join(all...)
		}
		if pauseErr != nil {
			return joinRollback(pauseErr)
		}

		// Retained marker before the terminal row: a reboot between the writes
		// sees either an active row (which wins over stale retention) or a
		// terminal row with durable retained ownership.
		s.mu.Lock()
		entry.evidenceIdentity = relaunchIdentity
		activeSidecar = entry.sidecar()
		s.mu.Unlock()
		retainedSidecar := activeSidecar
		retainedSidecar.Paused = true
		retainedSidecar.Retained = true
		retainedSidecar.RetainedUntil = deadline
		if markerErr := s.persistRetainedSidecar(retainedSidecar); markerErr != nil {
			// The marker write may have renamed its file before directory
			// fsync failed. Reassert the active sidecar so the promoted
			// running row remains the authoritative reboot state.
			restoreErr := s.writeSidecar(activeSidecar)
			if restoreErr != nil {
				restoreErr = fmt.Errorf("scheduler: relaunch rollback sidecar restore: %w", restoreErr)
			}
			return joinRollback(markerErr, restoreErr)
		}

		// Only after the retained marker/deadline is durable may this owner
		// become a retained terminal owner. A failed row write leaves the
		// promoted running row and its paused owner in charge. s.mu keeps
		// Seen from reading the row between this write and its flags.
		s.mu.Lock()
		if rowErr := s.cfg.Store.UpdateRun(ctx, &terminalRow); rowErr != nil {
			s.mu.Unlock()
			restoreErr := s.writeSidecar(activeSidecar)
			if restoreErr != nil {
				restoreErr = fmt.Errorf("scheduler: relaunch rollback sidecar restore: %w", restoreErr)
			}
			return joinRollback(fmt.Errorf("scheduler: relaunch rollback row: %w", rowErr), restoreErr)
		}
		s.judgeExposed(ctx, run, terminalRow.Status)
		// UpdateRun cleared outcome_unseen and set finish_unopened with the
		// status change; an outcome the owner had not seen is still unseen,
		// and a finish a member had opened is still opened.
		var unseenErr, unopenedErr error
		if terminalRow.OutcomeUnseen {
			if _, flagErr := s.cfg.Store.FinishRunReported(ctx, run, terminalRow.Status, terminalRow.Reason, "", nil, nil); flagErr != nil {
				unseenErr = fmt.Errorf("scheduler: relaunch rollback outcome unseen: %w", flagErr)
			}
		}
		if !terminalRow.FinishUnopened {
			if _, flagErr := s.cfg.Store.ClearRunFinishUnopened(ctx, run); flagErr != nil {
				unopenedErr = fmt.Errorf("scheduler: relaunch rollback finish unopened: %w", flagErr)
			}
		}

		if s.runs[run] == entry {
			entry.status = terminalRow.Status
			entry.paused = true
			entry.retained = true
			entry.retainedUntil = deadline
			entry.destroyPending = false
		}
		s.mu.Unlock()
		return joinRollback(unseenErr, unopenedErr)
	}

	// Only a relaunch the row took ends the waits: a refused one leaves
	// them as the closed session had them.
	if err = s.endRunWaits(ctx, run, "the run was relaunched"); err != nil {
		return nil, rollback(err)
	}
	// A sleeping session's VM is restored or started from its disk: a
	// restored agent survives, and a start from the disk gives the pack
	// in its command (setBootCommand).
	// Nothing in the sandbox runs again before its files hold no pack it
	// must not read.
	if err = s.clearForeignPack(ctx, entry); err != nil {
		return nil, rollback(err)
	}
	if !paused || !asleep {
		if err = s.packStandardSurviving(ctx, entry); err != nil {
			return nil, rollback(err)
		}
	}
	if paused && asleep {
		if !reserved {
			return nil, rollback(retainedTransitionError())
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
		how, startErr := s.startAsleep(ctx, entry)
		woken = how
		if startErr != nil {
			rolledBack := rollback(startErr)
			if errors.Is(startErr, runtime.ErrNotFound) {
				rolledBack = errors.Join(rolledBack, s.expireRetainedLocked(ctx, entry, ""))
			}
			return nil, rolledBack
		}
		defer s.endStartPriority(cid)
		resumed = true
		if how.restored {
			if err = s.packStandardSurviving(ctx, entry); err != nil {
				return nil, rollback(err)
			}
		}
	} else if paused {
		if resumeErr := s.cfg.Runtime.Resume(ctx, cid); resumeErr != nil {
			return nil, rollback(errors.Join(retainedTransitionError(), resumeErr))
		}
		resumed = true
		// The ACP driver will not exec into a container it thinks is frozen.
		s.mu.Lock()
		entry.paused = false
		s.mu.Unlock()
	}
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err != nil {
		return nil, rollback(err)
	}
	if startSessionErr := s.entryDriver(entry).Resume(ctx, entry, att); startSessionErr != nil {
		_ = att.Close()
		return nil, rollback(startSessionErr)
	}
	if diffWatchErr := s.cfg.Git.StartDiffWatch(ctx, fresh.WorkspaceID, run); diffWatchErr != nil {
		return nil, rollback(diffWatchErr)
	}
	if err := s.reopenDevelopment(ctx, run); err != nil {
		return nil, rollback(err)
	}

	s.mu.Lock()
	if s.runs[run] != entry {
		s.mu.Unlock()
		return nil, rollback(retainedTransitionError())
	}
	// Superseded only once nothing can roll the relaunch back. Must be
	// written under s.mu: overrideExitLocked relies on relaunchedAt.
	if reports, ok := s.cfg.Store.(store.CoordTerminalReportStore); ok {
		if supersedeErr := reports.SupersedeCoordTerminalReport(ctx, run); supersedeErr != nil {
			s.mu.Unlock()
			return nil, rollback(fmt.Errorf("scheduler: relaunch: %w", supersedeErr))
		}
	}
	entry.status, entry.reason, entry.activity, entry.cause = domain.RunRunning, "", domain.ActivityWorking, events.CauseTurn
	entry.startedAt = now
	entry.evidenceIdentity = relaunchIdentity
	entry.retained = false
	entry.retainedUntil = nil
	entry.paused = false
	entry.asleepSince, entry.wakeErr, entry.wakeErrSince, entry.loadErr = time.Time{}, nil, time.Time{}, ""
	entry.destroyPending = false
	entry.cleanupError = ""
	entry.captureRetry, entry.captureWaived = cleanupRetry{}, false
	entry.inputPublishPending = len(entry.inputs()) != 0
	s.publish(ctx, events.Event{
		WorkspaceID: fresh.WorkspaceID,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.RunStatusPayload{From: old.Status, To: domain.RunRunning, Activity: domain.ActivityWorking, Cause: events.CauseTurn, StatusSeq: runningRow.StatusSeq},
	})
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: clear retained sidecar after relaunch", "run", run, "error", werr)
	}
	if entry.inputPublishPending {
		if rerr := s.refreshActivityLocked(ctx, entry); rerr != nil {
			slog.Warn("scheduler: show the relaunched session's open requests", "run", run, "error", rerr)
		} else if shown, gerr := s.cfg.Store.GetRun(ctx, run); gerr == nil {
			runningRow = *shown
		}
		if perr := s.publishPendingInputLocked(ctx, entry); perr != nil {
			slog.Warn("scheduler: publish the relaunched session's open requests", "run", run, "error", perr)
		}
	}
	s.publishRetentionLocked(run)
	s.mu.Unlock()
	s.acp.reportOpenError(run)
	s.syncWoken(ctx, entry)
	// A restore the agent refused set its error while the session was still
	// closed, which publishes nothing.
	if asleep || s.conversationWaits(run) {
		s.publishSleep(entry)
	}
	if woken.closed {
		s.noteWake(ctx, run, woken)
	}
	return &runningRow, nil
}

// installRetainedDestroyOwner makes an uncertain boot-time destroy visible to
// the in-memory lifecycle and gives the bounded sweep a due entry to retry.
func (s *Scheduler) installRetainedDestroyOwner(ctx context.Context, r *domain.Run, scanned sidecar) *supervised {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[r.ID]; entry != nil {
		if !entry.status.Terminal() || !entry.retained || entry.containerID == "" ||
			(scanned.ContainerID != "" && entry.containerID != runtime.ID(scanned.ContainerID)) {
			return nil
		}
		s.markRetainedDestroyDueLocked(entry)
		return entry
	}
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		slog.Warn("scheduler: reload retained run before destroy retry", "run", r.ID, "error", err)
		return nil
	}
	if !fresh.Status.Terminal() {
		return nil
	}
	current, err := s.readSidecar(r.ID)
	if err != nil {
		slog.Warn("scheduler: reload retained sidecar before destroy retry", "run", r.ID, "error", err)
		return nil
	}
	if current.ContainerID == "" ||
		(scanned.ContainerID != "" && current.ContainerID != scanned.ContainerID) ||
		(!current.Retained && current.RetainedUntil == nil) {
		return nil
	}
	return s.adoptDestroyOwnerLocked(fresh, current)
}

// adoptRetainedOwnerLocked adopts a durable terminal retained sidecar while
// preserving its deadline. The caller must hold s.mu.
func (s *Scheduler) adoptRetainedOwnerLocked(r *domain.Run, sc sidecar) *supervised {
	if r == nil || !r.Status.Terminal() || sc.ContainerID == "" ||
		(!sc.Retained && sc.RetainedUntil == nil) {
		return nil
	}
	return s.adoptTerminalOwnerLocked(r, sc)
}

// adoptDestroyOwnerLocked makes a sidecar whose first Destroy failed due at
// once; the sweep retries without releasing credential or coordination
// ownership.
func (s *Scheduler) adoptDestroyOwnerLocked(r *domain.Run, sc sidecar) *supervised {
	sc.DestroyPending = true
	entry := s.adoptTerminalOwnerLocked(r, sc)
	if entry != nil {
		entry.destroyPending = true
		s.markRetainedDestroyDueLocked(entry)
	}
	return entry
}

// adoptTerminalOwnerLocked requires s.mu.
func (s *Scheduler) adoptTerminalOwnerLocked(r *domain.Run, sc sidecar) *supervised {
	if r == nil || (!sc.DestroyPending && sc.ContainerID == "") {
		return nil
	}
	if entry := s.runs[r.ID]; entry != nil {
		if entry.containerID == "" || entry.containerID != runtime.ID(sc.ContainerID) {
			return nil
		}
		entry.retained = true
		entry.destroyPending = sc.DestroyPending
		entry.evidencePending = sc.EvidencePending
		entry.cleanupError = publicCleanupError(sc.CleanupError)
		return entry
	}
	mode := sc.Mode
	if mode == "" {
		mode = r.Mode
	}
	sc.Mode = mode
	entry := s.entryFromSidecar(r, sc)
	entry.retained = true
	entry.destroyPending = sc.DestroyPending
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	return entry
}

// adoptLiveSidecar installs an active run's durable container owner after a
// recovery probe was inconclusive. A stale retained marker can only be from a
// relaunch whose row update already won; active rows must not be treated as
// terminal retention when a later close reconciles them.
func (s *Scheduler) adoptLiveSidecar(r *domain.Run, sc sidecar) *supervised {
	if r == nil || r.Status.Terminal() || sc.ContainerID == "" {
		return nil
	}
	if sc.RunID != "" && sc.RunID != string(r.ID) {
		return nil
	}
	sc.Retained = false
	sc.RetainedUntil = nil
	sc.DestroyPending = false
	sc.CleanupError = ""
	mode := sc.Mode
	if mode == "" {
		mode = r.Mode
	}
	sc.Mode = mode
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[r.ID]; entry != nil {
		return entry
	}
	if s.pending[r.ID] != nil {
		return nil
	}
	entry := s.entryFromSidecar(r, sc)
	entry.retained = false
	entry.retainedUntil = nil
	entry.destroyPending = false
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: clear stale retained sidecar during close recovery", "run", r.ID, "error", err)
	}
	return entry
}

// startRetainedWaitAfterDestroyFailure adds a Wait owner only when the
// retained container is still alive. startSupervision supplies the
// single-owner check when another recovery path already won the race.
func (s *Scheduler) startRetainedWaitAfterDestroyFailure(ctx context.Context, entry *supervised) {
	if entry == nil || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	eligible := s.runs[entry.runID] == entry && entry.retained && !entry.waitStarted
	s.mu.Unlock()
	if !eligible {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	_, err := s.cfg.Runtime.Wait(probeCtx, entry.containerID)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) {
		s.startSupervision(entry)
	}
}

// markRetainedDestroyDueLocked keeps failed destroy ownership eligible for
// the next bounded sweep. The sidecar remains the durable ownership record.
func (s *Scheduler) markRetainedDestroyDueLocked(entry *supervised) {
	if entry == nil || s.runs[entry.runID] != entry || !entry.retained {
		return
	}
	now := time.Now().UTC()
	entry.destroyPending = true
	if entry.retainedUntil == nil || now.Before(*entry.retainedUntil) {
		entry.retainedUntil = &now
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist retained destroy retry", "run", entry.runID, "error", err)
	}
	s.publishRetentionLocked(entry.runID)
}

// clampRetainedDeadlineLocked migrates terminal retention to the current
// policy using the durable completion time, never the restart time. The
// caller holds s.mu and has just re-read the row and sidecar, so Relaunch
// cannot publish an active owner between the check and this durable write.
//
// Seed the previous metadata even when no migration is necessary, so a cleanup
// after recovery can publish its clear without inventing another completion.
func (s *Scheduler) clampRetainedDeadlineLocked(r *domain.Run, sc *sidecar) error {
	if r != nil {
		s.rememberRetentionLocked(r)
	}
	if r == nil || !r.Status.Terminal() || r.FinishedAt == nil || r.FinishedAt.IsZero() ||
		sc.RunID != string(r.ID) || sc.RetainedUntil == nil || s.cfg.RunContainerTTL < 0 ||
		(sc.RelaunchedAt != nil && !sc.RelaunchedAt.Before(*r.FinishedAt)) {
		return nil
	}
	deadline := r.FinishedAt.Add(s.cfg.RunContainerTTL)
	if !deadline.Before(*sc.RetainedUntil) {
		return nil
	}
	sc.RetainedUntil = &deadline
	if err := s.persistRetainedSidecar(*sc); err != nil {
		return fmt.Errorf("scheduler: persist migrated retention: %w", err)
	}
	s.publishRetentionLocked(r.ID)
	return nil
}

// recoverRuns resumes supervision where the container still runs and
// otherwise marks the run interrupted. Terminal rows never regain
// supervision. Runs recover concurrently, so one slow reconnect does not
// hold up the others.
func (s *Scheduler) recoverRuns(ctx context.Context) error {
	if err := s.copyAgentCosts(ctx); err != nil {
		return err
	}
	active, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: recovery: %w", err)
	}
	// Before anything is published about a spare the last server left.
	if hider, hides := s.cfg.Bus.(runHider); hides {
		for _, r := range active {
			if r.Spare {
				hider.Hide(r.ID)
			}
		}
	}
	active = slices.DeleteFunc(active, elsewhere)
	if len(active) > 0 {
		slog.Info("scheduler: recovery: reconnecting sessions", "sessions", len(active), "at_once", runRecoveryConcurrency)
	}
	began := time.Now()
	var (
		wg        sync.WaitGroup
		recovered atomic.Int64
	)
	slots := make(chan struct{}, runRecoveryConcurrency)
	for _, r := range active {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			_, alreadySupervised := s.runs[r.ID]
			s.mu.Unlock()
			if alreadySupervised {
				return
			}
			slog.Info("scheduler: recovery: session started", "run", r.ID)
			start := time.Now()
			if sc, err := s.readSidecar(r.ID); err == nil && sc.AsleepSince == nil && !s.sleepFrozen(ctx, r, sc) {
				defer s.needGuest(runtime.ID(sc.ContainerID))()
			}
			switch r.Status {
			case domain.RunQueued, domain.RunProvisioning:
				s.recoverUnstarted(ctx, r)
			case domain.RunRunning, domain.RunNeedsAttention:
				s.recoverSupervised(ctx, r)
			}
			slog.Info("scheduler: recovery: session done", "run", r.ID, "took", time.Since(start).Round(time.Millisecond))
			recovered.Add(1)
		})
	}
	wg.Wait()
	if len(active) > 0 {
		slog.Info("scheduler: recovery: sessions done", "sessions", recovered.Load(), "took", time.Since(began).Round(time.Millisecond))
	}
	// The new process can try a wake again only now.
	s.mu.Lock()
	grace := time.Now().UTC().Add(restartWakeGrace - owedWakeAfter)
	for _, entry := range s.runs {
		if !entry.parkedSince.IsZero() && entry.parkedSince.Before(grace) {
			entry.parkedSince = grace
		}
	}
	s.mu.Unlock()
	s.refreshActivities(ctx)
	s.cleanupTerminalSidecars(ctx)
	s.cleanupTerminalCreationKeyContainers(ctx)
	// The sidecars that survived reconciliation are the live references to
	// staged bridge binaries; anything they no longer name is a build no
	// container holds.
	s.collectStagedBridges()
	return nil
}

// agentCostsCopied names the file in the state directory that says its
// session records no longer hold a cost an older server kept there.
const agentCostsCopied = "agent-costs-copied"

// copyAgentCosts moves the cost an older server kept in a session's record
// to the session's row where the row has none, before anything writes the
// record again without it. At the first start every record is that
// server's, and one with no cost is a session it had charged nothing. A
// later start copies no zero: a record this server wrote has no cost,
// which must not read as a charged zero.
func (s *Scheduler) copyAgentCosts(ctx context.Context) error {
	marker := filepath.Join(s.cfg.StateDir, agentCostsCopied)
	_, err := os.Stat(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("scheduler: recovery: %w", err)
	}
	copied := err == nil
	files, err := os.ReadDir(s.cfg.StateDir)
	if err != nil {
		return fmt.Errorf("scheduler: recovery: list session records: %w", err)
	}
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		run := domain.RunID(strings.TrimSuffix(f.Name(), ".json"))
		sc, err := s.readSidecar(run)
		if err != nil || copied && sc.AgentCost <= 0 {
			continue
		}
		_, known, err := s.cfg.Store.RunAgentCost(ctx, run)
		if err == nil && !known {
			err = s.cfg.Store.SetRunAgentCost(ctx, run, sc.AgentCost)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("scheduler: recovery: copy the charged cost of %s: %w", run, err)
		}
	}
	if copied {
		return nil
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return fmt.Errorf("scheduler: recovery: %w", err)
	}
	return nil
}

// cleanupTerminalSidecars reconciles terminal sidecars. Unexpired retained
// closes keep exact-container ownership; other sidecars
// are destroyed idempotently. Failed destruction never releases ownership.
// A pass that read every sidecar and left no container unowned marks the
// retained containers listed, which removing a login waits for.
func (s *Scheduler) cleanupTerminalSidecars(ctx context.Context) {
	entries, err := os.ReadDir(s.cfg.StateDir)
	if err != nil {
		slog.Warn("scheduler: list sidecars during recovery", "error", err)
		return
	}
	complete, unread := true, ""
	incomplete := func(run domain.RunID, err error) {
		if complete {
			unread = s.sidecarPath(run) + ": " + err.Error()
		}
		complete = false
	}
	defer func() {
		switch {
		case ctx.Err() != nil:
		case complete:
			s.retainedListed.Store(true)
		default:
			s.retainedUnread.Store(unread)
		}
	}()
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		run := domain.RunID(strings.TrimSuffix(entry.Name(), ".json"))
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				sc, serr := s.readSidecar(run)
				if serr != nil {
					incomplete(run, serr)
					slog.Warn("scheduler: read orphan sidecar during recovery", "path", s.sidecarPath(run), "error", serr)
				} else if derr := s.cleanupLeftoverContainer(ctx, runtime.ID(sc.ContainerID), run); derr != nil {
					incomplete(run, derr)
					slog.Warn("scheduler: retain orphan sidecar after destroy failure", "run", run, "error", derr)
				}
				continue
			}
			incomplete(run, err)
			slog.Warn("scheduler: load sidecar run during recovery", "run", run, "error", err)
			continue
		}
		if !r.Status.Terminal() || elsewhere(r) {
			continue
		}
		// Hold the same ownership lock as Relaunch through the durable clamp.
		// A reopened or already-adopted owner must not be migrated by a stale
		// directory-listing snapshot.
		s.mu.Lock()
		if s.runs[run] != nil || s.pending[run] != nil {
			s.mu.Unlock()
			continue
		}
		fresh, ferr := s.cfg.Store.GetRun(ctx, run)
		if ferr != nil || !fresh.Status.Terminal() {
			s.mu.Unlock()
			if ferr != nil {
				incomplete(run, ferr)
				slog.Warn("scheduler: reload terminal sidecar run", "run", run, "error", ferr)
			}
			continue
		}
		sc, err := s.readSidecar(run)
		if err == nil && sc.RunID != string(run) {
			err = errors.New("scheduler: terminal sidecar ownership mismatch")
		}
		if err != nil {
			incomplete(run, err)
		} else {
			err = s.clampRetainedDeadlineLocked(fresh, &sc)
			if err != nil {
				if owner := s.adoptRetainedOwnerLocked(fresh, sc); owner != nil {
					s.recordCleanupErrorLocked(owner, cleanupStateError)
				}
			}
		}
		s.mu.Unlock()
		if err != nil {
			slog.Warn("scheduler: reconcile terminal retention", "run", run, "error", err)
			continue
		}
		r = fresh
		if sc.DestroyPending {
			// A pending marker, including one with an empty container ID,
			// is an ownership record in its own right. Resolve its
			// creation key before any row or checkout cleanup.
			s.recoverDestroyMetadata(ctx, runtime.ID(sc.ContainerID), &sc)
			owner, admitted := s.admitDestroyPendingOwner(ctx, r, sc, runtime.ID(sc.ContainerID))
			if admitted {
				if derr := s.retryDestroyPendingLocked(ctx, owner); derr != nil {
					slog.Warn("scheduler: retry pending terminal destroy", "run", run, "error", derr)
				}
				owner.lifecycleMu.Unlock()
			}
			continue
		}
		mode := sc.Mode
		if mode == "" {
			mode = r.Mode
		}
		retained := sc.Retained || sc.RetainedUntil != nil
		if !retained || !retentionValid(mode, r.Status, r.Reason) {
			// An invalid marker's container may still be live: keep ownership
			// until the sweep confirms Destroy.
			if derr := s.cleanupLeftoverContainer(ctx, runtime.ID(sc.ContainerID), run); derr != nil {
				s.mu.Lock()
				// Capture failure may have added evidence ownership and a
				// diagnostic after our original snapshot.
				current, readErr := s.readSidecar(run)
				var owner *supervised
				if readErr == nil && current.RunID == string(run) {
					owner = s.adoptDestroyOwnerLocked(r, current)
				}
				s.mu.Unlock()
				if owner != nil {
					s.startRetainedWaitAfterDestroyFailure(ctx, owner)
				}
				slog.Warn("scheduler: retain invalid terminal sidecar", "run", run, "error", derr)
			}
			continue
		}
		sc.Mode = mode
		sc.Retained = true
		expireRetained := func(reason string) {
			if sc.ContainerID == "" {
				if err := s.cleanupLeftoverContainer(ctx, "", run); err != nil {
					slog.Warn("scheduler: retain pending evidence without container", "run", run, "error", err)
					return
				}
				s.markRetainedReason(ctx, r, retainedExpiredReason)
				return
			}
			owner := s.installRetainedDestroyOwner(ctx, r, sc)
			if owner == nil {
				return
			}
			if derr := s.expireRetained(ctx, owner); derr != nil {
				slog.Warn("scheduler: "+reason, "run", run, "error", derr)
			}
		}
		if sc.RetainedUntil == nil {
			expireRetained("retain undated sidecar after destroy failure")
			continue
		}
		if s.cfg.RunContainerTTL < 0 {
			expireRetained("retain negative-TTL sidecar after destroy failure")
			continue
		}
		if !time.Now().UTC().Before(*sc.RetainedUntil) {
			expireRetained("retain expired sidecar after destroy failure")
			continue
		}
		// A sleep's stopped container has exited: only its absence counts.
		if sc.AsleepSince != nil {
			info, ierr := s.cfg.Runtime.Inspect(ctx, runtime.ID(sc.ContainerID))
			if !errors.Is(ierr, runtime.ErrNotFound) {
				// An owner a Relaunch installed meanwhile counts: one that
				// failed leaves the container frozen.
				s.mu.Lock()
				owner := s.runs[run]
				if owner == nil {
					owner = s.adoptRetainedOwnerLocked(r, sc)
				}
				s.mu.Unlock()
				// A server that stopped mid-sleep left the container frozen.
				if owner != nil && ierr == nil && !info.Exited {
					s.stopRecoveredAsleep(ctx, owner)
				}
				continue
			}
		}
		probeCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		_, waitErr := s.cfg.Runtime.Wait(probeCtx, runtime.ID(sc.ContainerID))
		cancel()
		switch {
		case errors.Is(waitErr, runtime.ErrNotFound), waitErr == nil:
			if derr := s.cleanupLeftoverContainer(ctx, runtime.ID(sc.ContainerID), run); derr != nil {
				owner := s.installRetainedDestroyOwner(ctx, r, sc)
				if owner != nil {
					slog.Warn("scheduler: retain unavailable sidecar after destroy failure", "run", run, "error", derr)
				} else {
					slog.Warn("scheduler: discard unavailable sidecar after destroy failure", "run", run, "error", derr)
				}
				continue
			}
			s.markRetainedReason(ctx, r, retainedUnavailableReason)
		case ctx.Err() != nil:
			return
		default:
			// Only NotFound proves the container exited; anything else is
			// inconclusive.
			s.mu.Lock()
			if s.runs[run] != nil {
				s.mu.Unlock()
				continue
			}
			fresh, ferr := s.cfg.Store.GetRun(ctx, run)
			if ferr != nil {
				s.mu.Unlock()
				incomplete(run, ferr)
				slog.Warn("scheduler: reload retained run after probe", "run", run, "error", ferr)
				continue
			}
			if !fresh.Status.Terminal() || !retentionValid(mode, fresh.Status, fresh.Reason) {
				s.mu.Unlock()
				continue
			}
			entry := s.adoptRetainedOwnerLocked(fresh, sc)

			s.mu.Unlock()
			if entry != nil {
				if waitErr != nil {
					s.startSupervision(entry)
				}
				if sc.EvidencePending {
					entry.lifecycleMu.Lock()
					if err := s.settleRetainedCompletion(ctx, entry); err != nil {
						slog.Warn("scheduler: recover retained completion", "run", run, "error", err)
					}
					entry.lifecycleMu.Unlock()
				}
			}
		}
	}
}

// cleanupTerminalCreationKeyContainers closes the crash window where a
// terminal row survived but its sidecar write did not. The runtime creation
// key is the durable fallback that lets boot recover and retain ownership.
func (s *Scheduler) cleanupTerminalCreationKeyContainers(ctx context.Context) {
	workspaces, err := s.cfg.Store.ListWorkspaces(ctx)
	if err != nil {
		slog.Warn("scheduler: list workspaces for terminal cleanup", "error", err)
		return
	}
	for _, workspace := range workspaces {
		runs, err := s.cfg.Store.ListRunsByWorkspace(ctx, workspace.ID)
		if err != nil {
			slog.Warn("scheduler: list runs for terminal cleanup", "workspace", workspace.ID, "error", err)
			continue
		}
		for _, r := range runs {
			if !r.Status.Terminal() || elsewhere(r) {
				continue
			}
			if _, err := os.Stat(s.sidecarPath(r.ID)); err == nil || !os.IsNotExist(err) {
				continue
			}
			cid, ferr := s.cfg.Runtime.FindByCreationKey(ctx, string(r.ID))
			if ferr != nil && !errors.Is(ferr, runtime.ErrNotFound) {
				if r.Worktree == "" {
					// A container never exists before the checkout is
					// recorded, and the sweep clears that record only after
					// capturing evidence and removing the checkout. Deferring
					// cleanup here would demand evidence from a checkout that
					// is already gone, on every sweep, and reserve the
					// member's environment home while it retried.
					slog.Warn("scheduler: skip creation-key lookup for a reclaimed checkout", "run", r.ID, "error", ferr)
					continue
				}
				sc := sidecar{
					RunID: string(r.ID), WorkspaceID: string(r.WorkspaceID),
					DestroyPending: true, RunUser: unknownRecoveryRunUser,
					CleanupError: cleanupLookupError,
				}
				owner, admitted := s.admitDestroyPendingOwner(ctx, r, sc, "")
				if admitted {
					slog.Warn("scheduler: defer terminal creation-key cleanup", "run", r.ID, "error", ferr)
					owner.lifecycleMu.Unlock()
				}
				continue
			}
			if ferr != nil {
				continue
			}
			sc := sidecar{RunID: string(r.ID), ContainerID: string(cid), WorkspaceID: string(r.WorkspaceID)}
			s.recoverDestroyMetadata(ctx, cid, &sc)
			owner, admitted := s.admitDestroyPendingOwner(ctx, r, sc, cid)
			if !admitted {
				continue
			}
			identity := r.LastCommit
			if identity == "" {
				identity = "none"
			}
			if err := s.persistEvidenceIdentity(r.ID, identity); err != nil {
				s.recordCleanupError(owner, cleanupStateError)
				slog.Warn("scheduler: persist terminal recovery identity", "run", r.ID, "error", err)
				owner.lifecycleMu.Unlock()
				continue
			}
			if captureErr := s.captureFinishEvidence(ctx, r.ID, r.Status, identity); captureErr != nil {
				logEvidenceFailure(r.ID, captureErr)
				s.persistEvidencePending(r.ID, identity, captureErr)
				owner.lifecycleMu.Unlock()
				continue
			}
			if err := s.destroyDevelopmentContainer(ctx, r.ID, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
				s.recordCleanupError(owner, cleanupRuntimeError)
				slog.Warn("scheduler: destroy terminal creation-key container", "run", r.ID, "error", err)
				owner.lifecycleMu.Unlock()
				continue
			}
			if err := s.finishDestroyPending(ctx, owner); err != nil {
				slog.Warn("scheduler: finish terminal creation-key cleanup", "run", r.ID, "error", err)
			}
			owner.lifecycleMu.Unlock()
		}
	}
}

func (s *Scheduler) markRetainedReason(ctx context.Context, r *domain.Run, reason string) {
	released, ok := releasedReason(r.Status, r.Reason, reason)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.relabelLocked(ctx, r.ID, r.WorkspaceID, r.Status, released, ""); err != nil {
		slog.Warn("scheduler: update retained close reason", "run", r.ID, "error", err)
	}
}

const unknownRecoveryRunUser = "<unknown>"

func normalizeRecoveryRunUser(user string) string {
	if user == "" || user == "0" || user == "0:0" {
		return ""
	}
	return user
}

func (s *Scheduler) recoverDestroyMetadata(ctx context.Context, cid runtime.ID, sc *sidecar) {
	if sc == nil || (sc.RunUser != "" && sc.RunUser != unknownRecoveryRunUser) {
		return
	}
	info, err := s.runContainerInfo(ctx, domain.RunID(sc.RunID), cid)
	if err != nil {
		// A container with unknown identity may still mount a member home.
		// Reserve a conservative sentinel until destruction is confirmed.
		sc.RunUser = unknownRecoveryRunUser
		return
	}
	sc.RunUser = normalizeRecoveryRunUser(info.User)
	if sc.Home == "" {
		sc.Home = containerHome(info.Env)
	}
}

// runContainerInfo inspects the run's container, found by its creation key
// when cid is empty. A container that is gone returns an empty info and no
// error: it mounts no home.
func (s *Scheduler) runContainerInfo(ctx context.Context, run domain.RunID, cid runtime.ID) (runtime.ContainerInfo, error) {
	if cid == "" {
		found, err := s.cfg.Runtime.FindByCreationKey(ctx, string(run))
		if errors.Is(err, runtime.ErrNotFound) {
			return runtime.ContainerInfo{}, nil
		}
		if err != nil {
			return runtime.ContainerInfo{}, err
		}
		cid = found
	}
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if errors.Is(err, runtime.ErrNotFound) {
		return runtime.ContainerInfo{}, nil
	}
	return info, err
}

// admitDestroyPendingOwner reports false when an existing owner or a changed
// row means cleanup belongs to someone else.
func (s *Scheduler) admitDestroyPendingOwner(ctx context.Context, r *domain.Run, sc sidecar, cid runtime.ID) (*supervised, bool) {
	if r == nil {
		return nil, false
	}

	s.mu.Lock()
	if existing := s.runs[r.ID]; existing != nil || s.pending[r.ID] != nil {
		s.mu.Unlock()
		return nil, false
	}
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		s.mu.Unlock()
		slog.Warn("scheduler: reload run before destroy retry", "run", r.ID, "error", err)
		return nil, false
	}
	current, err := s.readSidecar(r.ID)
	if err != nil {
		if !os.IsNotExist(err) {
			s.mu.Unlock()
			slog.Warn("scheduler: reload sidecar before destroy retry", "run", r.ID, "error", err)
			return nil, false
		}
		current = sc
		// Without a sidecar nothing says whether the container mounts the
		// account owner's login, so a narrowed shared run holds it until the
		// container is gone. That never blocks the owner's own containers.
		if fresh.HomeMemberID != "" && fresh.AccountMember() != fresh.HomeMember() {
			current.LoginMember, current.LoginID = string(fresh.AccountMember()), fresh.AccountLogin
		}
	}
	if current.RunUser == "" || current.RunUser == unknownRecoveryRunUser {
		current.RunUser = sc.RunUser
	}
	if current.Home == "" {
		current.Home = sc.Home
	}
	if sc.DestroyPending {
		current.DestroyPending = true
	}
	if sc.CleanupError != "" {
		current.CleanupError = publicCleanupError(sc.CleanupError)
	}
	if current.ContainerID != "" && runtime.ID(current.ContainerID) != cid {
		s.mu.Unlock()
		return nil, false
	}
	current.RunID = string(r.ID)
	current.ContainerID = string(cid)
	if current.WorkspaceID == "" {
		current.WorkspaceID = string(fresh.WorkspaceID)
	}
	if fresh.Status.Terminal() {
		owner := s.adoptDestroyOwnerLocked(fresh, current)
		if owner == nil {
			s.mu.Unlock()
			return nil, false
		}
		owner.lifecycleMu.Lock()
		s.mu.Unlock()
		return owner, true
	}
	current.Retained = false
	current.RetainedUntil = nil
	current.DestroyPending = true
	entry := s.entryFromSidecar(fresh, current)
	entry.containerID = cid
	entry.retained = false
	entry.retainedUntil = nil
	entry.destroyPending = true
	entry.lifecycleMu.Lock()
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist destroy-pending owner", "run", r.ID, "error", werr)
	}
	s.mu.Unlock()
	return entry, true
}

// finishDestroyPending terminalizes an active recovery row only after the
// runtime confirms destruction, then drops every durable and in-memory owner.
// The caller must hold entry.lifecycleMu.
func (s *Scheduler) finishDestroyPending(ctx context.Context, entry *supervised) error {
	if entry == nil {
		return nil
	}
	// The caller has confirmed evidence and runtime cleanup. Keep this owner
	// installed until its release activity is durable in the cache pool.
	s.touchRunCache(entry.memberID)
	s.mu.Lock()
	if s.runs[entry.runID] != entry || !entry.destroyPending {
		s.mu.Unlock()
		return nil
	}
	fresh, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		s.recordCleanupErrorLocked(entry, cleanupLookupError)
		s.mu.Unlock()
		return err
	}
	if fresh.Status.Terminal() {
		expiry := retainedExpiredReason
		if entry.reclaimed {
			expiry = retainedReclaimedReason
		}
		if released, ok := releasedReason(fresh.Status, fresh.Reason, expiry); entry.retained && ok {
			if err := s.relabelLocked(ctx, entry.runID, fresh.WorkspaceID, fresh.Status, released, ""); err != nil {
				s.recordCleanupErrorLocked(entry, cleanupStateError)
				s.mu.Unlock()
				return err
			}
		}
	} else {
		reason := "server restarted"
		if entry.exitObserved {
			reason = fmt.Sprintf("server restarted: container exited %d", entry.exitCode)
		}
		reason = s.interruptedReasonLocked(entry.runID, reason)
		if err := s.transitionLocked(ctx, entry.runID, fresh.WorkspaceID, fresh.Status,
			domain.RunInterrupted, reason, ""); err != nil {
			s.recordCleanupErrorLocked(entry, cleanupStateError)
			s.mu.Unlock()
			return err
		}
	}
	entry.destroyPending = false
	entry.retained = false
	entry.retainedUntil = nil
	entry.evidencePending = false
	entry.cleanupError = ""
	if entry.userReservation != nil {
		delete(s.credentialUsers, entry.userReservation)
		entry.userReservation = nil
	}
	delete(s.evidenceUnavailable, entry.runID)
	s.closeDone(entry)
	delete(s.runs, entry.runID)
	s.mu.Unlock()
	s.removeSidecar(entry.runID)
	s.publishRetention(entry.runID)
	return nil
}
func (s *Scheduler) preserveRecoveryWork(ctx context.Context, run domain.RunID, task string) error {
	ctx, release, err := s.holdRun(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: load run before recovery snapshot", "run", run, "error", err)
		return err
	}
	if r.Status.Terminal() {
		// Terminal cleanup retries keep the original outcome and capture key.
		// Recommitting a finished checkout as interrupted would create a
		// different packet instead of completing its required evidence.
		return s.preserveRecoveryEvidence(ctx, r)
	}
	var committed, published string
	if r.Worktree != "" && !r.Spare {
		res := s.commitAndPublish(ctx, run, "wip: "+taskLine(task))
		committed, published = res.committed, res.published
	}
	// PublishRunBranch returns the authoritative bare-branch tip. If that
	// boundary failed, the local commit is the strongest durable identity;
	// only then fall back to the row/sidecar value from before recovery.
	identity := evidenceCommitIdentity(published, committed, -1)
	if published == "" && committed == "" {
		identity = r.LastCommit
		if sc, sidecarErr := s.readSidecar(run); sidecarErr == nil && sc.EvidenceIdentity != "" {
			identity = sc.EvidenceIdentity
		}
		if identity == "" {
			identity = "exit--1"
		}
	}
	if published != "" || committed != "" {
		if err := s.recordCommit(ctx, run, identity, time.Now().UTC()); err != nil {
			slog.Warn("scheduler: persist recovery commit identity", "run", run, "error", err)
		}
	}
	if err := s.persistEvidenceIdentity(run, identity); err != nil {
		return err
	}
	return s.captureRecovery(ctx, run, domain.RunInterrupted, identity)
}

// captureRecovery captures run's final state before a recovery path removes
// its sandbox, through captureRetained's bounded tries while run has an
// owner.
func (s *Scheduler) captureRecovery(ctx context.Context, run domain.RunID, outcome domain.RunStatus, identity string) error {
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	var err error
	if entry != nil {
		err = s.captureRetained(ctx, entry, outcome, identity)
	} else {
		err = s.captureFinishEvidence(ctx, run, outcome, identity)
		logEvidenceFailure(run, err)
	}
	if err != nil {
		s.persistEvidencePending(run, identity, err)
	}
	return err
}

// recoverUnstarted destroys any container before interrupting, or a live
// agent would keep mutating the checkout. A crash between Runtime.Create and
// the sidecar write is reconciled through the container's creation key.
func (s *Scheduler) recoverUnstarted(ctx context.Context, r *domain.Run) {
	var (
		cid       runtime.ID
		sc        sidecar
		lookupErr error
	)
	if loaded, err := s.readSidecar(r.ID); err == nil && loaded.ContainerID != "" {
		sc = loaded
		cid = runtime.ID(loaded.ContainerID)
	} else {
		var found runtime.ID
		found, lookupErr = s.cfg.Runtime.FindByCreationKey(ctx, string(r.ID))
		if lookupErr == nil {
			cid = found
			sc = sidecar{RunID: string(r.ID), ContainerID: string(cid), WorkspaceID: string(r.WorkspaceID)}
		} else if !errors.Is(lookupErr, runtime.ErrNotFound) {
			slog.Warn("scheduler: creation-key lookup during recovery", "run", r.ID, "error", lookupErr)
		}
	}
	var owner *supervised
	if cid != "" {
		s.recoverDestroyMetadata(ctx, cid, &sc)
		var admitted bool
		owner, admitted = s.admitDestroyPendingOwner(ctx, r, sc, cid)
		if !admitted {
			return
		}
		defer owner.lifecycleMu.Unlock()
	} else if lookupErr != nil && !errors.Is(lookupErr, runtime.ErrNotFound) {
		sc = sidecar{
			RunID: string(r.ID), WorkspaceID: string(r.WorkspaceID),
			DestroyPending: true, RunUser: unknownRecoveryRunUser,
			CleanupError: cleanupLookupError,
		}
		var admitted bool
		owner, admitted = s.admitDestroyPendingOwner(ctx, r, sc, "")
		if !admitted {
			return
		}
		// Keep the synthetic owner until the bounded sweep can retry the
		// creation-key lookup. No runtime destruction is confirmed yet.
		defer owner.lifecycleMu.Unlock()
		return
	}
	if preserveErr := s.preserveRecoveryWork(ctx, r.ID, r.Task); preserveErr != nil {
		slog.Warn("scheduler: preserve recovery evidence", "run", r.ID, "error", preserveErr)
		return
	}
	if owner != nil {
		if derr := s.destroyDevelopmentContainer(ctx, r.ID, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
			s.recordCleanupError(owner, cleanupRuntimeError)
			slog.Warn("scheduler: destroy orphaned container during recovery", "run", r.ID, "error", derr)
			return
		}
	}
	if owner != nil {
		if err := s.finishDestroyPending(ctx, owner); err != nil {
			slog.Warn("scheduler: finish orphaned container cleanup", "run", r.ID, "error", err)
		}
		return
	}
	s.interrupt(ctx, r)
}

// interrupt re-reads the status under s.mu so a kill that raced recovery is
// never overwritten.
// interruptedReasonLocked adds a recorded cleanup note to the reason an
// active run is interrupted with. The caller holds s.mu and clears the note
// once that reason is written.
func (s *Scheduler) interruptedReasonLocked(run domain.RunID, reason string) string {
	return withCleanupNote(reason, s.evidenceUnavailable[run])
}

func (s *Scheduler) interrupt(ctx context.Context, r *domain.Run) {
	s.mu.Lock()
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err == nil {
		if fresh.Status.Terminal() || s.runs[r.ID] != nil {
			s.mu.Unlock()
			return
		}
		err = s.transitionLocked(ctx, r.ID, r.WorkspaceID, fresh.Status, domain.RunInterrupted, s.interruptedReasonLocked(r.ID, "server restarted"), "")
		if err == nil {
			delete(s.evidenceUnavailable, r.ID)
		}
	}
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: mark run interrupted", "run", r.ID, "error", err)
		return
	}
	if err := s.MarkDevelopmentContainerEnded(ctx, r.ID); err != nil {
		slog.Warn("scheduler: fence interrupted development sessions", "run", r.ID, "error", err)
		return
	}
	if err := s.StopDevelopmentRun(ctx, r.ID); err != nil {
		slog.Warn("scheduler: clean interrupted development resources", "run", r.ID, "error", err)
		return
	}
	s.removeSidecar(r.ID)
}
func (s *Scheduler) recoverSupervised(ctx context.Context, r *domain.Run) {
	if r.Status.Terminal() {
		if sc, err := s.readSidecar(r.ID); err == nil {
			if cleanupErr := s.cleanupLeftoverContainer(ctx, runtime.ID(sc.ContainerID), r.ID); cleanupErr != nil {
				slog.Warn("scheduler: cleanup terminal run container during recovery", "run", r.ID, "error", cleanupErr)
			}
		}
		return
	}
	sc, err := s.readSidecar(r.ID)
	if err != nil {
		s.interrupt(ctx, r)
		return
	}
	// A destroy-pending owner is already on the cleanup path. It must not
	// be probed or attached as though the active container were resumable.
	if sc.DestroyPending {
		if entry, admitted := s.admitDestroyPendingOwner(ctx, r, sc, runtime.ID(sc.ContainerID)); admitted {
			entry.lifecycleMu.Unlock()
			s.retryDestroyPending(ctx, entry)
		}
		return
	}
	// A sidecar without a container, a failed account move's or a launch's
	// that never recorded one, names nothing to wait on: any container is
	// destroyed and the run interrupted.
	if sc.ContainerID == "" {
		s.recoverUnstarted(ctx, r)
		return
	}
	// A move to another account the previous process did not finish. With
	// the move's own container, the run is on the new account and an
	// Enhanced session gets the continuation it is owed. With the old container on a row already
	// moved, the container mounts a login the run no longer records, so it
	// is destroyed and the run interrupted. Otherwise the move never
	// recorded the account and the run carries on where it was.
	if swap := sc.AccountSwap; swap != nil {
		switch {
		case sc.ContainerID == swap.Container && swap.Sending:
			// The agent may be working on the continuation; sending it again
			// would repeat it, so the session only says it may be missing.
			// The driver takes the conversation up and drops the marker.
			s.acp.switchNotice(r.ID, "warning", "The continuation prompt may not have been delivered",
				"The session moved to "+s.accountLabel(ctx, swap.to(), r.Harness)+"; the continuation prompt may not have been delivered.")
		case sc.ContainerID == swap.Container:
			if swap.Continuation == "" {
				s.dropAccountSwap(r.ID, &sc)
			}
		case r.Account() == swap.to():
			s.didNotSurvive(ctx, r, runtime.ID(sc.ContainerID))
			return
		default:
			s.dropAccountSwap(r.ID, &sc)
		}
	}
	// The active row wins over a stale retained marker. An armed marker on an
	// active row is never a reopened run's: Relaunch clears the arm first.
	if sc.Retained || sc.RetainedUntil != nil {
		sc.Retained = false
		sc.RetainedUntil = nil
		sc.DestroyPending = false
		sc.CleanupError = ""
	}
	cid := runtime.ID(sc.ContainerID)
	if sc.ExitObserved {
		s.finishRecoveredExit(ctx, r, sc)
		return
	}
	// A kill recorded while asleep finishes below, on the stopped container's exit.
	if sc.AsleepSince != nil && !sc.KillRequested && s.recoverAsleep(ctx, r, sc) {
		return
	}
	// The exit watcher started by supervision waits for the container to stop
	// running, so an exit after this inspect is still seen.
	info, inspectErr := s.cfg.Runtime.Inspect(ctx, cid)
	switch {
	case inspectErr == nil && info.Exited:
		sc.ExitObserved = true
		sc.ExitCode = info.ExitCode
		if werr := s.writeSidecar(sc); werr != nil {
			slog.Warn("scheduler: persist exit_observed during recovery", "run", r.ID, "error", werr)
		}
		s.finishRecoveredExit(ctx, r, sc)
		return
	case errors.Is(inspectErr, runtime.ErrNotFound):
		s.didNotSurvive(ctx, r, cid)
		return
	case inspectErr == nil:
		if s.leaveSpareHalted(ctx, r, sc, cid) {
			return
		}
		// Any other spare the last server left halted runs again, to be
		// removed as one that ran.
		if vms, halts := s.cfg.Runtime.(runtime.HaltRuntime); halts && r.Spare && vms.Halted(ctx, cid) {
			if err := vms.Unhalt(ctx, cid); err != nil {
				slog.Warn("scheduler: recovery: run a halted spare session again", "run", r.ID, "error", err)
			}
		}
		s.attachAndSupervise(ctx, r, sc, cid)
		return
	case ctx.Err() != nil:
		return
	default:
		// A daemon error is not evidence of exit: own the container without
		// attaching and let the Wait owner retry.
		entry := s.adoptLiveSidecar(r, sc)
		if entry != nil {
			s.startSupervision(entry)
			s.resumeUsageMove(entry)
		}
	}
}

// finishRecoveredExit settles an exit no earlier server finalized. A code
// above 128 is a signal's, or the 255 Docker records for a container it lost
// in a host crash. Unless a kill, a report or a usage limit explains it, the
// host or the runtime stopped the run, which did not survive the restart.
// entryFromSidecar decides whether a report still counts: it drops the one
// an older server armed on an interactive run.
func (s *Scheduler) finishRecoveredExit(ctx context.Context, r *domain.Run, sc sidecar) {
	if sc.ExitCode > 128 && !sc.KillRequested && sc.UsageLimit == "" && s.entryFromSidecar(r, sc).reported == "" {
		s.didNotSurvive(ctx, r, runtime.ID(sc.ContainerID))
		return
	}
	s.finalizeObservedExit(ctx, r, sc)
}

func (s *Scheduler) finalizeObservedExit(ctx context.Context, r *domain.Run, sc sidecar) {
	entry := s.entryFromSidecar(r, sc)
	// Lock order: lifecycleMu before Scheduler.mu. Claim finalizing before
	// releasing either, then finalize with both released.
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	if s.runs[r.ID] != nil {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return
	}
	// Register under s.mu so a concurrent Kill cannot be overwritten by the
	// observed clean exit.
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		slog.Warn("scheduler: reload observed-exit run", "run", r.ID, "error", err)
		return
	}
	if fresh.Status.Terminal() {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		if derr := s.cleanupLeftoverContainer(context.Background(), entry.containerID, r.ID); derr != nil {
			slog.Warn("scheduler: retain observed-exit sidecar after destroy failure", "run", r.ID, "error", derr)
		}
		return
	}
	entry.status = fresh.Status
	s.runs[r.ID] = entry
	if s.runs[r.ID] != entry || entry.retained || entry.finalizing {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return
	}
	entry.finalizing = true
	moving := entry.usageLimit != "" && sc.ExitCode != 0
	if moving {
		// As goMove: Close cancels superCtx under s.mu before it waits.
		if s.superCtx.Err() != nil {
			s.mu.Unlock()
			entry.lifecycleMu.Unlock()
			return
		}
		s.wg.Add(1)
	}
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	if !moving {
		s.finalize(entry, sc.ExitCode)
		return
	}
	// A move to another account can take minutes; the other runs' recovery
	// does not wait for it. It starts once recovery has reconciled the run's
	// development resources against the old container, so the move's
	// reopenDevelopment is the last word on the new one.
	go func() {
		defer s.wg.Done()
		select {
		case <-s.recoveryReady:
			s.finalize(entry, sc.ExitCode)
		case <-s.superCtx.Done():
		}
	}()
}

func (s *Scheduler) preserveRecoveryEvidence(ctx context.Context, run *domain.Run) error {
	identity := run.LastCommit
	sc, err := s.readSidecar(run.ID)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("scheduler: read recovery evidence ownership: %w", err)
	}
	if err == nil {
		if sc.RunID != string(run.ID) {
			return errors.New("scheduler: recovery evidence ownership mismatch")
		}
		if sc.EvidenceIdentity != "" {
			identity = sc.EvidenceIdentity
		}
	}
	if identity == "" {
		identity = "none"
	}
	if err := s.persistEvidenceIdentity(run.ID, identity); err != nil {
		s.recordRunCleanupError(run.ID, cleanupStateError)
		return err
	}
	return s.captureRecovery(ctx, run.ID, run.Status, identity)
}

func (s *Scheduler) cleanupLeftoverContainer(ctx context.Context, cid runtime.ID, run domain.RunID) error {
	if r, err := s.cfg.Store.GetRun(ctx, run); err == nil {
		if evidenceErr := s.preserveRecoveryEvidence(ctx, r); evidenceErr != nil {
			return evidenceErr
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		s.recordRunCleanupError(run, cleanupLookupError)
		return fmt.Errorf("scheduler: load leftover session during recovery: %w", err)
	}
	if cid != "" {
		if derr := s.destroyDevelopmentContainer(ctx, run, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
			s.recordRunCleanupError(run, cleanupRuntimeError)
			return fmt.Errorf("scheduler: destroy leftover container during recovery: %w", derr)
		}
	}
	s.removeSidecar(run)
	s.publishRetention(run)
	return nil
}
func (s *Scheduler) didNotSurvive(ctx context.Context, r *domain.Run, cid runtime.ID) {
	var owner *supervised
	if cid != "" {
		sc, serr := s.readSidecar(r.ID)
		if serr != nil && !os.IsNotExist(serr) {
			slog.Warn("scheduler: read sidecar before stale cleanup", "run", r.ID, "error", serr)
			return
		}
		if serr != nil {
			sc = sidecar{RunID: string(r.ID), ContainerID: string(cid), WorkspaceID: string(r.WorkspaceID)}
		}
		s.recoverDestroyMetadata(ctx, cid, &sc)
		var admitted bool
		owner, admitted = s.admitDestroyPendingOwner(ctx, r, sc, cid)
		if !admitted {
			return
		}
		defer owner.lifecycleMu.Unlock()
	}
	if preserveErr := s.preserveRecoveryWork(ctx, r.ID, r.Task); preserveErr != nil {
		slog.Warn("scheduler: preserve recovery evidence", "run", r.ID, "error", preserveErr)
		return
	}
	if owner != nil {
		if derr := s.destroyDevelopmentContainer(ctx, r.ID, cid); derr != nil && !errors.Is(derr, runtime.ErrNotFound) {
			s.recordCleanupError(owner, cleanupRuntimeError)
			slog.Warn("scheduler: destroy stale container during recovery", "run", r.ID, "error", derr)
			return
		}
	}
	if owner != nil {
		if err := s.finishDestroyPending(ctx, owner); err != nil {
			slog.Warn("scheduler: finish stale container cleanup", "run", r.ID, "error", err)
		}
		return
	}
	s.interrupt(ctx, r)
}

// admitRecoveryAttachment's lock is held by the caller through Attach and PTY
// setup, so nothing can replace the owner between probe and attachment.
func (s *Scheduler) admitRecoveryAttachment(ctx context.Context, r *domain.Run, cid runtime.ID) (*supervised, bool) {
	s.mu.Lock()
	if existing := s.runs[r.ID]; existing != nil || s.pending[r.ID] != nil {
		s.mu.Unlock()
		return nil, false
	}
	fresh, err := s.cfg.Store.GetRun(ctx, r.ID)
	if err != nil {
		s.mu.Unlock()
		slog.Warn("scheduler: reload run before recovery attach", "run", r.ID, "error", err)
		return nil, false
	}
	current, err := s.readSidecar(r.ID)
	if err != nil {
		s.mu.Unlock()
		slog.Warn("scheduler: reload sidecar before recovery attach", "run", r.ID, "error", err)
		return nil, false
	}
	if fresh.Status.Terminal() || current.ContainerID == "" ||
		runtime.ID(current.ContainerID) != cid ||
		(current.RunID != "" && current.RunID != string(r.ID)) ||
		current.DestroyPending {
		s.mu.Unlock()
		return nil, false
	}
	mode := current.Mode
	if mode == "" {
		mode = fresh.Mode
	}
	resumeReported := current.Paused && (current.Retained || current.RetainedUntil != nil) &&
		current.ReportedOutcome != "" && mode.Interactive()
	// The active row is authoritative if a relaunch won just before this
	// admission. Do not let a stale retained marker turn this owner into a
	// terminal cleanup candidate.
	current.Retained = false
	current.RetainedUntil = nil
	current.DestroyPending = false
	current.CleanupError = ""
	entry := s.entryFromSidecar(fresh, current)
	entry.containerID = cid
	entry.lifecycleMu.Lock()
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if resumeReported {
		// An older server could pause a reported run before committing its
		// terminal row. The active row now wins: recover the same live
		// container rather than leaving the upgraded idle outcome frozen.
		s.mu.Unlock()
		resumeErr := s.cfg.Runtime.Resume(ctx, cid)
		s.mu.Lock()
		if resumeErr != nil {
			delete(s.runs, r.ID)
			s.syncRunUserReservationsLocked()
			s.mu.Unlock()
			entry.lifecycleMu.Unlock()
			slog.Warn("scheduler: resume legacy reported container", "run", r.ID, "error", resumeErr)
			return nil, false
		}
		entry.paused = false
	}
	if werr := s.writeSidecar(entry.sidecar()); werr != nil {
		slog.Warn("scheduler: persist recovered run owner", "run", r.ID, "error", werr)
	} else if perr := s.publishPendingInputLocked(ctx, entry); perr != nil {
		slog.Warn("scheduler: recover run input publication", "run", r.ID, "error", perr)
	}
	s.mu.Unlock()
	return entry, true
}

// cleanupFailedRecoveryAttachment keeps the owner in s.runs until cleanup
// completes so no second owner fills a gap. Caller holds entry.lifecycleMu.
func (s *Scheduler) cleanupFailedRecoveryAttachment(ctx context.Context, entry *supervised, cid runtime.ID) {
	if entry == nil {
		return
	}
	var pendingSidecar sidecar
	s.mu.Lock()
	if s.runs[entry.runID] != entry {
		s.mu.Unlock()
		return
	}
	entry.containerID = cid
	entry.retained = false
	entry.retainedUntil = nil
	entry.destroyPending = true
	pendingSidecar = entry.sidecar()
	s.mu.Unlock()
	if err := s.writeSidecar(pendingSidecar); err != nil {
		slog.Warn("scheduler: persist recovery attachment cleanup owner", "run", entry.runID, "error", err)
	}
	if preserveErr := s.preserveRecoveryWork(ctx, entry.runID, entry.task); preserveErr != nil {
		slog.Warn("scheduler: preserve recovery attachment evidence", "run", entry.runID, "error", preserveErr)
		return
	}
	if err := s.destroyDevelopmentContainer(ctx, entry.runID, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		s.recordCleanupError(entry, cleanupRuntimeError)
		slog.Warn("scheduler: destroy failed recovery attachment", "run", entry.runID, "error", err)
		return
	}
	if err := s.finishDestroyPending(ctx, entry); err != nil {
		slog.Warn("scheduler: finish failed recovery attachment cleanup", "run", entry.runID, "error", err)
	}
}

func (s *Scheduler) resumeRecoveredAgent(ctx context.Context, entry *supervised, att runtime.Attachment) error {
	driver := s.entryDriver(entry)
	backoff := recoveryPTYRetryInitial
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := driver.Resume(ctx, entry, att)
		if !errors.Is(err, ptyhost.ErrSnapshotPending) {
			return err
		}

		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		}
		if backoff < recoveryPTYRetryMax/2 {
			backoff *= 2
		} else {
			backoff = recoveryPTYRetryMax
		}
	}
}

func (s *Scheduler) attachAndSupervise(ctx context.Context, r *domain.Run, sc sidecar, cid runtime.ID) {
	// Older sidecars lack HOME and RunUser; unknown users need another
	// inspection. A failed inspection is not evidence of exit.
	metadataRecovered := false
	if sc.Home == "" || sc.RunUser == "" || sc.RunUser == unknownRecoveryRunUser {
		info, inspectErr := s.cfg.Runtime.Inspect(ctx, cid)
		switch {
		case errors.Is(inspectErr, runtime.ErrNotFound):
			metadataRecovered = sc.RunUser != ""
			sc.RunUser = ""
		case inspectErr != nil:
			slog.Warn("scheduler: inspect container metadata during recovery", "run", r.ID, "container", cid, "error", inspectErr)
			if sc.RunUser == "" {
				sc.RunUser = unknownRecoveryRunUser
				metadataRecovered = true
			}
		default:
			if sc.Home == "" {
				sc.Home = containerHome(info.Env)
				if sc.Home == "" {
					slog.Warn("scheduler: recovered container has no absolute HOME", "run", r.ID, "container", cid)
				} else {
					metadataRecovered = true
				}
			}
			if sc.RunUser == "" || sc.RunUser == unknownRecoveryRunUser {
				user := normalizeRecoveryRunUser(info.User)
				metadataRecovered = metadataRecovered || sc.RunUser != user
				sc.RunUser = user
			}
		}
	}
	entry, admitted := s.admitRecoveryAttachment(ctx, r, cid)
	if !admitted {
		return
	}
	defer entry.lifecycleMu.Unlock()

	if metadataRecovered {
		s.mu.Lock()
		if s.runs[r.ID] == entry {
			entry.home = sc.Home
			entry.runUser = sc.RunUser
			s.syncRunUserReservationsLocked()
			if werr := s.writeSidecar(entry.sidecar()); werr != nil {
				slog.Warn("scheduler: persist recovered container metadata", "run", r.ID, "error", werr)
			}
		}
		s.mu.Unlock()
	}
	s.settleSwitch(ctx, entry)
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err == nil {
		if werr := s.cfg.Git.StartDiffWatch(ctx, r.WorkspaceID, r.ID); werr != nil {
			slog.Warn("scheduler: restart diff watch", "run", r.ID, "error", werr)
		}
		// The agent survived the restart: a file that cannot be rewritten
		// is taken out, and the agent goes on without it. One that cannot
		// be taken out either leaves the session to the next start, its
		// container kept.
		if rerr := s.packStandardSurviving(ctx, entry); rerr != nil {
			if errors.Is(rerr, errContextStayed) {
				_ = att.Close()
				s.cfg.Git.StopDiffWatch(r.ID)
				s.publishTimeline(ctx, r.WorkspaceID, r.ID, "", events.TimelineNote, "session not taken up after the restart: "+rerr.Error())
				return
			}
			s.publishTimeline(ctx, r.WorkspaceID, r.ID, "", events.TimelineNote, "instructions file not rewritten: "+rerr.Error())
		}
		if serr := s.resumeRecoveredAgent(ctx, entry, att); serr != nil {
			_ = att.Close()
			s.cfg.Git.StopDiffWatch(r.ID)
			if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(serr, ctxErr) {
				return
			}
			s.cleanupFailedRecoveryAttachment(ctx, entry, cid)
			return
		}
		s.startSupervision(entry)
		s.resumeUsageMove(entry)
		// An agent that exited while no server ran told nobody.
		s.syncWoken(ctx, entry)
		if sc.KillRequested {
			if serr := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); serr != nil {
				slog.Warn("scheduler: re-issue persisted kill during recovery", "run", r.ID, "error", serr)
			}
		}
		return
	}
	s.cleanupFailedRecoveryAttachment(ctx, entry, cid)
}

func containerHome(env []string) string {
	for _, value := range env {
		name, candidate, ok := strings.Cut(value, "=")
		if ok && name == "HOME" && strings.HasPrefix(candidate, "/") {
			return candidate
		}
	}
	return ""
}

func (s *Scheduler) entryFromSidecar(r *domain.Run, sc sidecar) *supervised {
	started := time.Now().UTC()
	if r.StartedAt != nil {
		started = *r.StartedAt
	}
	var pendingInputs []domain.RunInputRequest
	var inputOpened map[domain.RunInputRequest]time.Time
	var inputPublishPending bool
	if !r.Status.Terminal() && !sc.ExitObserved && !sc.DestroyPending &&
		r.StartedAt != nil && sc.InputStartedAt != nil && sc.InputStartedAt.Equal(*r.StartedAt) {
		updates := []domain.RunInputUpdate{{Operation: "replace", Requests: sc.PendingInputs}}
		if err := domain.ValidateRunInputUpdates(updates); err == nil {
			pendingInputs, _ = reduceRunInputs(nil, updates)
			inputPublishPending = sc.InputPublishPending
			// An older sidecar has no times: its requests opened, as far
			// as this process knows, now.
			inputOpened = stampInputs(nil, nil, time.Now().UTC(), nil, pendingInputs)
			if len(sc.InputOpenedAt) == len(sc.PendingInputs) {
				for i, request := range sc.PendingInputs {
					if _, ok := inputOpened[request]; ok {
						inputOpened[request] = sc.InputOpenedAt[i]
					}
				}
			}
		} else {
			slog.Warn("scheduler: discard invalid input sidecar", "run", r.ID, "error", err)
		}
	}
	// Nothing has been observed since the restart, so the park begins here.
	var parked, reportedAt time.Time
	if sc.agentReport().State == agentstatus.Idle {
		parked = time.Now().UTC()
	}
	// The finish deadline restarts with the server, like the park above.
	// An armed run whose turn already ended is due at once: no further
	// turn-end wait will come to finish it.
	if sc.ReportedOutcome != "" {
		reportedAt = time.Now().UTC()
		if turnEnd(sc.agentReport()) && len(pendingInputs) == 0 {
			reportedAt = reportedAt.Add(-reportFinishDeadline)
		}
	}
	var relaunched, idleAt, turnStarted time.Time
	if sc.RelaunchedAt != nil {
		relaunched = *sc.RelaunchedAt
	}
	if sc.IdleReportAt != nil {
		idleAt = *sc.IdleReportAt
	}
	if sc.TurnStartedAt != nil {
		turnStarted = *sc.TurnStartedAt
	}
	mode := sc.Mode
	if mode == "" {
		mode = r.Mode
	}
	// A mode switch writes the sidecar before the run row.
	acp := r.ACP
	if mode.Interactive() {
		acp = mode == domain.LaunchACP
	}
	// Older servers armed interactive reports for terminal completion. Upgrade
	// an active owner to a nonterminal outcome instead. A boot-time watermark fences old outbox retries.
	if mode.Interactive() &&
		!r.Status.Terminal() && sc.ReportedOutcome != "" {
		sc.IdleReason = reportedClose(sc.ReportedOutcome).reason
		sc.IdleShown = false
		idleAt = time.Now().UTC()
		sc.ReportedOutcome = ""
	}
	// A crash can leave the shown sidecar durable before the parked row.
	// Reapply that pending outcome, but never mark an already reviewed one unseen.
	// A broken wait's reason, or the turnEndedReason of an outranked one,
	// stands in for a shown wait, never for another outcome.
	shownWait, _, _ := cutWaiting(sc.IdleReason)
	if sc.IdleShown && (r.Status != domain.RunNeedsAttention ||
		r.Reason != publicRunStatusReason(sc.IdleReason) &&
			(shownWait == "" || !strings.HasPrefix(r.Reason, waitBrokenReasonPrefix) && r.Reason != turnEndedReason)) {
		sc.IdleShown = false
	}
	var asleepSince time.Time
	if sc.AsleepSince != nil {
		asleepSince = *sc.AsleepSince
	}
	var wakeErr error
	if sc.WakeError != "" {
		wakeErr = errors.New(sc.WakeError)
	}
	// status_changed_at is no earlier than the turn's end and survives a
	// restart, and the restart's own retry of a wake gets restartWakeGrace.
	// A run already stalled keeps its stall and the item its reason names.
	parkedSince := time.Now().UTC().Add(restartWakeGrace - owedWakeAfter)
	var owed, behind string
	var stalled domain.Stall
	if sc.StalledReason == r.Reason {
		stalled = sc.Stalled
	}
	switch {
	case stalled == domain.StallMessageBehindTurn:
		parkedSince, behind = time.Time{}, strings.TrimPrefix(r.Reason, waitBrokenReasonPrefix)
	case stalled == domain.StallOwedWake:
		parkedSince, owed = time.Time{}, strings.TrimPrefix(r.Reason, waitBrokenReasonPrefix)
	case r.StatusChangedAt != nil && r.StatusChangedAt.After(parkedSince):
		parkedSince = *r.StatusChangedAt
	}
	// An adopted Enhanced session replays the start notice of the turn a
	// stall parked, stamped a little later than the notice recorded here.
	// Any turn that started before this restart is that turn still, and
	// its notice says nothing new.
	var stallTurn time.Time
	if acp && r.Status == domain.RunNeedsAttention && (stalled == domain.StallMessageBehindTurn || strings.HasPrefix(r.Reason, stalledReasonPrefix)) {
		stallTurn = time.Now().UTC()
	}
	// Only an Enhanced session is adopted, and replays its requests.
	var inputRestored map[domain.RunInputRequest]time.Time
	if acp {
		inputRestored = maps.Clone(inputOpened)
	}
	return &supervised{
		runID: r.ID,
		// Older sidecars have no workspace scope; the row is the source of truth.
		workspaceID:    r.WorkspaceID,
		containerID:    runtime.ID(sc.ContainerID),
		task:           r.Task,
		memberID:       r.HomeMember(),
		loginMember:    domain.MemberID(sc.LoginMember),
		loginID:        sc.LoginID,
		account:        r.Account(),
		verifiedLogins: sc.VerifiedLogins,
		restricted:     sc.Restricted,
		// Reattaching makes a full-screen agent repaint; without the saved
		// report that repaint would read as work resuming.
		reporter:            sc.Reporter,
		agentReport:         sc.agentReport(),
		pendingInputs:       pendingInputs,
		inputOpened:         inputOpened,
		inputRestored:       inputRestored,
		inputPublishPending: inputPublishPending,
		parkedAt:            parked,
		reported:            sc.ReportedOutcome,
		reportedAt:          reportedAt,
		idleReason:          sc.IdleReason,
		idleShown:           sc.IdleShown,
		idleReportID:        sc.IdleReportID,
		idleReportAt:        idleAt,
		launchMode:          mode,
		acp:                 acp,
		appServer:           sc.AppServer,
		serverTurn:          sc.ServerTurn,
		idleWake:            sc.IdleWake,
		harness:             r.Harness,
		status:              r.Status,
		reason:              r.Reason,
		workersReason:       sc.WorkersReason,
		activity:            r.Activity,
		startedAt:           started,
		quietFrom:           time.Now().UTC(),
		relaunchedAt:        relaunched,
		turnStartedAt:       turnStarted,
		parkedSince:         parkedSince,
		owedWake:            owed,
		stalled:             stalled,
		// A shown wait's reason is the agent's summary, whatever it reads.
		midTurn:            r.Status == domain.RunNeedsAttention && (stalled == domain.StallMessageBehindTurn || turnShown(r.Reason) && (!sc.IdleShown || shownWait == "")),
		stallTurnAt:        stallTurn,
		behindTurn:         behind,
		stalledOver:        sc.StalledOver,
		betweenTurns:       sc.BetweenTurns,
		paused:             sc.Paused,
		diskHeld:           sc.DiskHeld,
		memorySaved:        sc.MemorySaved,
		killRequested:      sc.KillRequested,
		retained:           sc.Retained,
		retainedUntil:      sc.RetainedUntil,
		destroyPending:     sc.DestroyPending,
		evidencePending:    sc.EvidencePending,
		captureRetry:       cleanupRetry{attempts: sc.CaptureAttempts, next: sc.CaptureRetryAt},
		captureWaived:      sc.CaptureWaived,
		cleanupError:       publicCleanupError(sc.CleanupError),
		runUser:            sc.RunUser,
		home:               sc.Home,
		egress:             sc.Egress,
		exitObserved:       sc.ExitObserved,
		exitCode:           sc.ExitCode,
		evidenceIdentity:   sc.EvidenceIdentity,
		bridgeDigest:       sc.BridgeDigest,
		bridgePath:         sc.BridgePath,
		coordDir:           sc.CoordDir,
		gitAuthorEmail:     sc.GitAuthorEmail,
		agentSessionID:     sc.AgentSessionID,
		conversationErr:    sc.ConversationError,
		resumable:          sc.Resumable,
		conversationChosen: sc.ConversationChosen,
		ownConversation:    sc.OwnConversation,
		agentExec:          sc.AgentExec,
		agentKeeper:        sc.AgentKeeper,
		switchIntent:       sc.Switch,
		accountSwap:        sc.AccountSwap,
		usageLimit:         sc.UsageLimit,
		asleepSince:        asleepSince,
		asleepSaved:        sc.AsleepSaved,
		wakeErr:            wakeErr,
		loadErr:            sc.LoadError,
		spare:              spareLeft(r, sc.Spare),
		done:               make(chan struct{}),
	}
}
