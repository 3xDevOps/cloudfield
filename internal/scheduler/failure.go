package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const sandboxStoppedPrefix = "Sandbox stopped: "

// Save before publishing: a client that sees the note can read the evidence
// even if the session has already reconnected and changed its status again.
func (s *Scheduler) noteInterruption(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, failure runtime.Failure) {
	if err := s.recordInterruption(run, failure); err != nil {
		slog.Warn("scheduler: record interruption", "run", run, "error", err)
	}
	// A guest can write arbitrary text to its own console.
	s.publishAgentNote(ctx, workspace, run, "", "Session interrupted: "+failureText(failure))
}

func failureText(f runtime.Failure) string {
	if f.Evidence == "" {
		return f.Reason
	}
	return f.Reason + "\n" + f.Evidence
}

func (s *Scheduler) sandboxFailure(ctx context.Context, run domain.RunID, cid runtime.ID, code int) runtime.Failure {
	reporter, ok := s.cfg.Runtime.(runtime.FailureReporter)
	if !ok {
		return runtime.Failure{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	failure, err := reporter.SandboxFailure(ctx, cid, code)
	if err != nil {
		slog.Warn("scheduler: read sandbox exit", "run", run, "error", err)
		if failure.Reason == "" {
			failure.Reason = fmt.Sprintf("The runtime reported status %d. The cause is unknown.", code)
			failure.CodeOnly = true
		}
	}
	return failure
}

// The adapter must have stopped, but the checkout's save boot must not
// have started: it would replace the dead guest's serial console.
func (s *Scheduler) sandboxExit(ctx context.Context, entry *supervised, code int) string {
	s.mu.Lock()
	cid, enhanced, interactive := entry.containerID, entry.acp, entry.launchMode.Interactive()
	s.mu.Unlock()
	run := entry.runID
	var failure runtime.Failure
	if code < 0 {
		failure.Reason = "The sandbox disappeared without an exit status. The cause is unknown."
	} else {
		failure = s.sandboxFailure(ctx, run, cid, code)
	}
	if failure.Reason == "" || failure.CodeOnly && !interactive {
		return ""
	}
	// An unreadable or missing sandbox still supersedes the last one.
	if failure.Console == nil {
		failure.Console = []byte{}
	}
	s.noteInterruption(ctx, entry.workspaceID, run, failure)
	if enhanced {
		s.acp.switchNotice(run, "error", "Sandbox stopped", failureText(failure))
	}
	return sandboxStoppedPrefix + failure.Reason
}

// Only a kernel record naming this process identifies the victim. An OOM
// counter can also have advanced because the kernel killed a command.
func (s *Scheduler) agentExitFailure(target oomTarget, exit *acpkeeper.Exit) runtime.Failure {
	if exit == nil {
		return runtime.Failure{Reason: "The agent connection closed. Its exit status is unknown."}
	}
	if exit.Signal == 0 {
		return runtime.Failure{Reason: fmt.Sprintf("The agent exited with code %d.", exit.Code)}
	}
	if vm, ok := s.cfg.Runtime.(interface {
		AgentOOM(context.Context, runtime.ID, int) (runtime.Failure, error)
	}); ok && exit.Signal == 9 && exit.PID > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), oomProbeTimeout)
		defer cancel()
		failure, err := vm.AgentOOM(ctx, target.container, exit.PID)
		if err != nil && !errors.Is(err, runtime.ErrNotFound) {
			slog.Warn("scheduler: read agent memory kill", "run", target.run, "error", err)
		}
		if failure.Reason != "" {
			failure.Reason += " (signal 9)"
			return failure
		}
	}
	return runtime.Failure{Reason: fmt.Sprintf("The agent was killed by signal %d. The cause is unknown.", exit.Signal)}
}
