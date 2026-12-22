package scheduler

import (
	"context"
	"log/slog"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// terminalFailure is the last terminal of a run the server failed to
// handle, and the reason the run shows for it.
type terminalFailure struct {
	generation uint64
	reason     string
}

// TerminalFailed shows run as needing a person, because the server ended
// its terminal of that generation when it failed to handle it. A run that
// still starts shows it once it is live. A run that shows another reason a
// person must act on keeps that one, and an end under way says itself what
// became of the run.
func (s *Scheduler) TerminalFailed(run domain.RunID, generation uint64, failure error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || generation != s.cfg.PTY.SessionGeneration(ptyhost.RunSession(run)) {
		return
	}
	entry.terminalFailure = terminalFailure{generation, domain.TerminalFailedReasonPrefix + failure.Error()}
	reason := s.terminalFailureLocked(entry)
	asks := humanReason(entry.reason) && !strings.HasPrefix(entry.reason, domain.TerminalFailedReasonPrefix)
	if reason == "" || !entry.status.Live() || entry.end != nil || asks {
		return
	}
	if err := s.transitionLocked(context.Background(), run, entry.workspaceID, entry.status, domain.RunNeedsAttention, reason, ""); err != nil {
		slog.Error("scheduler: show a session whose terminal failed", "run", run, "error", err)
	}
}

// terminalFailureLocked is the reason entry shows while its terminal is one
// the server failed to handle. It is empty once another terminal replaced
// that one, and for a run whose conversation is beside its terminal
// (acpDriver). Caller holds s.mu.
func (s *Scheduler) terminalFailureLocked(entry *supervised) string {
	if entry == nil || entry.terminalFailure.reason == "" || entry.acp && !entry.appServer ||
		s.cfg.PTY.SessionGeneration(ptyhost.RunSession(entry.runID)) != entry.terminalFailure.generation {
		return ""
	}
	return entry.terminalFailure.reason
}
