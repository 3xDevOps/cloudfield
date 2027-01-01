package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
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

// goWaitLocked starts the wait on entry's container at its sleep
// generation, and ends the one it replaces: a halted VM's wait would last
// until its guest exits. Caller holds s.mu.
func (s *Scheduler) goWaitLocked(entry *supervised) {
	if entry.endWait != nil {
		entry.endWait()
	}
	ctx, cancel := context.WithCancel(s.superCtx)
	entry.endWait = cancel
	cid, gen := entry.containerID, entry.sleepGen
	s.wg.Add(1)
	go func() {
		defer cancel()
		s.superviseWait(ctx, entry, cid, gen)
	}()
}

// superviseWait finalizes the run when its container cid, entry's at sleep
// generation gen when the caller started this wait, exits. Cancelling ctx
// ends supervision without touching the container or run.
func (s *Scheduler) superviseWait(ctx context.Context, entry *supervised, cid runtime.ID, gen uint64) {
	defer s.wg.Done()
	st, err := waitForExit(ctx, func(ctx context.Context) (runtime.ExitStatus, error) {
		return s.cfg.Runtime.Wait(ctx, cid)
	})
	if err != nil {
		if ctx.Err() != nil {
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
	if s.revive(ctx, entry, cid, gen, st.Code) {
		entry.lifecycleMu.Unlock()
		return
	}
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
	s.recordExitLimit(entry, code)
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
		s.markWorkerGitLocked(entry, &intent)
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
	cid, helper := entry.containerID, entry.helper != nil
	s.mu.Unlock()
	cause := cleanupLookupError
	defer func() {
		if resultErr != nil {
			s.recordCleanupError(entry, cause)
		}
	}()
	if helper {
		// A helper has no sandbox to destroy: its place in its session's
		// VM is ended, and nothing of a start that failed is saved.
		cause = cleanupRuntimeError
		if err = s.endHelper(ctx, entry.runID); err != nil {
			return fmt.Errorf("end the subsession's place beside session %s: %w", entry.helper.host, err)
		}
		cause = cleanupStateError
		return s.finishDestroyPending(ctx, entry)
	}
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
		activity, observed, wrote := started, false, false
		if t := s.driver(acp).LastActivity(e.runID); t.After(activity) {
			activity, observed = t, true
		}
		if t, ok := s.cfg.Git.LastFileChange(e.runID); ok && t.After(activity) {
			activity, observed, wrote = t, true, true
		}
		submitted := s.cfg.PTY.Submitted(ptyhost.RunSession(e.runID))

		s.mu.Lock()
		if s.runs[e.runID] == e && !e.paused && !e.finalizing {
			// A working report leaves no other trace, so it counts as activity.
			if e.lastWorking.After(activity) {
				activity, observed = e.lastWorking, true
			}
			idle := now.Sub(activity)
			submitted = e.submittedLine(submitted)
			// A run whose harness reports both ends of a turn and has said
			// it is waiting is released by the agent's own next report, not
			// by anything on the terminal.
			heldForTheMember := (e.agentReport.State == agentstatus.Idle &&
				e.reporter == harness.ReporterFull) || e.outcomeHeld(e.agentReport, submitted) ||
				e.launchMode == domain.LaunchACP && e.successKept(submitted) || e.noticeExplains(activity, submitted, s.cfg.StallThreshold)
			limit := s.cfg.stallLimit(liveness.Phase, heldByTasks(e.agentReport), reminder)
			// Released only by activity newer than what parked it.
			released := e.status == domain.RunNeedsAttention && observed &&
				idle <= min(limit, s.cfg.StallThreshold) && !heldForTheMember
			if released && (e.agentReport.State == agentstatus.Idle || e.idleShown) {
				if e.successKept(submitted) {
					released = e.resumes(activity, wrote, s.cfg.turnTail, 2*s.cfg.PollInterval)
				} else {
					released = e.unparks(activity, s.cfg.turnTail)
				}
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
				oldParked, oldActivity, oldTurn, oldAnswered := e.parkedAt, e.postParkActivity, e.turnStartedAt, e.answeredAt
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
					if e.idleReason == reportedSuccessReason {
						e.answeredAt = time.Now().UTC()
					}
					e.idleReason, e.idleShown = "", false
				}
				err = s.writeSidecar(e.sidecar())
				if err == nil {
					err = s.transitionLocked(ctx, e.runID, e.workspaceID, e.status, domain.RunRunning,
						reason, "")
				}
				if err != nil {
					e.agentReport = old.agentReport()
					e.parkedAt, e.postParkActivity, e.turnStartedAt, e.answeredAt = oldParked, oldActivity, oldTurn, oldAnswered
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

// resumes is unparks for a run that rests on a success with no line
// submitted since: a file change past the tail shows work, and output only
// when it goes on, moving again within gap. A redraw now and then does not.
// Caller must hold s.mu.
func (e *supervised) resumes(activity time.Time, wrote bool, tail, gap time.Duration) bool {
	if wrote && activity.After(e.parkedAt.Add(tail)) {
		return true
	}
	if !e.postParkActivity.IsZero() && activity.Sub(e.postParkActivity) > gap {
		e.postParkActivity = activity
		return false
	}
	return e.unparks(activity, tail)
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
