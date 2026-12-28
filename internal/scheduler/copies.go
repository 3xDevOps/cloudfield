package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"google.golang.org/grpc/codes"
)

// copyCheckTimeout bounds the status check of whether a session's sandbox
// can make working copies.
const copyCheckTimeout = 5 * time.Second

var errNoCopies = &protocol.Error{Code: protocol.CodeUnavailable, Message: "working copies need a session that runs in its own VM"}

// copyRuntime is the runtime of run's live sandbox, a VM of its own, and the
// sandbox: working copies are clones of its checkout on the VM's disk
// (engineering/vm-guest.md#working-copies).
func (s *Scheduler) copyRuntime(ctx context.Context, run domain.RunID) (runtime.CopyRuntime, runtime.ID, error) {
	rt, ok := s.cfg.Runtime.(runtime.CopyRuntime)
	if !ok || !s.cfg.Git.IsVMCheckout(run) {
		return nil, "", errNoCopies
	}
	live, err := s.ResolveLiveRun(ctx, run, false)
	if err != nil {
		return nil, "", &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	s.mu.Lock()
	helper := s.runs[run] != nil && s.runs[run].helper != nil
	s.mu.Unlock()
	if helper {
		return nil, "", errNoCopies
	}
	return rt, live.ContainerID, nil
}

// CanCopy reports whether run's live sandbox can make working copies. Its
// guest is asked once a sandbox.
func (s *Scheduler) CanCopy(ctx context.Context, run domain.RunID) bool {
	rt, id, err := s.copyRuntime(ctx, run)
	if err != nil {
		return false
	}
	s.mu.Lock()
	e := s.runs[run]
	var known *bool
	if e != nil {
		known = e.canCopy
	}
	s.mu.Unlock()
	if known != nil {
		return *known
	}
	ctx, cancel := context.WithTimeout(ctx, copyCheckTimeout)
	defer cancel()
	can, err := rt.CanCopy(ctx, id)
	if err != nil {
		return false
	}
	s.mu.Lock()
	if e != nil && s.runs[run] == e {
		e.canCopy = &can
	}
	s.mu.Unlock()
	return can
}

func (s *Scheduler) AddCopy(ctx context.Context, run domain.RunID, p protocol.RunCopyAddParams) (protocol.RunCopy, error) {
	rt, id, err := s.copyRuntime(ctx, run)
	if err != nil {
		return protocol.RunCopy{}, err
	}
	c, err := rt.AddCopy(ctx, id, p.Name, p.Branch)
	return runCopy(c), copyError(err)
}

func (s *Scheduler) ListCopies(ctx context.Context, run domain.RunID) (protocol.RunCopyListResult, error) {
	rt, id, err := s.copyRuntime(ctx, run)
	if err != nil {
		return protocol.RunCopyListResult{}, err
	}
	copies, err := rt.ListCopies(ctx, id)
	result := protocol.RunCopyListResult{Copies: []protocol.RunCopy{}}
	for _, c := range copies {
		result.Copies = append(result.Copies, runCopy(c))
	}
	return result, copyError(err)
}

func (s *Scheduler) RemoveCopy(ctx context.Context, run domain.RunID, p protocol.RunCopyRemoveParams) (protocol.RunCopyRemoveResult, error) {
	rt, id, err := s.copyRuntime(ctx, run)
	if err != nil {
		return protocol.RunCopyRemoveResult{}, err
	}
	kept, err := rt.RemoveCopy(ctx, id, p.Name, p.Discard)
	result := protocol.RunCopyRemoveResult{Kept: []protocol.RunCopyKept{}}
	for _, k := range kept {
		result.Kept = append(result.Kept, protocol.RunCopyKept{Branch: k.Branch, Ref: k.Ref, Commit: k.Commit})
	}
	return result, copyError(err)
}

func runCopy(c guest.Copy) protocol.RunCopy {
	return protocol.RunCopy{Name: c.Name, Path: c.Path, Branch: c.Branch, Head: c.Head, Uncommitted: c.Uncommitted, OwnBytes: c.OwnBytes, Broken: c.Broken}
}

// copyError is err as the agent reads it: a refusal of the guest's in its
// own words.
func copyError(err error) error {
	var refused *guest.CopyRefusal
	if !errors.As(err, &refused) {
		return err
	}
	code := protocol.CodeInvalidState
	switch refused.Code {
	case codes.InvalidArgument:
		code = protocol.CodeInvalidParams
	case codes.NotFound:
		code = protocol.CodeNotFound
	case codes.AlreadyExists:
		code = protocol.CodeConflict
	}
	return &protocol.Error{Code: code, Message: refused.Message}
}

// collectCopies has run's working copies commit their files, as its final
// commit with message, and its checkout take their commits, before that
// commit. A copy it cannot collect stays on the checkout's disk, where the
// check for work a commit cannot carry names it, which keeps the disk.
func (s *Scheduler) collectCopies(ctx context.Context, run domain.RunID, message string) {
	if !s.cfg.Git.IsVMCheckout(run) {
		return
	}
	var author domain.GitIdentity
	if r, err := s.cfg.Store.GetRun(ctx, run); err == nil {
		message, author, _ = s.commitIdentity(ctx, r, message)
	}
	if err := s.cfg.Git.CollectCopies(ctx, run, message, author); err != nil {
		slog.Warn("scheduler: collect the working copies", "run", run, "error", err)
	}
}
