package scheduler

import (
	"context"
	"io"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// unhandledPart is a part of a session the server failed to handle, as a
// person reads it.
type unhandledPart struct {
	part string
	err  error
}

func (u unhandledPart) Error() string {
	return domain.UnhandledReasonPrefix + u.part + ": " + u.err.Error()
}

func (u unhandledPart) Unwrap() error { return u.err }

func unhandledError(part string, err error) error { return unhandledPart{part, err} }

// SessionUnhandled shows run, a part of which the server failed to handle,
// as needing a person. An end under way says what became of it itself.
func (s *Scheduler) SessionUnhandled(run domain.RunID, part string, failure error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.end != nil || entry.status != domain.RunRunning && entry.status != domain.RunNeedsAttention {
		return
	}
	if err := s.transitionLocked(context.Background(), run, entry.workspaceID, entry.status, domain.RunNeedsAttention, unhandledError(part, failure).Error(), ""); err != nil {
		slog.Error("scheduler: show a session the server failed to handle", "run", run, "error", err)
	}
}

// goHandle is goMove for work of run alone: its failure is shown on run, as
// one to handle part of it.
func (s *Scheduler) goHandle(work string, run domain.RunID, part string, f func()) {
	s.goMove(func() { s.handle(work, run, part, f) })
}

func (s *Scheduler) handle(work string, run domain.RunID, part string, f func()) {
	contain.Run(work, string(run), f, func(err error) { s.SessionUnhandled(run, part, err) })
}

// endUnhandled ends entry's session, whose exit the server failed to
// handle, as failed. An end it recorded before goes on instead.
func (s *Scheduler) endUnhandled(entry *supervised, failure error) {
	s.mu.Lock()
	live := s.runs[entry.runID] == entry
	if live {
		entry.finalizing, entry.moving, entry.moveFrom = true, false, ""
		if entry.end == nil {
			entry.end = &endIntent{
				Kind: endKindEnding, Step: protocol.SandboxStepSave,
				Outcome: domain.RunFailed, Reason: unhandledError("end", failure).Error(), Prefix: commitPrefix(domain.RunFailed),
			}
			if err := s.writeSidecar(entry.sidecar()); err != nil {
				slog.Warn("scheduler: record the end of a session the server failed to handle", "run", entry.runID, "error", err)
			}
		}
	}
	s.mu.Unlock()
	if live {
		s.runEnd(entry)
	}
}

// endJobFailed leaves entry's end, whose job the server failed to run, to be
// tried again as one with a failed step is. A session nobody closed reads
// as failed meanwhile.
func (s *Scheduler) endJobFailed(entry *supervised, err error) {
	err = unhandledError("end", err)
	s.updateEnd(entry, func(i *endIntent) {
		if i.Kind == endKindEnding && i.Actor == "" && !entry.status.Terminal() {
			i.Outcome, i.Reason, i.Cause = domain.RunFailed, err.Error(), causeUnattended
		}
	})
	s.retryEnd(entry, err)
	s.writeEnd(context.Background(), entry)
}

// copyStderr copies what a program in a sandbox says on stderr to tail, and
// closes the channel it returns once that ended. id is the program's run or
// execution.
func copyStderr(id string, tail *tailBuffer, stderr io.Reader) <-chan struct{} {
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		contain.Run("read a program's stderr", id, func() { _, _ = io.Copy(tail, stderr) }, nil)
	}()
	return copied
}
