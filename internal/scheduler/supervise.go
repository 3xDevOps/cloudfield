package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// waitRetryInitial and waitRetryMax bound the delay between inconclusive
// Runtime.Wait calls. A daemon transport error is not evidence that the
// container exited, but retrying without a delay would busy-loop the daemon.
const (
	waitRetryInitial = 50 * time.Millisecond
	waitRetryMax     = time.Second
)

func waitForExit(ctx context.Context, wait func(context.Context) (runtime.ExitStatus, error)) (runtime.ExitStatus, error) {
	delay := waitRetryInitial
	for {
		status, err := wait(ctx)
		if err == nil || errors.Is(err, runtime.ErrNotFound) || ctx.Err() != nil {
			return status, err
		}
		if delay == waitRetryInitial {
			slog.Warn("scheduler: container wait failed; retrying without stopping container", "error", err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return runtime.ExitStatus{}, ctx.Err()
		case <-timer.C:
		}
		if delay < waitRetryMax {
			delay *= 2
			if delay > waitRetryMax {
				delay = waitRetryMax
			}
		}
	}
}

// finalizeTimeout bounds each step of post-exit work other than the final
// commit and publish, which have their own budgets; each runs on a fresh
// context so shutdown cannot orphan half-finalized runs.
const finalizeTimeout = time.Minute

const completedCommitPrefix = "cloudfield: "

// superviseWait finalizes the run when its container exits. Cancelling the
// supervision context ends supervision without touching the container or run.
func (s *Scheduler) superviseWait(entry *supervised) {
	defer s.wg.Done()
	s.mu.Lock()
	cid, gen := entry.containerID, entry.sleepGen
	s.mu.Unlock()
	st, err := waitForExit(s.superCtx, func(ctx context.Context) (runtime.ExitStatus, error) {
		return s.cfg.Runtime.Wait(ctx, cid)
	})
	if err != nil {
		if s.superCtx.Err() != nil {
			return
		}
		if errors.Is(err, runtime.ErrNotFound) {
			// A missing container is the one non-success result that proves
			// this run can no longer be supervised.
			slog.Warn("scheduler: container disappeared while waiting", "run", entry.runID, "error", err)
			st = runtime.ExitStatus{Code: -1}
		} else {
			// Guards against a transport error ever becoming a bogus exit.
			slog.Warn("scheduler: container wait inconclusive; retaining supervision", "run", entry.runID, "error", err)
			return
		}
	}

	// Claim the end under the lifecycle lock, which an end job holds until
	// it is done with the record.
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	// A sleep stopped the container, or stopped and started it since this
	// wait began: the exit is the sleep's, and a wake waits anew.
	if entry.sleepGen != gen || entry.sleeping || !entry.asleepSince.IsZero() {
		if entry.sleepGen == gen {
			entry.waitStarted = false
		}
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return
	}
	// A move to another account replaced the container this waited on. A
	// wait that started before the run had a container waited on none.
	live := s.runs[entry.runID] == entry && (cid == "" || entry.containerID == cid)
	alreadyFinalizing := entry.finalizing
	if live && !alreadyFinalizing {
		entry.finalizing = true
	}
	if live && alreadyFinalizing && entry.moving {
		entry.waitYielded, entry.exitYielded = true, true
	}
	s.mu.Unlock()
	entry.lifecycleMu.Unlock()
	if !live || alreadyFinalizing {
		return
	}

	s.recordExitObserved(entry, st.Code)
	s.finalize(entry, st.Code)
}

// recordExitObserved durably persists the Wait result before finalize so a
// crash between Wait and status/commit resumes the original exit.
func (s *Scheduler) recordExitObserved(entry *supervised, code int) {
	s.mu.Lock()
	entry.exitObserved = true
	entry.exitCode = code
	live := s.runs[entry.runID] == entry
	s.mu.Unlock()
	if !live {
		return
	}
	// Re-snapshot under the scheduler lock immediately before writing. Kill
	// may have set killRequested after the first snapshot; writing that stale
	// snapshot would erase the durable cancellation request.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[entry.runID] != entry {
		return
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist exit_observed", "run", entry.runID, "error", err)
	}
}

// finalize ends, as the end job, a session whose agent exited with code or
// that a move to another account could not continue, with the outcome of a
// stop recorded on it, the agent's report, or else the exit code. Its
// caller holds the finalizing claim.
func (s *Scheduler) finalize(entry *supervised, code int) {
	if s.continueExitedRun(entry, code) {
		return
	}
	s.mu.Lock()
	recorded, failed := entry.end != nil, !entry.killRequested && entry.reported == "" && code != 0 && entry.failReason == ""
	s.mu.Unlock()
	var detail string
	if !recorded && failed {
		detailCtx, cancel := context.WithTimeout(context.Background(), finalizeTimeout)
		detail = s.exitDetail(detailCtx, entry)
		cancel()
	}
	s.mu.Lock()
	if s.runs[entry.runID] == entry && entry.end == nil {
		intent := exitIntent(entry, code, detail)
		intent.Kind, intent.Step = endKindEnding, protocol.SandboxStepSave
		entry.end = &intent
		if err := s.writeSidecar(entry.sidecar()); err != nil {
			slog.Warn("scheduler: record the end of an exited session", "run", entry.runID, "error", err)
		}
	}
	s.mu.Unlock()
	s.publishSleep(entry)
	s.runEnd(entry)
}

// exitIntent is the end of entry's session when its agent exited with code.
// The caller holds Scheduler.mu.
func exitIntent(entry *supervised, code int, detail string) endIntent {
	// The agent's terminal report outranks its exit code. A run a human
	// already closed keeps that close.
	reported := entry.reported
	if entry.status.Terminal() && entry.status != reported {
		reported = ""
	}
	switch {
	case entry.killRequested:
		return endIntent{Outcome: killedOutcome(entry.killBy), Reason: killedReason(entry.killBy), Actor: entry.killActor, Cause: memberCause(entry.killActor), Prefix: "wip: "}
	case reported != "":
		return endIntent{Outcome: reported, Reason: reportedClose(reported).reason, Cause: causeReported, Prefix: commitPrefix(reported)}
	case code == 0:
		return endIntent{Outcome: domain.RunCompleted, Reason: exitedCompletedReason, Prefix: completedCommitPrefix}
	case entry.failReason != "":
		return endIntent{Outcome: domain.RunFailed, Reason: entry.failReason, Prefix: "wip: "}
	}
	reason := fmt.Sprintf(exitedFailedReasonPrefix+"%d", code)
	if detail != "" {
		reason += ": " + detail
	}
	return endIntent{Outcome: domain.RunFailed, Reason: reason, Prefix: "wip: "}
}

// sweepRetained retries a destroy that was uncertain and finishes an exit
// that no finalize took up. It starts no per-run goroutines.
func (s *Scheduler) sweepRetained(ctx context.Context) {
	s.mu.Lock()
	entries := make([]*supervised, 0)
	for _, entry := range s.runs {
		if entry.destroyPending || entry.exitObserved && !entry.finalizing {
			entries = append(entries, entry)
		}
	}
	s.mu.Unlock()
	for _, entry := range entries {
		s.mu.Lock()
		// A capture boot holds its run until it is done.
		if s.captureJobRunningLocked(entry.runID) || s.runs[entry.runID] != entry {
			s.mu.Unlock()
			continue
		}
		pending := entry.destroyPending
		finalize := !pending && entry.exitObserved && !entry.status.Terminal() && !entry.finalizing
		if finalize {
			entry.finalizing = true
		}
		s.mu.Unlock()
		switch {
		case pending:
			s.retryDestroyPending(ctx, entry)
		case finalize:
			s.finalize(entry, entry.exitCode)
		}
	}
}

// retryDestroyPending retries a previously uncertain destruction while
// retaining the lifecycle owner. It terminalizes an active row only after
// the runtime confirms the container is gone.
func (s *Scheduler) retryDestroyPending(ctx context.Context, entry *supervised) {
	if entry == nil {
		return
	}
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	if err := s.retryDestroyPendingLocked(ctx, entry); err != nil {
		slog.Warn("scheduler: retry destroy-pending cleanup", "run", entry.runID, "error", err)
	}
}

// retryDestroyPendingLocked is the same retry for a caller that already owns
// entry.lifecycleMu, such as Kill.
func (s *Scheduler) retryDestroyPendingLocked(ctx context.Context, entry *supervised) (resultErr error) {
	if entry == nil {
		return nil
	}
	ctx, release, err := s.holdRun(ctx, entry.runID)
	if err != nil {
		return err
	}
	defer release()
	s.mu.Lock()
	if s.runs[entry.runID] != entry || !entry.destroyPending {
		s.mu.Unlock()
		return nil
	}
	cid := entry.containerID
	s.mu.Unlock()
	cause := cleanupLookupError
	defer func() {
		if resultErr != nil {
			s.recordCleanupError(entry, cause)
		}
	}()
	if cid == "" {
		found, err := s.cfg.Runtime.FindByCreationKey(ctx, string(entry.runID))
		if err != nil {
			if errors.Is(err, runtime.ErrNotFound) {
				cause = cleanupStateError
				if releaseErr := s.releaseGoneRunUser(entry); releaseErr != nil {
					return releaseErr
				}
				cause = cleanupEvidenceError
				if preserveErr := s.preserveRecoveryWork(ctx, entry.runID, entry.task); preserveErr != nil {
					return preserveErr
				}
				cause = cleanupStateError
				return s.finishDestroyPending(ctx, entry)
			}
			return fmt.Errorf("find destroy-pending container: %w", err)
		}
		cid = found
		s.mu.Lock()
		if s.runs[entry.runID] == entry && entry.destroyPending {
			entry.containerID = cid
			if err := s.writeSidecar(entry.sidecar()); err != nil {
				slog.Warn("scheduler: persist resolved destroy-pending container", "run", entry.runID, "error", err)
			}
		}
		s.mu.Unlock()
	}
	// Required evidence must succeed before runtime deletion on retries too.
	// The failed attempt may never have captured it.
	cause = cleanupEvidenceError
	if preserveErr := s.preserveRecoveryWork(ctx, entry.runID, entry.task); preserveErr != nil {
		return preserveErr
	}
	cause = cleanupRuntimeError
	if err := s.destroyDevelopmentContainer(ctx, entry.runID, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		return fmt.Errorf("destroy-pending container: %w", err)
	}
	cause = cleanupStateError
	if releaseErr := s.releaseGoneRunUser(entry); releaseErr != nil {
		return releaseErr
	}
	return s.finishDestroyPending(ctx, entry)
}

// expireRetained serializes expiry against every other operation on a
// retained run.
func (s *Scheduler) expireRetained(ctx context.Context, entry *supervised) error {
	if entry == nil {
		return nil
	}
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	err := s.expireRetainedLocked(ctx, entry, "")
	if err != nil {
		s.waitAfterDestroyFailure(ctx, entry)
	}
	return err
}

// waitAfterDestroyFailure waits on entry's container again after an expiry
// whose destroy failed. Caller holds entry.lifecycleMu.
func (s *Scheduler) waitAfterDestroyFailure(ctx context.Context, entry *supervised) {
	s.mu.Lock()
	retry := s.runs[entry.runID] == entry && entry.retained && entry.destroyPending
	s.mu.Unlock()
	if retry {
		s.startRetainedWaitAfterDestroyFailure(ctx, entry)
	}
}

// expireRetainedLocked is called with entry.lifecycleMu held. actor is the
// member whose close or kill expires the container, if any.
func (s *Scheduler) expireRetainedLocked(ctx context.Context, entry *supervised, actor domain.MemberID) error {
	ctx, release, err := s.holdRun(ctx, entry.runID)
	if err != nil {
		return &captureFailure{error: err}
	}
	defer release()
	s.mu.Lock()
	if s.runs[entry.runID] != entry || !entry.retained {
		s.mu.Unlock()
		return nil
	}
	deadline := entry.retainedUntil
	cid := entry.containerID
	reason := retainedExpiredReason
	if s.cfg.RunContainerTTL >= 0 && deadline != nil && time.Now().UTC().Before(*deadline) {
		reason = retainedUnavailableReason
	}
	reclaimed := entry.reclaimed
	if reclaimed {
		reason = retainedReclaimedReason
	}
	identity := entry.evidenceIdentity
	s.mu.Unlock()

	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		s.recordCleanupError(entry, cleanupLookupError)
		return fmt.Errorf("scheduler: load retained session: %w", err)
	}
	if !run.Status.Terminal() {
		// A reopened row, including one ahead of a stale retained sidecar,
		// is not eligible for terminal cleanup.
		return retainedTransitionError()
	}
	// Disk reclaim takes only a sandbox whose capture is made, and frees
	// space without making one again: a capture can boot the VM.
	if !reclaimed {
		if identity == "" {
			identity = evidenceCommitIdentity(run.LastCommit, "", -1)
		}
		if err = s.captureRetained(ctx, entry, run.Status, identity); err != nil {
			s.retainAfterEvidenceFailure(entry, err)
			return err
		}
		// The capture may have noted on the reason what it could not keep,
		// which the released reason below carries.
		if run, err = s.cfg.Store.GetRun(ctx, entry.runID); err != nil {
			s.recordCleanupError(entry, cleanupLookupError)
			return fmt.Errorf("scheduler: load retained session: %w", err)
		}
	}

	if err := s.destroyDevelopmentContainer(ctx, entry.runID, cid); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		// Keep every ownership reference and make this owner due now. The
		// bounded sweep will retry without allowing cleanup to race a live
		// container.
		s.mu.Lock()
		entry.cleanupError = cleanupRuntimeError
		s.markRetainedDestroyDueLocked(entry)
		s.mu.Unlock()
		return fmt.Errorf("scheduler: destroy retained container: %w", err)
	}
	s.touchRunCache(entry.memberID)

	var transitionErr error
	s.mu.Lock()
	if s.runs[entry.runID] == entry && entry.retained {
		if released, ok := releasedReason(run.Status, run.Reason, reason); ok {
			transitionErr = s.relabelLocked(ctx, entry.runID, run.WorkspaceID, run.Status, released, actor)
		}
		entry.retained = false
		entry.retainedUntil = nil
		entry.destroyPending = false
		entry.evidencePending = false
		entry.cleanupError = ""
		if entry.userReservation != nil {
			delete(s.credentialUsers, entry.userReservation)
			entry.userReservation = nil
		}
	}
	s.mu.Unlock()
	// Remove durable ownership before publishing completion. Keep the exact
	// entry installed until its completion signal is closed, so consumers that
	// observe owner removal cannot race an open done channel.
	s.removeSidecar(entry.runID)
	s.mu.Lock()
	if s.runs[entry.runID] == entry {
		s.closeDone(entry)
		delete(s.runs, entry.runID)
		s.publishRetentionLocked(entry.runID)
	}
	s.mu.Unlock()
	return transitionErr
}

// checkStalls counts only the agent's own PTY output as activity: a steer's
// banner and the echo of its input are the server's. Where the harness
// reports both ends of a turn, terminal activity never un-parks a run - a TUI
// repainting while the member types is not work. Un-parking needs observed
// activity, or after a restart every parked run would resume on the first
// poll.
func (s *Scheduler) checkStalls(ctx context.Context) {
	s.mu.Lock()
	entries := make([]*supervised, 0, len(s.runs))
	for _, e := range s.runs {
		entries = append(entries, e)
	}
	s.mu.Unlock()

	now := time.Now().UTC()
	for _, e := range entries {
		s.mu.Lock()
		// A person typing in the shell an agent left is not its activity.
		live := s.runs[e.runID] == e && !e.finalizing && !e.sleeping && e.asleepSince.IsZero() && e.spare == nil && !e.shellLocked() && !e.noSandbox()
		paused, status, started, acp := e.paused, e.status, e.startedAt, e.acp
		if e.quietFrom.After(started) {
			started = e.quietFrom
		}
		s.mu.Unlock()
		if !live || paused || (status != domain.RunRunning && status != domain.RunNeedsAttention) {
			continue
		}
		liveness, enhanced := s.Liveness(e.runID)
		reminder := enhanced && s.acp.reminding(e.runID)
		var turnAt time.Time
		if enhanced {
			if sess := s.acp.session(e.runID); sess != nil {
				turnAt = sess.State().TurnStartedAt
			}
		}
		if liveness.Since.After(started) {
			started = liveness.Since
		}
		// A turn starts the clock over, also before its start notice, which
		// the session queues behind its other callbacks, arrives.
		if turnAt.After(started) {
			started = turnAt
		}
		activity, observed := started, false
		if t := s.driver(acp).LastActivity(e.runID); t.After(activity) {
			activity, observed = t, true
		}
		if t, ok := s.cfg.Git.LastFileChange(e.runID); ok && t.After(activity) {
			activity, observed = t, true
		}

		s.mu.Lock()
		if s.runs[e.runID] == e && !e.paused && !e.finalizing {
			// A working report leaves no other trace, so it counts as activity.
			if e.lastWorking.After(activity) {
				activity, observed = e.lastWorking, true
			}
			idle := now.Sub(activity)
			// A run whose harness reports both ends of a turn and has said
			// it is waiting is released by the agent's own next report, not
			// by anything on the terminal.
			heldForTheMember := (e.agentReport.State == agentstatus.Idle &&
				e.reporter == harness.ReporterFull) || e.questionHeld(e.agentReport)
			limit := s.cfg.stallLimit(liveness.Phase, heldByTasks(e.agentReport), reminder)
			// Released only by activity newer than what parked it.
			released := e.status == domain.RunNeedsAttention && observed &&
				idle <= min(limit, s.cfg.StallThreshold) && !heldForTheMember
			if released && (e.agentReport.State == agentstatus.Idle || e.idleShown) {
				released = e.unparks(activity, s.cfg.turnTail)
			}
			var err error
			switch {
			case e.status == domain.RunRunning && idle > limit:
				reason := stalledReason(liveness, enhanced, idle)
				// The stall is the turn end only on a harness that cannot
				// report one; elsewhere the agent is quiet mid-turn and the
				// idle outcome waits for its turn-end report.
				showsIdle := e.idleReason != "" && e.reporter == harness.ReporterNone && !e.atPrompt()
				if showsIdle {
					err = s.parkIdleReportLocked(ctx, e)
				} else {
					e.stallTurnAt = turnAt
					err = s.transitionLocked(ctx, e.runID, e.workspaceID, e.status, domain.RunNeedsAttention, reason, "")
				}
			case e.status == domain.RunNeedsAttention && e.waitExpires() && idle > waitedFactor*s.cfg.StallThreshold:
				err = s.expireWaitLocked(ctx, e, idle)
			case released:
				// The run goes back to being judged on silence alone, so
				// the next quiet threshold parks it as a stall again - and
				// a restart must not resurrect the report this clears.
				old := e.sidecar()
				oldParked, oldActivity, oldTurn := e.parkedAt, e.postParkActivity, e.turnStartedAt
				// The resumed activity is the next turn's start: a turn-end
				// reporter sends none.
				e.turnStartedAt = activity
				reason := "activity resumed"
				if heldByTasks(e.agentReport) {
					// The tasks still run, and the session sends no new
					// state for them.
					reason = e.agentReport.Reason
				} else {
					e.agentReport = agentstatus.Report{}
				}
				e.parkedAt, e.postParkActivity = time.Time{}, time.Time{}
				if e.idleShown {
					e.idleReason, e.idleShown = "", false
				}
				err = s.writeSidecar(e.sidecar())
				if err == nil {
					err = s.transitionLocked(ctx, e.runID, e.workspaceID, e.status, domain.RunRunning,
						reason, "")
				}
				if err != nil {
					e.agentReport = old.agentReport()
					e.parkedAt, e.postParkActivity, e.turnStartedAt = oldParked, oldActivity, oldTurn
					e.idleReason, e.idleShown = old.IdleReason, old.IdleShown
					err = errors.Join(err, s.writeSidecar(old))
				}
			}
			if err != nil {
				slog.Warn("scheduler: stall transition", "run", e.runID, "error", err)
			}
		}
		s.mu.Unlock()
	}
}

// defaultTurnTail bounds a TUI's trailing frames after a waiting report. It is
// not a measured vendor number, so it is generous.
const defaultTurnTail = 3 * time.Second

// unparks reports whether terminal activity on a self-parked run is the next
// turn rather than the tail of the one that ended. A turn-end-only reporter
// fires while its turn is still being drawn, so the tail is measured against
// the clock, not polls, and past it activity must still move on a later poll.
// Caller must hold s.mu.
func (e *supervised) unparks(activity time.Time, tail time.Duration) bool {
	if !activity.After(e.parkedAt.Add(tail)) {
		return false
	}
	if e.postParkActivity.IsZero() {
		e.postParkActivity = activity
		return false
	}
	return activity.After(e.postParkActivity)
}

const (
	exitDrainWait = 2 * time.Second
	maxExitDetail = 200
)

// exitDetail is the last non-empty line the failed agent printed.
func (s *Scheduler) exitDetail(ctx context.Context, entry *supervised) string {
	s.mu.Lock()
	detail, acp := entry.exitDetail, entry.acp
	s.mu.Unlock()
	if detail == "" && !acp {
		line, err := s.cfg.PTY.LastLine(ctx, entry.runID, exitDrainWait)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("scheduler: read the agent's last output", "run", entry.runID, "error", err)
		}
		detail = line
	}
	lines := strings.FieldsFunc(detail, func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			if runes := []rune(line); len(runes) > maxExitDetail {
				line = string(runes[:maxExitDetail-3]) + "..."
			}
			return line
		}
	}
	return ""
}
