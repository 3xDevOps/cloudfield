package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
)

// heldStopGrace is how long a Standard turn whose stop was held may go
// without a working report or terminal output before Cloudfield applies the stop
// itself: the reminder may not have reached the agent, leaving it stopped
// with nothing reported.
var heldStopGrace = time.Minute

// HoldTurnEnd returns the reminder for the turn run's agent is ending when
// it owes a report: the run takes reports, and none arrived since the turn
// started. It holds each turn at most once, so the caller asks the agent for
// the report once, and returns "" otherwise. A Background run is never
// held: its turn end finishes it. message is the agent's last message at a
// Standard run's stop, which the turn's end forwards to a parent in place
// of the reminded continuation's.
func (s *Scheduler) HoldTurnEnd(ctx context.Context, run domain.RunID, message string) (string, error) {
	c := s.coordinationSeam()
	submitted := s.cfg.PTY.Submitted(ptyhost.RunSession(run))
	s.mu.Lock()
	entry := s.runs[run]
	if c == nil || !c.enabled || entry == nil || !entry.reportOwed(submitted) {
		s.mu.Unlock()
		return "", nil
	}
	started, wake := entry.turnStartedAt, entry.launchMode == domain.LaunchACP || entry.idleWake
	s.mu.Unlock()
	last, err := s.cfg.Store.LastCoordReportAt(ctx, run)
	if err != nil {
		return "", fmt.Errorf("scheduler: hold the turn end of %s: %w", run, err)
	}
	if !last.Before(started) {
		return "", nil
	}
	reminder := coordhooks.ReportReminder(s.runGuide(ctx, run, false, wake))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[run] != entry || !entry.turnStartedAt.Equal(started) || !entry.reportOwed(submitted) {
		return "", nil
	}
	entry.reportAsked = started
	if entry.launchMode == domain.LaunchTUI {
		entry.stopHeld, entry.heldMessage = true, message
		heldAt := time.Now().UTC()
		time.AfterFunc(heldStopGrace, func() { s.applyHeldStop(entry, started, heldAt) })
	}
	return reminder, nil
}

// applyHeldStop ends a held Standard turn that reported no work since
// heldAt and whose terminal stayed quiet for heldStopGrace: an agent can
// think or write for longer than that without a report, but not without
// output.
func (s *Scheduler) applyHeldStop(entry *supervised, started, heldAt time.Time) {
	quiet := func(e *supervised) bool {
		return e == entry && e.turnStartedAt.Equal(started) && e.reportAsked.Equal(started) &&
			e.agentReport.State == agentstatus.Working && !e.lastWorking.After(heldAt)
	}
	s.mu.Lock()
	held := quiet(s.runs[entry.runID])
	s.mu.Unlock()
	if !held || s.superCtx.Err() != nil {
		return
	}
	if output := s.driver(false).LastActivity(entry.runID); time.Since(output) < heldStopGrace {
		time.AfterFunc(heldStopGrace-time.Since(output), func() { s.applyHeldStop(entry, started, heldAt) })
		return
	}
	if _, err := s.applyAgentReportIf(s.superCtx, entry.runID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}, quiet); err != nil {
		slog.Warn("scheduler: end a held turn that went quiet", "run", entry.runID, "error", err)
	}
}

// reportOwed reports whether the run's current turn may be held for its
// report. A pending request already waits on a member, and a turn under a
// success nothing reopened owes none. A Standard run is
// never held twice in a row: Claude Code can report the continuation of a
// held stop as a new turn. submitted is as for recordIdleReportLocked. The
// caller must hold s.mu.
func (e *supervised) reportOwed(submitted time.Time) bool {
	return e.coordDir != "" && e.launchMode.Interactive() && !e.turnStartedAt.IsZero() && !e.reportAsked.Equal(e.turnStartedAt) && !e.stopHeld &&
		!e.successKept(e.submittedLine(submitted)) &&
		(e.status == domain.RunRunning || e.status == domain.RunNeedsAttention) && e.reported == "" && !e.atPrompt() && !e.refusedStop() &&
		!e.killRequested && !e.finalizing && !e.destroyPending && !e.exitObserved
}
