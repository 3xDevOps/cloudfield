package scheduler

import (
	"context"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// terminalFailedReason leads the reason of a session whose terminal the
// server failed to handle. The failure follows.
const terminalFailedReason = "Cloudfield could not handle this session's terminal: "

// terminalFailure is the last terminal of a run the server failed to
// handle, and the reason the run shows for it.
type terminalFailure struct {
	generation uint64
	reason     string
}

// TerminalFailed shows run as needing a person, because the server ended
// its terminal of that generation when it failed to handle it. A run that
// still starts shows it once it is live, and an end under way says itself
// what became of the run.
func (s *Scheduler) TerminalFailed(run domain.RunID, generation uint64, failure error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return
	}
	entry.terminalFailure = terminalFailure{generation, terminalFailedReason + failure.Error()}
	reason := s.terminalFailureLocked(entry)
	if reason == "" || !entry.status.Live() || entry.end != nil {
		return
	}
	if err := s.transitionLocked(context.Background(), run, entry.workspaceID, entry.status, domain.RunNeedsAttention, reason, ""); err != nil {
		slog.Error("scheduler: show a session whose terminal failed", "run", run, "error", err)
	}
}

// terminalFailureLocked is the reason entry shows while its terminal is one
// the server failed to handle, and empty once another terminal replaced it.
// Caller holds s.mu.
func (s *Scheduler) terminalFailureLocked(entry *supervised) string {
	if entry == nil || entry.terminalFailure.reason == "" ||
		s.cfg.PTY.SessionGeneration(ptyhost.RunSession(entry.runID)) != entry.terminalFailure.generation {
		return ""
	}
	return entry.terminalFailure.reason
}
