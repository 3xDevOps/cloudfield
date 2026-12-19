package scheduler

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TerminalExit is how one start of a session's terminal stands for a wait
// on its command's exit. Known is false when the session has no terminal by
// that name at that incarnation. An ended command with no ExitCode lost its
// exit status, and Reason says how.
type TerminalExit struct {
	Known    bool
	Ended    bool
	ExitCode *int
	Stopped  bool
	Reason   string
}

// errRecovering refuses a read of a terminal before the sessions a restart
// left are reconciled: until then a missing exec proves nothing.
var errRecovering = errors.New("scheduler: the server is still recovering its sessions")

// DevelopmentTerminalExit reads whether the command of run's terminal id,
// started as incarnation, still runs. A paused session's terminal is
// reported as it was last read: nothing in it can exit while it is frozen.
func (s *Scheduler) DevelopmentTerminalExit(ctx context.Context, run domain.RunID, id, incarnation string) (TerminalExit, error) {
	select {
	case <-s.recoveryReady:
	default:
		return TerminalExit{}, errRecovering
	}
	lock := s.lockForShell(run)
	lock.Lock()
	defer lock.Unlock()
	set, err := s.loadRunTerminalsLocked(ctx, run)
	if err != nil {
		return TerminalExit{}, err
	}
	terminal := set.Terminals[id]
	if terminal == nil || terminal.Incarnation != incarnation {
		return TerminalExit{}, nil
	}
	s.mu.Lock()
	entry := s.runs[run]
	paused := entry != nil && entry.paused
	s.mu.Unlock()
	if !paused {
		if err := s.refreshRunTerminalLocked(ctx, run, set, terminal); err != nil {
			return TerminalExit{}, err
		}
	}
	out := TerminalExit{Known: true}
	switch {
	case terminal.State.Exited && terminal.State.ExitCode != nil:
		code := *terminal.State.ExitCode
		out.Ended, out.ExitCode, out.Stopped = true, &code, terminal.Stopped
	case terminalEnded(terminal) || terminal.Lost:
		out.Ended, out.Reason = true, terminal.Unavailable
	}
	return out, nil
}
