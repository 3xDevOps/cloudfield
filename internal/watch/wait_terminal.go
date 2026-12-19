package watch

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// waitTerminalPoll reads a running terminal again when no event of its run
// arrived.
const waitTerminalPoll = 10 * time.Second

// TerminalExit is how one start of a run's terminal stands. Known is false
// when the run has no terminal by that name at that incarnation. An ended
// command with no ExitCode lost its exit status, and Reason says how, in
// the server's words.
type TerminalExit struct {
	Known    bool
	Ended    bool
	ExitCode *int
	Stopped  bool
	Reason   string
}

// Terminals reads a run's terminals. An error is a read that failed and
// says nothing about the command.
type Terminals interface {
	TerminalExit(ctx context.Context, run domain.RunID, terminal, incarnation string) (TerminalExit, error)
}

// UseTerminals enables the terminal_exit condition. Call it before Start.
func (s *Service) UseTerminals(t Terminals) { s.terminals = t }

// HoldsAwake reports whether run waits on the exit of a terminal whose
// command still runs: the session stays awake, with its slot, until then.
func (s *Service) HoldsAwake(ctx context.Context, run domain.RunID) (bool, error) {
	if s.terminals == nil {
		return false, nil
	}
	return s.store.RunAwaitsTerminal(ctx, run)
}

// terminalWaitKnown refuses a wait on a terminal owner does not have.
func (s *Service) terminalWaitKnown(ctx context.Context, owner *domain.Run, spec protocol.WaitSpec) error {
	if s.terminals == nil {
		return invalid("until %q: this server does not wait on a terminal's exit (terminal-waits is off)", spec.Spec)
	}
	exit, err := s.terminals.TerminalExit(ctx, owner.ID, spec.TerminalID, spec.Incarnation)
	if err != nil {
		return fmt.Errorf("until %q: read terminal %s: %w", spec.Spec, spec.TerminalID, err)
	}
	if !exit.Known {
		return invalid("until %q: this session has no terminal %s at that incarnation; list its terminals and name one as it stands", spec.Spec, spec.TerminalID)
	}
	return nil
}

func (s *Service) readWaitTerminal(ctx context.Context, w *store.RunWait, now time.Time) (waitReading, error) {
	r := waitReading{link: RunLink(w.OwnerRunID), next: now.Add(waitTerminalPoll)}
	spec, err := protocol.ParseWaitSpec(w.Spec)
	if err != nil {
		return r, fmt.Errorf("%w: %v", errWaitUnreadable, err)
	}
	if s.terminals == nil {
		return r, fmt.Errorf("%w: this server no longer waits on a terminal's exit (terminal-waits is off)", errWaitUnreadable)
	}
	exit, err := s.terminals.TerminalExit(ctx, w.OwnerRunID, spec.TerminalID, spec.Incarnation)
	if err != nil {
		return r, fmt.Errorf("read terminal %s: %w", spec.TerminalID, err)
	}
	name := "terminal " + spec.TerminalID
	if exit.Known && !exit.Ended {
		r.observed.TerminalState = "running"
		r.summary = name + " is running"
		return r, nil
	}
	r.done, r.state, r.observed.ExitCode = true, protocol.WaitResolved, exit.ExitCode
	switch {
	case !exit.Known:
		r.outcome, r.summary = "lost", name+" no longer exists at that incarnation, so its command's exit status is lost"
	case exit.ExitCode == nil:
		r.outcome, r.summary, r.detail = "lost", name+" ended and left no exit status", exit.Reason
	case exit.Stopped:
		r.outcome, r.summary = "stopped", name+" was stopped; its command ended with exit code "+strconv.Itoa(*exit.ExitCode)
	default:
		r.outcome, r.summary = "exited", name+" exited with code "+strconv.Itoa(*exit.ExitCode)
	}
	r.observed.TerminalState = r.outcome
	r.observation = r.outcome + "@" + spec.Incarnation
	if exit.ExitCode != nil {
		r.observation = r.outcome + ":" + strconv.Itoa(*exit.ExitCode) + "@" + spec.Incarnation
	}
	return r, nil
}
