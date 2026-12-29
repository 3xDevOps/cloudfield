package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// reportFinishDeadline is the existing fallback for outcome settlement when a
// harness cannot report a turn end, or a stall parked it at needs-attention.
// Interactive outcomes park; background outcomes finish.
const reportFinishDeadline = 2 * time.Minute

const (
	reportedSuccessReason     = domain.ReportedSuccessReason
	reportedFailureReason     = domain.ReportedFailureReason
	blockedReasonPrefix       = domain.BlockedReasonPrefix
	needsInputReasonPrefix    = domain.NeedsInputReasonPrefix
	exitedCompletedReason     = "agent exited; results committed"
	exitedFailedReasonPrefix  = "agent exited "
	evidenceUnavailableReason = "evidence unavailable: session checkout missing"
	evidenceOverLimitReason   = "evidence unavailable: evidence storage limit exceeded"
	workUncapturedReason      = "work could not be captured: the session VM stopped before its final commit and is gone"
	// workLostReason is workUncapturedReason as older servers stored it.
	workLostReason = "work could not be captured: the session VM stopped before its final commit and is gone; the checkout's changes since the branch's last published commit are lost"
)

// cleanupNotes are the notes checkout cleanup appends to a terminal reason.
var cleanupNotes = []string{evidenceUnavailableReason, evidenceOverLimitReason, workUncapturedReason, workLostReason}

// withoutCleanupNote strips the note checkout cleanup appended, returning it,
// so the retention reasons below still match exactly.
func withoutCleanupNote(reason string) (string, string) {
	for _, note := range cleanupNotes {
		if reason == note {
			return "", note
		}
		if base, ok := strings.CutSuffix(reason, "; "+note); ok {
			return base, note
		}
	}
	return reason, ""
}

func withCleanupNote(reason, note string) string {
	if note == "" {
		return reason
	}
	if reason == "" {
		return note
	}
	return reason + "; " + note
}

// closeSpec is what ending a run through closeRun records.
type closeSpec struct {
	outcome domain.RunStatus
	actor   domain.MemberID
	reason  string
	// reported marks the close an agent's report causes, which leaves the
	// outcome unseen by the run's owner.
	reported bool
	// awaiting, when set, closes only a live run whose review is one of
	// these, checked under the scheduler lock setReview takes.
	awaiting []domain.RunReview
	// allowed, when set, is asked under the same lock, and its error
	// refuses the close.
	allowed func() error
	// confirmed, when set, is Mark all complete's check, asked under the
	// same lock with whether the run is paused; its error refuses the
	// close.
	confirmed func(paused bool) error
	// note is written on the timeline of a live session this close ends,
	// and of no other.
	note string
	// accept is Mark complete's acceptance, which the end job writes with
	// the status.
	accept bool
	// wrote, when set, is set once this close writes its outcome itself,
	// and ending once an end job takes the close.
	wrote, ending *bool
}

func (c closeSpec) written() {
	if c.wrote != nil {
		*c.wrote = true
	}
}

func (c closeSpec) cause() finishCause {
	if c.reported {
		return causeReported
	}
	if c.allowed != nil {
		return causeParent
	}
	return memberCause(c.actor)
}

func humanClose(outcome domain.RunStatus, actor domain.MemberID) closeSpec {
	return closeSpec{outcome: outcome, actor: actor, reason: "closed"}
}

func reportedClose(outcome domain.RunStatus) closeSpec {
	if outcome == domain.RunCompleted {
		return closeSpec{outcome: outcome, reason: reportedSuccessReason, reported: true}
	}
	return closeSpec{outcome: outcome, reason: reportedFailureReason, reported: true}
}

// relabelLocked rewrites a terminal run's reason without changing its status.
// actor is the member whose close or kill caused it, if any: their act opens
// the finish in the same write. The caller must hold s.mu, which Seen also
// holds, so the outcome_unseen and finish_unopened flags the write returns are
// the ones this event reports.
func (s *Scheduler) relabelLocked(ctx context.Context, run domain.RunID, workspace domain.WorkspaceID, status domain.RunStatus, reason string, actor domain.MemberID) error {
	if !status.Terminal() {
		return fmt.Errorf("%w: relabel %s", ErrInvalidTransition, status)
	}
	public := publicRunStatusReason(reason)
	write := s.cfg.Store.UpdateRunStatus
	if memberCause(actor) == causeMember {
		write = s.cfg.Store.FinishRunByMember
	}
	stamp, err := write(ctx, run, status, public, "", nil, nil)
	if err != nil {
		return err
	}
	s.judgeExposed(ctx, run, status)
	s.publish(ctx, events.Event{
		WorkspaceID: workspace,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.RunStatusPayload{From: status, To: status, Reason: public, OutcomeUnseen: stamp.OutcomeUnseen, FinishUnopened: stamp.FinishUnopened, StatusSeq: stamp.StatusSeq, Review: stamp.Review, ReviewChangedAt: stamp.ReviewChangedAt},
	})
	return nil
}

// dismissFinished opens the finish of a run a member closed or killed when
// that act changed no status: the run had already finished, and the member
// has still dealt with it. A finish their act already opened publishes
// nothing, so each act tells clients once.
func (s *Scheduler) dismissFinished(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	if memberCause(actor) != causeMember {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	opened, err := s.cfg.Store.ClearRunFinishUnopened(ctx, run)
	if err != nil || !opened {
		return err
	}
	row, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	s.publish(ctx, events.Event{
		WorkspaceID: row.WorkspaceID,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.RunFinishOpenedPayload{},
	})
	return nil
}

// Seen records that actor opened a run: it clears finish_unopened, and
// outcome_unseen too when actor owns the run. One call publishes at most one
// event; run.outcome_seen covers both flags. s.mu orders the clears and
// their event against the run.status events that also carry the flags.
func (s *Scheduler) Seen(ctx context.Context, run domain.RunID, actor domain.MemberID) (*domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	outcomeSeen, err := s.cfg.Store.ClearRunOutcomeUnseen(ctx, run, actor)
	if err != nil {
		return nil, err
	}
	opened, err := s.cfg.Store.ClearRunFinishUnopened(ctx, run)
	if err != nil {
		return nil, err
	}
	fresh, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, err
	}
	switch {
	case outcomeSeen:
		s.publish(ctx, events.Event{
			WorkspaceID: fresh.WorkspaceID,
			RunID:       run,
			ActorID:     actor,
			Payload:     events.RunOutcomeSeenPayload{},
		})
		s.publishTimeline(ctx, fresh.WorkspaceID, run, actor, events.TimelineNote, "outcome seen by owner")
	case opened:
		s.publish(ctx, events.Event{
			WorkspaceID: fresh.WorkspaceID,
			RunID:       run,
			ActorID:     actor,
			Payload:     events.RunFinishOpenedPayload{},
		})
	}
	return fresh, nil
}

// FinishReported settles an interactive run at its turn boundary without
// ending its execution lifetime. Background runs retain automatic completion.
// The report watermark survives
// follow-up work so outbox retries cannot resurrect a cleared outcome.
func (s *Scheduler) FinishReported(ctx context.Context, run domain.RunID, reportID string, outcome domain.RunStatus, reportedAt time.Time) error {
	if outcome != domain.RunCompleted && outcome != domain.RunFailed {
		return fmt.Errorf("%w: reported outcome must be completed or failed, got %q", ErrInvalidTransition, outcome)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.status.Terminal() {
		return s.overrideExitLocked(ctx, run, reportID, outcome)
	}
	if reportedAt.Before(entry.relaunchedAt) {
		return nil
	}
	if superseded, err := s.reportSuperseded(ctx, reportID); err != nil || superseded {
		return err
	}
	if entry.launchMode.Interactive() {
		first := entry.idleReportID != reportID
		err := s.recordIdleReportLocked(ctx, entry, reportID, reportedClose(outcome).reason, reportedAt, time.Time{})
		if err == nil && first && entry.idleReportID == reportID && entry.helper != nil && s.superCtx.Err() == nil {
			// A helper's work is in its session's VM alone until it is
			// published; one that ends at its report is published by its end.
			s.wg.Add(1)
			go s.publishReportedHelper(entry, reportID, outcome)
		}
		return outboxFenced(run, reportID, err)
	}
	if entry.reported == outcome {
		return nil
	}
	prior, priorAt, idle, shown := entry.reported, entry.reportedAt, entry.idleReason, entry.idleShown
	entry.reported, entry.reportedAt = outcome, time.Now().UTC()
	entry.idleReason, entry.idleShown = "", false
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.reported, entry.reportedAt, entry.idleReason, entry.idleShown = prior, priorAt, idle, shown
		return fmt.Errorf("scheduler: arm reported finish for %s: %w", run, err)
	}
	// The hand-off can trail the turn end it belongs to - the agent
	// reports, then stops - and no further turn-end wait will come.
	if entry.turnEnded() && !entry.atPrompt() {
		s.startReportedFinishLocked(entry)
	}
	return nil
}

// reportSuperseded fences an outbox hand-off loaded before a newer reservation.
// Direct lifecycle callers may not have a coordination row.
func (s *Scheduler) reportSuperseded(ctx context.Context, id string) (bool, error) {
	reports, ok := s.cfg.Store.(store.CoordTerminalReportStore)
	if !ok {
		return false, nil
	}
	report, err := reports.GetCoordReport(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("scheduler: read reported outcome %s: %w", id, err)
	}
	return report.SupersededAt != nil, nil
}

func reportedIdleReason(reason string) bool {
	return reason == reportedSuccessReason || reason == reportedFailureReason
}

// SuccessStands reports whether run's agent reported a success that a turn
// would set aside: reported in the turn in flight, which shows it when it
// ends, or shown and awaiting review with no turn since. It is decided
// under s.mu, where the report is recorded, shown and cleared. A run with no
// entry, as before recovery after a restart, has no turn in flight, so its
// stored row decides.
func (s *Scheduler) SuccessStands(ctx context.Context, run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil {
		if entry.status.Terminal() || entry.idleReason != reportedSuccessReason {
			return false
		}
		if !entry.idleShown {
			return true
		}
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read whether a reported success stands", "run", run, "error", err)
		return false
	}
	return r.SuccessStands()
}

func idleCause(reason string) finishCause {
	if reportedIdleReason(reason) || failedReason(reason) {
		return causeReported
	}
	return causeUnattended
}

// outboxFenced settles an outbox hand-off that can never apply, so the
// outbox stops retrying it. The agent already has its receipt.
func outboxFenced(run domain.RunID, id string, err error) error {
	if errors.Is(err, coord.ErrRunFinished) || errors.Is(err, coord.ErrReportSuperseded) {
		slog.Info("scheduler: reported outcome no longer applies", "run", run, "report", id, "error", err)
		return nil
	}
	return err
}

// quietReason reports a waiting or answered report's reason.
func quietReason(reason string) bool {
	activity, _, _ := cutWaiting(reason)
	return activity != ""
}

// recordIdleReportLocked shares the blocked-report watermark and park machinery
// with interactive outcomes. No native execution report is synthesized. Only
// id's own retry is accepted without effect: the coord receipt guarantees it
// carries the same inputs. submitted is when a member last pressed Enter in
// the terminal.
func (s *Scheduler) recordIdleReportLocked(ctx context.Context, entry *supervised, id, reason string, at, submitted time.Time) error {
	switch {
	case at.Before(entry.relaunchedAt):
		return coord.ErrReportSuperseded
	case entry.idleReportID == id:
		return nil
	case entry.killRequested || entry.finalizing || entry.destroyPending:
		return coord.ErrRunFinished
	case !at.After(entry.idleReportAt):
		return coord.ErrReportSuperseded
	case strings.HasPrefix(reason, answeredReasonPrefix) && humanReason(entry.idleReason) && entry.idleReason != domain.TimerLoopReason:
		// Only after the fences: a refusal releases the report's key, which
		// an older report must keep.
		return coord.ErrHumanOpen
	case strings.HasPrefix(reason, answeredReasonPrefix) && reportedIdleReason(entry.idleReason) &&
		!entry.turnStartedAt.IsZero() && !entry.idleReportAt.Before(entry.turnStartedAt):
		// The turn already reported success or failure, which saying it
		// replied does not take back.
		return nil
	case quietReason(reason) && at.Before(entry.answeredAt):
		// Retried, or late, from before the message that put the agent back
		// to work: it is not about this turn.
		return coord.ErrReportSuperseded
	case quietReason(reason) && entry.successKept(entry.submittedLine(submitted)):
		// The turn ran under a success nothing reopened.
		return nil
	}
	old := entry.sidecar()
	entry.idleReason, entry.idleShown = reason, false
	entry.idleReportID, entry.idleReportAt = id, at
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.idleReason, entry.idleShown = old.IdleReason, old.IdleShown
		entry.idleReportID = old.IdleReportID
		entry.idleReportAt = time.Time{}
		if old.IdleReportAt != nil {
			entry.idleReportAt = *old.IdleReportAt
		}
		return fmt.Errorf("scheduler: record idle report for %s: %w", entry.runID, err)
	}
	if entry.outcomeDue(entry.agentReport) && !entry.atPrompt() {
		return s.parkIdleReportLocked(ctx, entry)
	}
	return nil
}

// parkIdleReportLocked never pauses the runtime or stops its adapter. Persist
// the shown marker before the row; a retry repairs a crash between those writes.
func (s *Scheduler) parkIdleReportLocked(ctx context.Context, entry *supervised) error {
	if entry.idleReason == "" || entry.atPrompt() || entry.status.Terminal() ||
		entry.killRequested || entry.finalizing || entry.destroyPending {
		return nil
	}
	shown := entry.idleShown
	entry.idleShown = true
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.idleShown = shown
		return fmt.Errorf("scheduler: persist idle outcome: %w", err)
	}
	if err := s.transitionOutcomeLocked(ctx, entry.runID, entry.workspaceID, entry.status,
		domain.RunNeedsAttention, entry.idleReason, "", idleCause(entry.idleReason)); err != nil {
		entry.idleShown = shown
		return errors.Join(err, s.writeSidecar(entry.sidecar()))
	}
	entry.parkedAt, entry.postParkActivity = time.Now().UTC(), time.Time{}
	return nil
}

// overrideExitLocked records report reportID's outcome on a run whose process
// exit already wrote the row. The agent's report outranks its exit code, as in
// finalize; that is the only reason this skips legalTransition (which refuses
// failed -> completed), so it only rewrites an ordinary run's exit-written row.
// The already-published commit keeps its exit prefix; rewriting history would
// be worse. Relaunch supersedes the terminal report under s.mu, so an
// unsuperseded report belongs to the launch whose exit wrote the row. The
// caller must hold s.mu.
func (s *Scheduler) overrideExitLocked(ctx context.Context, run domain.RunID, reportID string, outcome domain.RunStatus) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: finish reported session %s: %w", run, err)
	}
	if !r.Status.Terminal() {
		return fmt.Errorf("scheduler: finish reported session %s: the session is %s and has no live sandbox yet", run, r.Status)
	}
	base, note := withoutCleanupNote(r.Reason)
	exited := (r.Status == domain.RunCompleted && base == exitedCompletedReason) ||
		(r.Status == domain.RunFailed && strings.HasPrefix(base, exitedFailedReasonPrefix)) ||
		((r.Status == domain.RunCompleted || r.Status == domain.RunFailed) && strings.HasPrefix(base, sandboxStoppedPrefix))
	if !exited {
		return nil
	}
	if reports, ok := s.cfg.Store.(store.CoordTerminalReportStore); ok {
		report, err := reports.GetCoordReport(ctx, reportID)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("scheduler: finish reported session %s: read report %s: %w", run, reportID, err)
		}
		if report.SupersededAt != nil {
			return nil
		}
	}
	reason := publicRunStatusReason(withCleanupNote(reportedClose(outcome).reason, note))
	stamp, writeErr := s.cfg.Store.FinishRunReported(ctx, run, outcome, reason, "", nil, nil)
	if writeErr != nil {
		return fmt.Errorf("scheduler: finish reported session %s over its exit: %w", run, writeErr)
	}
	s.judgeExposed(ctx, run, outcome)
	if e := s.runs[run]; e != nil {
		e.status, e.reason, e.warned, e.activity, e.cause = outcome, reason, "", "", ""
	}
	s.publish(ctx, events.Event{
		WorkspaceID: r.WorkspaceID,
		RunID:       run,
		Payload:     events.RunStatusPayload{From: r.Status, To: outcome, Reason: reason, OutcomeUnseen: stamp.OutcomeUnseen, FinishUnopened: stamp.FinishUnopened, StatusSeq: stamp.StatusSeq, Review: stamp.Review, ReviewChangedAt: stamp.ReviewChangedAt},
	})
	return nil
}

// ReportBlocked records a nonterminal outcome at its settled turn boundary.
// Same-turn Working callbacks do not erase it; the first resume after it is
// shown does. The shared watermark fences replays, older reports and relaunches.
func (s *Scheduler) ReportBlocked(ctx context.Context, run domain.RunID, reportID, summary string, reportedAt time.Time) error {
	return outboxFenced(run, reportID, s.reportIdle(ctx, run, reportID, blockedReasonPrefix+summary, reportedAt, "blocked report", nil))
}

// ReportNeedsInput records an agent's question for its user like
// ReportBlocked. A Background run ends at its turn end, before anyone answers,
// and a finished run has no user left to answer, so both are refused.
func (s *Scheduler) ReportNeedsInput(ctx context.Context, run domain.RunID, id, question string, at time.Time) error {
	s.mu.Lock()
	entry := s.runs[run]
	headless := entry != nil && entry.launchMode == domain.LaunchHeadless
	s.mu.Unlock()
	if headless {
		return coord.ErrCannotAsk
	}
	return s.reportIdle(ctx, run, id, needsInputReasonPrefix+question, at, "needs-input report", coord.ErrRunFinished)
}

// ReportWaiting records what the agent waits for like ReportBlocked: at its
// turn end the run shows the summary as waiting-agents, waiting-ci or
// waiting-tools rather than waiting with no reason.
func (s *Scheduler) ReportWaiting(ctx context.Context, run domain.RunID, id, waitingFor, summary string, at time.Time) error {
	prefix := waitingReasonPrefix
	switch waitingFor {
	case protocol.CoordWaitingForCI:
		prefix = waitingCIReasonPrefix
	case protocol.CoordWaitingForProcess:
		prefix = waitingProcessReasonPrefix
	}
	return s.reportIdle(ctx, run, id, prefix+summary, at, "waiting report", coord.ErrRunFinished)
}

// ReportTimerLoop records a waiting report whose timer was not set: at its
// turn end the run needs a member.
func (s *Scheduler) ReportTimerLoop(ctx context.Context, run domain.RunID, id string, at time.Time) error {
	return s.reportIdle(ctx, run, id, domain.TimerLoopReason, at, "waiting report", coord.ErrRunFinished)
}

// ReportAnswered records a turn that replied with nothing pending like
// ReportBlocked: at its turn end the run shows the summary as answered,
// which asks nothing of a member. It is refused while a question or
// blocker the agent reported waits on a member, so it never hides one and
// takes no watermark a queued reply would be judged against.
func (s *Scheduler) ReportAnswered(ctx context.Context, run domain.RunID, id, summary string, at time.Time) error {
	return s.reportIdle(ctx, run, id, answeredReasonPrefix+summary, at, "answered report", coord.ErrRunFinished)
}

func (s *Scheduler) reportIdle(ctx context.Context, run domain.RunID, id, reason string, at time.Time, what string, finished error) error {
	if runes := []rune(reason); len(runes) > maxPublicRunStatusReason && !strings.HasPrefix(reason, needsInputReasonPrefix) {
		reason = string(runes[:maxPublicRunStatusReason])
	}
	submitted := s.cfg.PTY.Submitted(ptyhost.RunSession(run))
	s.mu.Lock()
	if entry := s.runs[run]; entry != nil {
		defer s.mu.Unlock()
		if entry.status.Terminal() || entry.reported != "" {
			return finished
		}
		return s.recordIdleReportLocked(ctx, entry, id, reason, at, submitted)
	}
	s.mu.Unlock()
	return s.requireFinished(ctx, run, what, finished)
}

// requireFinished is the answer for a run with no supervised owner: finished
// when the row is terminal or deleted, retryable otherwise.
func (s *Scheduler) requireFinished(ctx context.Context, run domain.RunID, what string, finished error) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return finished
	}
	if err != nil {
		return fmt.Errorf("scheduler: %s %s: %w", what, run, err)
	}
	if r.Status.Terminal() {
		return finished
	}
	return fmt.Errorf("scheduler: %s %s: the session is %s and has no live sandbox yet", what, run, r.Status)
}

// startReportedFinishLocked finishes an armed run off the caller's path so
// the triggering hook or poll returns first. The caller must hold s.mu.
func (s *Scheduler) startReportedFinishLocked(entry *supervised) {
	if entry.reportFinishing || s.superCtx.Err() != nil {
		return
	}
	entry.reportFinishing = true
	s.wg.Add(1)
	go s.finishReported(entry)
}

// finishOverdueReports settles outcomes whose native turn end cannot arrive.
// Input requests always fence settlement. Interactive reports only park; a
// reporting harness that is still working is never cut off by the deadline.
func (s *Scheduler) finishOverdueReports() {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.runs {
		if entry.status.Terminal() || entry.atPrompt() {
			continue
		}
		ready := entry.reporter == harness.ReporterNone || entry.turnEnded() || entry.status == domain.RunNeedsAttention
		if entry.reported != "" && ready && now.Sub(entry.reportedAt) >= reportFinishDeadline {
			s.startReportedFinishLocked(entry)
		}
		if entry.idleReason != "" && !entry.idleShown &&
			(entry.outcomeDue(entry.agentReport) || (reportedIdleReason(entry.idleReason) && ready &&
				now.Sub(entry.idleReportAt) >= reportFinishDeadline)) {
			if err := s.parkIdleReportLocked(s.superCtx, entry); err != nil {
				slog.Warn("scheduler: park reported outcome", "run", entry.runID, "error", err)
			}
		}
	}
}

// atPrompt reports whether a permission or question parks the run mid-turn.
// The caller must hold s.mu.
func (e *supervised) atPrompt() bool {
	return len(e.pendingInputs) != 0 || len(e.sudo) != 0
}

// asks reports whether the run's outcome is a question for its user. The
// caller must hold s.mu.
func (e *supervised) asks() bool {
	return strings.HasPrefix(e.idleReason, needsInputReasonPrefix)
}

// endServerReasonLocked takes entry off a reason the server gave it while
// it had no sandbox or VM to run: to the question its agent asked and no
// person's message has answered since, shown as parkIdleReportLocked shows
// one, to its provider's refusals, or to no reason. Its sandbox or VM runs again, so a hold of its
// start ends. The caller holds s.mu.
func (s *Scheduler) endServerReasonLocked(ctx context.Context, entry *supervised) error {
	reason := ""
	switch {
	case entry.refusedStop():
		reason = entry.refusedReason()
	case entry.asks() && !entry.idleReportAt.Before(entry.answeredAt):
		reason = entry.idleReason
		if !entry.idleShown {
			entry.idleShown = true
			if err := s.writeSidecar(entry.sidecar()); err != nil {
				entry.idleShown = false
				return fmt.Errorf("scheduler: persist the question shown again: %w", err)
			}
		}
	}
	return s.transitionOutcomeLocked(ctx, entry.runID, entry.workspaceID, entry.status, domain.RunNeedsAttention, reason, "", causeStarted)
}

// promptTaken records that the server took a person's message for run's
// agent at sent, which answers a question the agent asked, or reopens a
// success it reported, before then.
func (s *Scheduler) promptTaken(run domain.RunID, sent time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || !entry.asks() && entry.idleReason != reportedSuccessReason || !entry.idleReportAt.Before(sent) {
		return
	}
	entry.answeredAt = sent
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: record the answer to the agent's question", "run", run, "error", err)
	}
}

// outcomeDue reports whether the agent's state settles the pending outcome.
// A question can show while background tasks continue. An interruption is
// not a clean turn end, but must not hide an outstanding request for help.
// A stopped timer shows after a cancelled turn too, as nothing else wakes
// the run. The caller must hold s.mu.
func (e *supervised) outcomeDue(report agentstatus.Report) bool {
	if report.State == agentstatus.Idle && e.idleReason == domain.TimerLoopReason &&
		(report.Reason == acpInterruptedReason || report.Reason == acpCancelledReason) {
		return true
	}
	if report.State == agentstatus.Idle && report.Reason == acpInterruptedReason {
		return strings.HasPrefix(e.idleReason, blockedReasonPrefix) ||
			(e.asks() && !e.idleReportAt.Before(e.answeredAt))
	}
	return turnEnd(report) || (e.betweenTurns && backgroundWork(report) && e.asks())
}

// outcomeHeld reports whether a shown question or success outranks the
// agent's work. Background tasks and turns the agent or its mail start go
// on under a question in an Enhanced run until a member's message reaches
// the agent (answerReached); a Standard run's next working report is the
// answer, unless mail started that turn (serverTurn). Under a success they
// go on in either until something reopens it (reopened). submitted is when a
// member last submitted a line in the terminal (submittedLine). The caller
// must hold s.mu.
func (e *supervised) outcomeHeld(report agentstatus.Report, submitted time.Time) bool {
	return report.State == agentstatus.Working &&
		(e.idleShown && e.asks() && (e.launchMode == domain.LaunchACP || e.serverTurn) || e.successKept(submitted))
}

// successKept reports whether a shown success stands. The caller must hold
// s.mu.
func (e *supervised) successKept(submitted time.Time) bool {
	return e.idleShown && e.idleReason == reportedSuccessReason && !e.reopened(submitted)
}

// asksInTerminal reports an attached app-server's turn that waits for a
// member's answer in its terminal. The caller must hold s.mu.
func (e *supervised) asksInTerminal() bool {
	return e.agentReport.State == agentstatus.Idle && e.agentReport.Reason == appServerAskingReason
}

// dialogOpen reports whether the terminal shows a question or an approval,
// which takes the next Enter. The caller must hold s.mu.
func (e *supervised) dialogOpen() bool {
	return e.atPrompt() || e.asksInTerminal()
}

// submittedLine is when a member last submitted a line that answers no
// dialog, from submitted, when they last pressed Enter in the terminal. The
// caller must hold s.mu.
func (e *supervised) submittedLine(submitted time.Time) time.Time {
	if e.dialogOpen() || !submitted.After(e.dialogAt) {
		return e.lineAt
	}
	return submitted
}

// seeLine is submittedLine for a report that arrived at read, just after
// submitted was read, and keeps what it saw. The caller must hold s.mu, and
// call it before the report closes the dialog it may answer.
func (e *supervised) seeLine(submitted, read time.Time) time.Time {
	if e.dialogOpen() {
		e.dialogAt = read
	} else {
		e.lineAt = e.submittedLine(submitted)
	}
	return e.submittedLine(submitted)
}

// reopened reports whether work reached the agent after it reported the
// run's outcome: a member's message, mail that reopens a success (Reopen),
// or a line a member submitted in a Standard run's terminal. The caller must
// hold s.mu.
func (e *supervised) reopened(submitted time.Time) bool {
	return e.idleReportAt.Before(e.answeredAt) || e.launchMode == domain.LaunchTUI && e.idleReportAt.Before(submitted)
}

// promptWaits reports whether the turn that starts now may be for a
// member's prompt that waited behind the turn before it. A turn of an
// attached app-server that the server did not start always is. Elsewhere it
// may be for a message the server typed or a line submitted since the last
// turn start, and after a restart, which forgets lines, for any but a
// notice's: work a person asked for is never left under a success, though a
// turn of the agent's own can then show as work. submitted is as for
// outcomeHeld. The caller must hold s.mu.
func (e *supervised) promptWaits(submitted time.Time) bool {
	switch {
	case e.appServer:
		return !e.serverTurn
	case e.launchMode != domain.LaunchTUI:
		return false
	}
	return submitted.After(e.turnStartedAt) || e.injectedAt.After(e.turnStartedAt) ||
		e.promptsLost && !e.noticeAt.After(e.turnStartedAt)
}

// KeepSuccess records that mail which leaves run's reported success
// standing reached a Standard run's agent at the given time
// (coord.Config.KeepSuccess).
func (s *Scheduler) KeepSuccess(run domain.RunID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.launchMode != domain.LaunchTUI || entry.idleReason != reportedSuccessReason {
		return nil
	}
	entry.noticeAt, entry.noticeSeen = at, at
	if entry.reporter != harness.ReporterFull {
		entry.turnStartedAt = at
	}
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		return fmt.Errorf("scheduler: keep the success of %s: %w", run, err)
	}
	return nil
}

// turnUnderSuccessLocked reports whether e's agent is in a turn, or waits
// for an answer in one, while the run still shows a success: what the run
// shows says nothing of it. The turn a notice starts in an agent that
// reports no turn starts counts until it was silent for a stall threshold.
// Caller holds s.mu.
func (s *Scheduler) turnUnderSuccessLocked(e *supervised) bool {
	if !e.idleShown || e.idleReason != reportedSuccessReason {
		return false
	}
	return e.agentReport.State == agentstatus.Working || e.asksInTerminal() ||
		e.reporter != harness.ReporterFull && e.noticeAt.After(e.idleReportAt) && time.Since(e.noticeSeen) < s.cfg.StallThreshold
}

// worksUnderSuccessLocked is turnUnderSuccessLocked, or work was just
// handed to e's agent and the run shows the success until the agent takes
// it up. Caller holds s.mu.
func (s *Scheduler) worksUnderSuccessLocked(e *supervised) bool {
	return s.turnUnderSuccessLocked(e) ||
		e.reason == reportedSuccessReason && e.idleReason == "" && time.Since(e.answeredAt) < s.cfg.StallThreshold
}

// noticeExplains reports whether activity of a Standard run whose agent
// reports no turn starts is a notice's turn: it followed the notice with
// nothing since that reopens the run and no silence longer than quiet. The caller must
// hold s.mu.
func (e *supervised) noticeExplains(activity, submitted time.Time, quiet time.Duration) bool {
	if !e.noticeAt.After(e.idleReportAt) || !e.noticeAt.After(e.answeredAt) || !e.noticeAt.After(submitted) || !e.noticeAt.After(e.injectedAt) || activity.Sub(e.noticeSeen) > quiet {
		return false
	}
	if activity.After(e.noticeSeen) {
		e.noticeSeen = activity
	}
	return true
}

// Reopen sets run's reported success aside for mail that asks it for work,
// handed to its agent at sent (coord.Config.Reopen).
func (s *Scheduler) Reopen(run domain.RunID, sent time.Time) error {
	s.mu.Lock()
	entry := s.runs[run]
	success := entry != nil && entry.idleReason == reportedSuccessReason
	s.mu.Unlock()
	if !success {
		return nil
	}
	return s.answerReached(run, sent)
}

// answerReached clears the run's question, or its stopped timer, once a
// member's message sent after it was reported reached the agent, whether or
// not it shows yet, and returns a run working under a shown question to
// running. A question asked after the message was sent stays. It clears a
// reported success the same way, but one reported in the turn in flight
// still shows at its end: a message that turn took leaves it, and one it
// did not take starts a turn that clears it (outcomeHeld). The outcome
// stays cleared when persisting that fails: the agent has the message, and
// the next sidecar write or agent report repairs the rest.
func (s *Scheduler) answerReached(run domain.RunID, sent time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	success := entry != nil && entry.idleReason == reportedSuccessReason
	if entry == nil || !entry.asks() && entry.idleReason != domain.TimerLoopReason && !success || !entry.idleReportAt.Before(sent) {
		return nil
	}
	shown := entry.idleShown
	if success {
		entry.answeredAt = sent
		if !shown && !entry.idleReportAt.Before(entry.turnStartedAt) {
			if err := s.writeSidecar(entry.sidecar()); err != nil {
				return fmt.Errorf("scheduler: persist the message that reopens %s: %w", run, err)
			}
			return nil
		}
	}
	entry.idleReason, entry.idleShown = "", false
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		return fmt.Errorf("scheduler: persist the answered outcome of %s: %w", run, err)
	}
	if !shown || entry.status != domain.RunNeedsAttention || entry.agentReport.State != agentstatus.Working {
		return nil
	}
	reason := agentstatus.ReasonResumed
	if backgroundWork(entry.agentReport) {
		reason = entry.agentReport.Reason
	}
	if err := s.transitionLocked(s.superCtx, run, entry.workspaceID, entry.status, domain.RunRunning, reason, ""); err != nil {
		return fmt.Errorf("scheduler: resume the answered session %s: %w", run, err)
	}
	entry.parkedAt, entry.postParkActivity = time.Time{}, time.Time{}
	return nil
}

// inputAnswered marks run's open needs-input question superseded, with the
// questions setting on, once a working report cleared the question it
// showed: an answer typed into a Standard run's terminal reaches no server
// method, and a session that then ends must not list it as unanswered.
func (s *Scheduler) inputAnswered(ctx context.Context, run domain.RunID, ws domain.WorkspaceID) error {
	questions, ok := s.cfg.Store.(store.QuestionStore)
	if !ok {
		return nil
	}
	w, err := s.cfg.Store.GetWorkspace(ctx, ws)
	if err != nil {
		return fmt.Errorf("scheduler: read the workspace of answered session %s: %w", run, err)
	}
	if !w.Questions {
		return nil
	}
	closed, err := questions.SupersedeNeedsInputQuestions(ctx, run, "")
	if err != nil {
		return fmt.Errorf("scheduler: settle the answered question of %s: %w", run, err)
	}
	for _, q := range closed {
		if _, err = s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: q.WorkspaceID, RunID: q.RunID,
			Payload: events.RunQuestionPayload{QuestionID: q.ID, State: q.State}}); err != nil {
			return fmt.Errorf("scheduler: announce the answered question %s: %w", q.ID, err)
		}
	}
	return nil
}

// turnEnded must be called with s.mu held.
func (e *supervised) turnEnded() bool {
	return turnEnd(e.agentReport)
}

// turnEnd excludes an idle report for a failed turn, which parks the run
// with its own reason.
func turnEnd(report agentstatus.Report) bool {
	return report.State == agentstatus.Idle && report.Reason == agentstatus.ReasonIdle
}

// finishReported ends an armed run as its report says, through the end job.
// A human close, a kill, or a process exit that got there first decides
// the run instead.
func (s *Scheduler) finishReported(entry *supervised) {
	defer s.wg.Done()
	if err := s.finishReportedNow(entry); err != nil {
		slog.Warn("scheduler: finish reported run", "run", entry.runID, "error", err)
	}
	s.mu.Lock()
	entry.reportFinishing = false
	s.mu.Unlock()
}

// finishReportedNow starts the end of entry's run with its reported
// outcome. A refused end restarts reportFinishDeadline so the retry waits
// for it rather than every poll.
func (s *Scheduler) finishReportedNow(entry *supervised) error {
	s.mu.Lock()
	outcome := entry.reported
	if s.runs[entry.runID] != entry || outcome == "" || entry.finalizing || entry.killRequested || entry.destroyPending {
		s.mu.Unlock()
		return nil
	}
	if entry.status.Terminal() {
		entry.reported = ""
		err := s.writeSidecar(entry.sidecar())
		if err != nil {
			entry.reported = outcome
			err = fmt.Errorf("persist cleared reported outcome: %w", err)
		}
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	spec := reportedClose(outcome)
	_, err := s.startEnd(entry, endIntent{Outcome: outcome, Reason: spec.reason, Cause: causeReported, Prefix: commitPrefix(outcome)}, nil)
	if err != nil && !errors.Is(err, errRecordGone) {
		s.mu.Lock()
		entry.reportedAt = time.Now().UTC()
		s.mu.Unlock()
		return fmt.Errorf("close with reported %s: %w", outcome, err)
	}
	return nil
}
