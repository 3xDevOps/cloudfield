package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// RunWaits keeps the conditions a run waits on. Satisfied by
// *watch.Service.
type RunWaits interface {
	EndRunWaits(ctx context.Context, run domain.RunID, cause string, before time.Time) error
	// PersonPrompted is told that a person's prompt reaches run, and returns
	// the line that tells the agent which waits it leaves held, or "".
	PersonPrompted(ctx context.Context, run domain.RunID) (string, error)
	// TerminalExited is told that the command of one of run's terminals
	// exited. It does not block.
	TerminalExited(run domain.RunID)
}

// UseRunWaits has a relaunch cancel the run's wait conditions, a person's
// prompt name them to the agent, and a terminal's exit read the ones on it.
func (s *Scheduler) UseRunWaits(w RunWaits) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waits = w
}

// endRunWaits cancels the conditions run registered before now, so ones
// it registers in answer to what follows stay.
func (s *Scheduler) endRunWaits(ctx context.Context, run domain.RunID, cause string) error {
	s.mu.Lock()
	w := s.waits
	s.mu.Unlock()
	if w == nil {
		return nil
	}
	if err := w.EndRunWaits(ctx, run, cause, time.Now()); err != nil {
		return fmt.Errorf("scheduler: cancel run %s's wait conditions: %w", run, err)
	}
	return nil
}

// withWaits is a person's prompt to run with the line that names the waits it
// leaves held. A prompt that starts with / or ! goes without: the agent's
// program would read the line as part of the command.
func (s *Scheduler) withWaits(ctx context.Context, run domain.RunID, prompt domain.AgentPrompt) domain.AgentPrompt {
	s.mu.Lock()
	w := s.waits
	s.mu.Unlock()
	if w == nil {
		return prompt
	}
	line, err := w.PersonPrompted(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read the waits a prompt leaves held; the agent is not told of them", "run", run, "error", err)
	}
	if !strings.HasPrefix(prompt.Text, "/") && !strings.HasPrefix(prompt.Text, "!") {
		prompt.Note = line
	}
	return prompt
}

// WaitTerminal is run's terminal name as a wait on its exit reads it, or
// store.ErrNotFound. A paused or sleeping run is left alone.
func (s *Scheduler) WaitTerminal(ctx context.Context, run domain.RunID, name string) (protocol.WaitTerminal, error) {
	lock := s.lockForShell(run)
	for !lock.TryLock() {
		select {
		case <-ctx.Done():
			return protocol.WaitTerminal{}, fmt.Errorf("scheduler: wait for run %s's terminals: %w", run, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer lock.Unlock()
	s.mu.Lock()
	entry := s.runs[run]
	held := entry != nil && (entry.paused || entry.sleeping || !entry.asleepSince.IsZero())
	s.mu.Unlock()
	set, err := s.loadRunTerminalsLocked(ctx, run)
	if err != nil {
		return protocol.WaitTerminal{}, fmt.Errorf("scheduler: read run %s's terminals: %w", run, err)
	}
	terminal := set.Terminals[name]
	if terminal == nil {
		return protocol.WaitTerminal{}, fmt.Errorf("scheduler: run %s's terminal %s: %w", run, name, store.ErrNotFound)
	}
	if !held {
		if err = s.refreshRunTerminalLocked(ctx, run, set, terminal); err != nil {
			return protocol.WaitTerminal{}, fmt.Errorf("scheduler: read run %s's terminal %s: %w", run, name, err)
		}
	}
	return protocol.WaitTerminal{Incarnation: terminal.Incarnation, Command: terminal.Command, StartedAt: terminal.StartedAt,
		Process: terminalDescription(terminal).Process, Held: held}, nil
}

// exitRecordWait is how long announceTerminalExit waits for a terminal's
// exec to end after its keeper reported the command's exit.
const exitRecordWait = 10 * time.Second

// announceTerminalExit tells the run's waits once client's command exited
// and exec has the exit status. It returns when the attachment ends.
func (s *Scheduler) announceTerminalExit(run domain.RunID, client *acpkeeper.TermClient, exec runtime.ManagedExec) {
	<-client.Done()
	if client.Exit() == nil {
		return
	}
	s.mu.Lock()
	w := s.waits
	s.mu.Unlock()
	if w == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.superCtx, exitRecordWait)
	defer cancel()
	if _, err := exec.Wait(ctx); err != nil {
		slog.Warn("scheduler: read the exit of a terminal; a wait on it reads it again within a minute", "run", run, "error", err)
		return
	}
	w.TerminalExited(run)
}

// waitsOnTerminal reports whether run waits on the exit of a command in one
// of its terminals: a sleep would stop or freeze what it waits for. A wait
// whose terminal could not be read for unreadBound holds nothing awake.
func (s *Scheduler) waitsOnTerminal(run domain.RunID) bool {
	if s.cfg.WaitConditions == nil {
		return false
	}
	conditions, err := s.cfg.WaitConditions.RunWaits(s.superCtx, run)
	if err != nil {
		slog.Warn("scheduler: keep a session awake whose wait conditions could not be read", "run", run, "error", err)
		return true
	}
	now := time.Now().UTC()
	return slices.ContainsFunc(conditions, func(c WaitCondition) bool {
		return c.Kind == protocol.WaitKindTerminalExited && c.State == waitPending && !unreadable(c, now)
	})
}
