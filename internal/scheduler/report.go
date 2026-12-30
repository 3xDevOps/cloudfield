package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
)

// reportWait bounds how long a report waits for its run to leave
// provisioning.
const reportWait = 30 * time.Second

var errProvisioning = errors.New("the session is still provisioning")

// ReportAgentState accepts execution and correlated input independently. An
// input-only report preserves the last execution report, including an idle hold.
// Sidecar persistence precedes any observable change; no input delta is saved as
// the last execution report or replayed on recovery.
//
// Interactive outcomes park without finishing the run. An interruption
// settles only a pending request for a member, not a reported finish.
// Background outcomes instead start their terminal finish.
//
// The agent starts before its launch marks the run running, so a report that
// arrives while the run is provisioning waits for that, up to reportWait.
func (s *Scheduler) ReportAgentState(ctx context.Context, run domain.RunID, report agentstatus.Report) error {
	return s.reportAgentStateIf(ctx, run, report, nil)
}

// reportAgentStateIf is ReportAgentState that applies nothing unless
// current, if set, holds for the run's entry under the same lock.
func (s *Scheduler) reportAgentStateIf(ctx context.Context, run domain.RunID, report agentstatus.Report, current func(*supervised) bool) error {
	if report.UsageLimit {
		if taken, err := s.handleTerminalLimit(ctx, run, report, current); taken {
			return err
		}
	}
	deadline := time.Now().Add(reportWait)
	for {
		newSession, err := s.applyAgentReportIf(ctx, run, report, current)
		if newSession != nil {
			s.recordAgentSession(ctx, newSession)
		}
		if !errors.Is(err, errProvisioning) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// recordAgentSession stores the run's latest reported session, whose cost
// counts from zero. sessionMu keeps a slower write of an older session from
// landing last.
func (s *Scheduler) recordAgentSession(ctx context.Context, entry *supervised) {
	entry.sessionMu.Lock()
	defer entry.sessionMu.Unlock()
	s.mu.Lock()
	session, earlier := entry.agentSessionID, entry.replacedSession
	entry.replacedSession = ""
	s.mu.Unlock()
	if err := s.cfg.Store.SetRunAgentSession(ctx, entry.runID, session); err != nil {
		slog.Warn("scheduler: record the agent's session", "run", entry.runID, "error", err)
		return
	}
	if err := s.cfg.Store.SetRunAgentCost(ctx, entry.runID, 0); err != nil {
		slog.Warn("scheduler: reset the agent's charged cost", "run", entry.runID, "error", err)
	}
	// The record follows the agent, and the timeline keeps what it held.
	if earlier != "" && earlier != session {
		s.publishAgentNote(ctx, entry.workspaceID, entry.runID, "", "the agent's conversation is now "+session+"; the earlier one was "+earlier)
	}
}

// AgentSession records the session a headless run's agent named in its
// output on account, which a print-mode agent reports in no hook, unless a
// move is replacing that agent.
func (s *Scheduler) AgentSession(run domain.RunID, account domain.Account, session string) {
	s.mu.Lock()
	entry := s.runs[run]
	named := entry != nil && entry.launchMode == domain.LaunchHeadless && !entry.acp && !entry.moving && account == entry.account &&
		domain.ValidAgentSessionID(session) && session != entry.agentSessionID
	if named {
		entry.agentSessionID = session
	}
	s.mu.Unlock()
	if named {
		s.recordAgentSession(context.Background(), entry)
	}
}

// applyAgentReport returns the run's entry when its agent reported a new
// session, for the caller to record outside the scheduler lock.
func (s *Scheduler) applyAgentReport(ctx context.Context, run domain.RunID, report agentstatus.Report) (*supervised, error) {
	return s.applyAgentReportIf(ctx, run, report, nil)
}

// applyAgentReportIf is applyAgentReport that applies nothing unless
// current, if set, holds for the run's entry under the same lock.
func (s *Scheduler) applyAgentReportIf(ctx context.Context, run domain.RunID, report agentstatus.Report, current func(*supervised) bool) (*supervised, error) {
	if report.State != agentstatus.Working && report.State != agentstatus.Idle &&
		(report.State != "" || (len(report.InputUpdates) == 0 && !report.Subagent)) {
		return nil, fmt.Errorf("scheduler: invalid agent execution state %q", report.State)
	}
	if err := domain.ValidateRunInputUpdates(report.InputUpdates); err != nil {
		return nil, err
	}
	read := time.Now().UTC()
	submitted := s.cfg.PTY.Submitted(ptyhost.RunSession(run))
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return nil, fmt.Errorf("scheduler: agent status report for %s: the session has no live sandbox", run)
	}
	if current != nil && !current(entry) {
		return nil, nil
	}
	if entry.status == domain.RunProvisioning {
		return nil, fmt.Errorf("scheduler: agent status report for %s: %w", run, errProvisioning)
	}
	// The replacement's agent can report before the move lets the run go.
	if (entry.status != domain.RunRunning && entry.status != domain.RunNeedsAttention) ||
		entry.exitObserved || entry.finalizing && !entry.replacing || entry.destroyPending {
		return nil, fmt.Errorf("scheduler: agent status report for %s: the session is no longer active (%s)", run, entry.status)
	}
	entry.usageReplay = nil
	// The start notice of the turn a stall parked, or of an earlier one, can
	// arrive after the park. It says nothing new, so it neither releases the
	// run nor counts as activity.
	if report.TurnStart && entry.status == domain.RunNeedsAttention && entry.cause == events.CauseStall &&
		!entry.stallTurnAt.IsZero() && !report.StartedAt.IsZero() && !report.StartedAt.After(entry.stallTurnAt) {
		return nil, nil
	}
	if report.Subagent && report.State == "" && len(report.InputUpdates) == 0 {
		entry.lastWorking = time.Now().UTC()
		return nil, nil
	}
	pending, err := reduceRunInputs(entry.pendingInputs, report.InputUpdates)
	if err != nil {
		return nil, err
	}
	inputsChanged := len(report.InputUpdates) != 0 && !slices.Equal(pending, entry.pendingInputs)
	if inputsChanged {
		now := time.Now().UTC()
		switch {
		case entry.inputRestored == nil:
		case entry.inputRestoredUntil.IsZero():
			// The replay begins whenever the adopted session connects.
			entry.inputRestoredUntil = now.Add(inputReplayWindow)
		case !now.Before(entry.inputRestoredUntil):
			entry.inputRestored = nil
		}
		entry.inputOpened = stampInputs(entry.inputOpened, entry.inputRestored, now, entry.pendingInputs, pending)
	}
	submitted = entry.seeLine(submitted, read)
	execution := entry.agentReport
	if report.State != "" {
		execution = agentstatus.Report{State: report.State, Reason: report.Reason, Tools: report.Tools, UsageLimit: report.UsageLimit}
	}
	reportChanged := execution.State != entry.agentReport.State || execution.Reason != entry.agentReport.Reason ||
		execution.Tools != entry.agentReport.Tools || execution.UsageLimit != entry.agentReport.UsageLimit
	finishes := entry.reported != "" && turnEnd(execution) && len(pending) == 0
	reason := report.Reason
	showsIdle, clearsIdle := false, false
	now := time.Now().UTC()
	turnAt := now
	if !report.StartedAt.IsZero() && report.StartedAt.Before(now) {
		turnAt = report.StartedAt.UTC()
	}
	turnStarts := execution.State == agentstatus.Working && (report.TurnStart || entry.agentReport.State != agentstatus.Working)
	held := entry.outcomeHeld(execution, submitted)
	if turnStarts && entry.idleReason == reportedSuccessReason && entry.promptWaits(submitted) {
		held = false
	}
	settled := entry.outcomeDue(execution)
	switch {
	case report.State == agentstatus.Idle && entry.agentReport.State == agentstatus.Working && entry.idleShown &&
		entry.idleReason == reportedSuccessReason && entry.reopened(submitted):
		// A Codex turn takes a line typed into it with no report of its own.
		clearsIdle = true
	case settled && len(pending) == 0 && !finishes && entry.idleReason != "":
		reason = entry.idleReason
		showsIdle = !entry.idleShown
	case report.State == agentstatus.Working && entry.idleShown && !held:
		clearsIdle = true
	case turnStarts && entry.idleReason == reportedSuccessReason && !entry.idleShown &&
		entry.reopened(submitted) && turnAt.After(entry.idleReportAt):
		// The success never showed, or a failed turn hid it, and this turn
		// is new work.
		clearsIdle = true
	case report.State == agentstatus.Idle && !turnEnd(execution) && execution.Reason != appServerAskingReason &&
		entry.waits() && !entry.idleShown:
		// The wait belonged to the turn that just failed or was cut off. A
		// Codex turn waiting on an approval has not ended.
		clearsIdle = true
	}
	reopens := clearsIdle && entry.idleReason == reportedSuccessReason
	// The question already shows; the agent's own idle repeats it.
	repeat := entry.idleShown && reason == entry.idleReason && entry.status == domain.RunNeedsAttention
	asking := report.State == agentstatus.Idle && execution.Reason == appServerAskingReason &&
		entry.idleShown && entry.idleReason == reportedSuccessReason && !clearsIdle
	parks := (report.State == agentstatus.Idle || showsIdle) && !finishes && !repeat && !asking &&
		(entry.status != domain.RunNeedsAttention || reportChanged || showsIdle)
	// Another reason replacing a success or an Enhanced run's question ends
	// its hold on the agent's work; the outcome stays pending and shows again
	// at the next settled turn end.
	unshows := parks && !showsIdle && reason != entry.idleReason && entry.idleShown &&
		(entry.asks() && entry.launchMode == domain.LaunchACP || entry.idleReason == reportedSuccessReason)
	later := entry.laterReport
	if unshows && entry.idleReason == reportedSuccessReason {
		row, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return nil, fmt.Errorf("scheduler: read the review of %s: %w", run, err)
		}
		later = ""
		if row.Review == domain.ReviewLater {
			later = entry.idleReportID
		}
	}
	var oldSidecar sidecar
	persist := inputsChanged || reportChanged || showsIdle || clearsIdle || unshows || turnStarts
	if persist {
		oldSidecar = entry.sidecar()
		next := oldSidecar
		next.AgentState, next.AgentReason = execution.State, execution.Reason
		next.AgentTools, next.AgentUsageLimit = execution.Tools, execution.UsageLimit
		if turnStarts {
			next.TurnStartedAt = &turnAt
		}
		next.PendingInputs = pending
		next.InputOpenedAt = nil
		for _, request := range pending {
			next.InputOpenedAt = append(next.InputOpenedAt, entry.inputOpened[request])
		}
		next.InputPublishPending = entry.inputPublishPending || inputsChanged
		next.InputStartedAt = nil
		if len(pending) != 0 || next.InputPublishPending {
			started := entry.startedAt
			next.InputStartedAt = &started
		}
		if showsIdle {
			next.IdleShown = true
		}
		if unshows {
			next.IdleShown, next.IdleLaterReport = false, later
		}
		if clearsIdle {
			next.IdleReason, next.IdleShown = "", false
			if reopens {
				next.IdleAnsweredAt = &now
			}
		}
		if err := s.writeSidecar(next); err != nil {
			return nil, fmt.Errorf("scheduler: persist agent report: %w", err)
		}
	}

	// The transition derives the run's activity from the state it applies.
	priorReport, priorPending, priorTurn := entry.agentReport, entry.pendingInputs, entry.turnStartedAt
	priorIdle, priorShown, priorAnswered := entry.idleReason, entry.idleShown, entry.answeredAt
	entry.agentReport, entry.pendingInputs = execution, pending
	if turnStarts {
		entry.turnStartedAt, entry.promptsLost = turnAt, false
	}
	switch {
	case showsIdle:
		entry.idleShown = true
	case unshows:
		entry.idleShown, entry.laterReport = false, later
	case clearsIdle:
		entry.idleReason, entry.idleShown = "", false
		if reopens {
			entry.answeredAt = now
		}
	}
	var transitionErr error
	switch {
	case report.State == agentstatus.Idle || showsIdle:
		if parks {
			cause := causeUnattended
			if showsIdle || failedReason(reason) {
				// A failed turn is an outcome to review, like a reported one.
				cause = idleCause(reason)
			}
			transitionErr = s.transitionOutcomeLocked(ctx, run, entry.workspaceID, entry.status,
				domain.RunNeedsAttention, reason, "", cause)
		}
	case report.State == agentstatus.Working && !held:
		// A run working in the background says so in its reason, so the
		// sidebar can show it without the session open.
		resumed := agentstatus.ReasonResumed
		if backgroundWork(execution) {
			resumed = execution.Reason
		}
		if entry.status == domain.RunNeedsAttention ||
			(reportChanged && (backgroundWork(execution) || backgroundWork(priorReport))) {
			transitionErr = s.transitionLocked(ctx, run, entry.workspaceID, entry.status,
				domain.RunRunning, resumed, "")
		}
	}
	if transitionErr != nil {
		entry.agentReport, entry.pendingInputs, entry.turnStartedAt = priorReport, priorPending, priorTurn
		entry.idleReason, entry.idleShown, entry.answeredAt = priorIdle, priorShown, priorAnswered
		if showsIdle {
			// The native boundary is still true when parking its outcome
			// fails. Keep it durable so the poll/recovery path can retry
			// without requiring an idle agent to send another turn end.
			entry.agentReport = execution
			entry.pendingInputs = pending
			entry.inputPublishPending = entry.inputPublishPending || inputsChanged
			entry.parkedAt, entry.postParkActivity = now, time.Time{}
			return nil, errors.Join(transitionErr, s.writeSidecar(entry.sidecar()), s.publishPendingInputLocked(ctx, entry))
		}
		if persist {
			transitionErr = errors.Join(transitionErr, s.writeSidecar(oldSidecar))
		}
		return nil, transitionErr
	}
	if inputsChanged {
		// A restored time serves its request's replay once, and a replay
		// that failed is made again.
		for _, request := range pending {
			delete(entry.inputRestored, request)
		}
	}
	switch report.State {
	case agentstatus.Working:
		if entry.launchMode == domain.LaunchTUI && entry.usageLimit != "" && !entry.moving {
			s.setUsageLimitLocked(entry, "")
		}
		// A repeated working report remains a no-write heartbeat for the stall
		// detector. Native hooks produce no terminal or file activity.
		entry.lastWorking = time.Now().UTC()
		if !held {
			entry.parkedAt, entry.postParkActivity = time.Time{}, time.Time{}
		}
		if turnStarts {
			// A held stop's continuation starts no turn. A prompt does,
			// typed into it or after Esc ended it with no idle report, and
			// that turn's end forwards its own message.
			entry.heldMessage = ""
		}
	case agentstatus.Idle:
		// An Enhanced run's session forwards its own turn ends. A session's
		// end is none: it follows a stop, or a turn cut off with no report.
		// Neither is the idle report of a turn that was cut off, nor one that
		// arrives during a mode switch, which cuts the turn off. A held
		// stop's turn did end, so its message is forwarded even when the
		// reminder's turn is cut off or fails.
		// forwardTurnEnd reads the store, so it runs off s.mu, for the turn
		// that ends here.
		if entry.launchMode == domain.LaunchTUI && entry.switching == "" && priorReport.State == agentstatus.Working &&
			!report.SessionEnd && (entry.heldMessage != "" || turnEnd(execution) && !report.Interrupted) {
			go s.forwardTurnEnd(entry, entry.turnStartedAt, cmp.Or(entry.heldMessage, report.LastMessage))
		}
		if turnEnd(execution) && entry.switching == "" && priorReport.State == agentstatus.Working && !report.SessionEnd {
			s.goNameBranchAtTurnEndLocked(entry)
		}
		entry.stopHeld, entry.heldMessage = false, ""
		if !finishes {
			entry.parkedAt, entry.postParkActivity = time.Now().UTC(), time.Time{}
		}
	}
	entry.agentReport = execution
	if inputsChanged {
		entry.pendingInputs = pending
		entry.inputPublishPending = true
	}
	if showsIdle {
		entry.parkedAt, entry.postParkActivity = time.Now().UTC(), time.Time{}
	}
	if finishes {
		s.startReportedFinishLocked(entry)
	}
	refreshErr := s.refreshActivityLocked(ctx, entry)
	if clearsIdle && strings.HasPrefix(priorIdle, needsInputReasonPrefix) {
		refreshErr = errors.Join(refreshErr, s.inputAnswered(ctx, run, entry.workspaceID))
	}
	var newSession *supervised
	if s.recordReportedSessionLocked(entry, report.SessionID) {
		newSession = entry
	}
	// The end of a move publishes its replacement's requests.
	if entry.finalizing {
		return newSession, refreshErr
	}
	return newSession, errors.Join(refreshErr, s.publishPendingInputLocked(ctx, entry))
}

// recordReportedSessionLocked keeps the latest session a Standard run's agent
// reports and reports whether it is new. An enhanced run's session id comes
// from its session host instead.
func (s *Scheduler) recordReportedSessionLocked(entry *supervised, session string) bool {
	if session == "" || entry.launchMode != domain.LaunchTUI || session == entry.agentSessionID {
		return false
	}
	if b := entry.sideBoundary; b != nil && b.Previous != "" {
		// The replacement has identified itself. The user can now select
		// the old conversation again inside the CLI.
		entry.sideBoundary = &standardSideBoundary{Since: b.Since}
	}
	entry.replacedSession = cmp.Or(entry.replacedSession, entry.agentSessionID)
	entry.agentSessionID, entry.agentCost, entry.agentCostUnknown = session, 0, false
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist the agent's session", "run", entry.runID, "error", err)
	}
	return true
}

// publishPendingInputLocked repairs only an outstanding publication, never an
// ordinary duplicate report. The sidecar is the outbox for the current set;
// later reports supersede it rather than replaying stale deltas.
func (s *Scheduler) publishPendingInputLocked(ctx context.Context, entry *supervised) error {
	if !entry.inputPublishPending {
		return nil
	}
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{
		WorkspaceID: entry.workspaceID,
		RunID:       entry.runID,
		Payload:     events.RunInputPayload{PendingInputs: s.inputsLocked(entry)},
	}); err != nil {
		return fmt.Errorf("scheduler: publish session input: %w", err)
	}
	next := entry.sidecar()
	next.InputPublishPending = false
	if len(next.PendingInputs) == 0 {
		next.InputStartedAt = nil
	}
	if err := s.writeSidecar(next); err != nil {
		return fmt.Errorf("scheduler: acknowledge session input publication: %w", err)
	}
	entry.inputPublishPending = false
	return nil
}

// PendingInputs decorates API snapshots from the current supervised lifetime.
// The caller owns the returned slice; no request can survive a terminal row.
func (s *Scheduler) PendingInputs(run domain.RunID) []domain.RunInputRequest {
	inputs, _ := s.InputState(run)
	return inputs
}

// InputState is PendingInputs and whether the run's needs are held back:
// while it is paused, and from its agent's exit or a move's claim until the
// scheduler writes its row again, nobody can answer and the row can still
// read as needing a member.
func (s *Scheduler) InputState(run domain.RunID) ([]domain.RunInputRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.status.Terminal() {
		return []domain.RunInputRequest{}, false
	}
	held := entry.paused && entry.asleepSince.IsZero() ||
		entry.exitObserved || entry.exitYielded || entry.finalizing || entry.destroyPending
	if entry.exitObserved || entry.destroyPending {
		return []domain.RunInputRequest{}, held
	}
	return s.inputsLocked(entry), held
}

// inputs is a new slice of the run's sudo requests, then its agent's. The
// caller must hold s.mu.
func (e *supervised) inputs() []domain.RunInputRequest {
	out := make([]domain.RunInputRequest, 0, len(e.sudo)+len(e.pendingInputs))
	for _, request := range e.sudo {
		out = append(out, request.input)
	}
	return append(out, e.pendingInputs...)
}

// inputReplayWindow is how long after a restart an adopted Enhanced
// session's replay of its open requests is taken for the requests the
// restart restored.
const inputReplayWindow = 2 * time.Minute

// stampInputs is when each request of current and next opened: one of
// current keeps the time it has, and one new in next opened now, or when
// restored says. It keeps both sets, since the report that brings next can
// still be rolled back to current; a request in neither is forgotten, so
// one that closes and opens again is a new one, as is one a rolled-back
// report brought and a retry brings again.
func stampInputs(opened, restored map[domain.RunInputRequest]time.Time, now time.Time, current, next []domain.RunInputRequest) map[domain.RunInputRequest]time.Time {
	out := make(map[domain.RunInputRequest]time.Time, len(current)+len(next))
	for _, request := range current {
		if at, ok := opened[request]; ok {
			out[request] = at
		}
	}
	for _, request := range next {
		if _, ok := out[request]; ok {
			continue
		}
		out[request] = now
		if at, ok := restored[request]; ok {
			out[request] = at
		}
	}
	return out
}

// InputOpened is when each request PendingInputs returns for run opened.
func (s *Scheduler) InputOpened(run domain.RunID) map[domain.RunInputRequest]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.status.Terminal() || entry.exitObserved || entry.destroyPending ||
		len(entry.sudo)+len(entry.pendingInputs)+len(s.carry[run]) == 0 {
		return nil
	}
	out := make(map[domain.RunInputRequest]time.Time, len(entry.sudo)+len(entry.pendingInputs)+len(s.carry[run]))
	for _, request := range entry.sudo {
		out[request.input] = request.opened
	}
	for _, request := range s.carry[run] {
		out[request.input] = request.opened
	}
	for _, request := range entry.pendingInputs {
		if at, ok := entry.inputOpened[request]; ok {
			out[request] = at
		}
	}
	return out
}

// reduceRunInputs never mutates the stored set. Small bounded sets keep exact
// identity matching simple; canonical order makes replacement order irrelevant.
func reduceRunInputs(current []domain.RunInputRequest, updates []domain.RunInputUpdate) ([]domain.RunInputRequest, error) {
	if len(updates) == 0 {
		return current, nil
	}
	next := slices.Clone(current)
	for _, update := range updates {
		request := domain.RunInputRequest{ID: update.ID, SessionID: update.SessionID, Kind: update.Kind}
		switch update.Operation {
		case "open":
			if !slices.Contains(next, request) {
				next = append(next, request)
			}
		case "close":
			if i := slices.Index(next, request); i >= 0 {
				next = slices.Delete(next, i, i+1)
			}
		case "clear":
			next = slices.DeleteFunc(next, func(request domain.RunInputRequest) bool { return request.SessionID == update.SessionID })
		case "replace":
			next = append(next[:0], update.Requests...)
		}
		slices.SortFunc(next, compareRunInputs)
		next = slices.Compact(next)
		if len(next) > domain.MaxRunInputRequests {
			return nil, fmt.Errorf("scheduler: pending input exceeds %d requests", domain.MaxRunInputRequests)
		}
	}
	return next, nil
}

func compareRunInputs(a, b domain.RunInputRequest) int {
	if order := strings.Compare(a.SessionID, b.SessionID); order != 0 {
		return order
	}
	if order := strings.Compare(a.Kind, b.Kind); order != 0 {
		return order
	}
	return strings.Compare(a.ID, b.ID)
}
