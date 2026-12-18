package scheduler

import (
	"context"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	// unscopedSandboxReason is why a sandbox planned before scoped sessions
	// were turned on is released as it sleeps and never woken.
	unscopedSandboxReason = "this session's sandbox was built before scoped sessions were turned on and mounts the whole home, so it is released and not woken; message the session again once its sandbox is released"
	stoppedAtMarkNote     = "Stopped this idle session's VM and kept its disks: the processes it ran have stopped, and it starts again from its disk when it next wakes"
	stoppedFailedWakeNote = "Stopped this session's VM, whose wake failed, and kept its disks: the processes it ran have stopped, and it starts again from its disk when it next wakes"
)

// staysPausedLocked reports whether a scoped session's VM stays paused in
// memory past its stop mark: a stop would lose the conversation of an agent
// that does not resume one or has recorded none to resume, or the request a
// person has yet to answer.
// Caller holds s.mu.
func (s *Scheduler) staysPausedLocked(e *supervised) bool {
	conversation := e.agentSessionID != "" && (e.launchMode != domain.LaunchTUI || domain.ValidAgentSessionID(e.agentSessionID))
	return !s.resumes(e.harness) || !conversation || len(e.pendingInputs) > 0 || len(e.sudo) > 0
}

// pauseRecoveredAsleep pauses in memory the running VM of a scoped session
// recovery adopted asleep, where an unscoped one is saved to disk: no
// memory of a scoped session is written there. One a server left frozen
// stays frozen. The stop mark then stops it as it does any paused VM.
// Caller holds entry.lifecycleMu.
func (s *Scheduler) pauseRecoveredAsleep(ctx context.Context, entry *supervised, cid runtime.ID, frozen bool) {
	halted := false
	if vms, ok := s.cfg.Runtime.(runtime.HaltRuntime); ok && !frozen {
		err := vms.Halt(ctx, cid)
		if err != nil {
			slog.Warn("scheduler: pause a sleeping session's VM; it stays running", "run", entry.runID, "error", err)
		}
		halted = err == nil
	}
	s.mu.Lock()
	entry.asleepRunning, entry.asleepHalted = true, halted
	s.mu.Unlock()
	s.publishSleep(entry)
}
