package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

func init() {
	registerGuarded(protocol.MethodRunUnwind, permissions.Steer, runTarget, (*Server).runUnwind)
}

func (s *Server) runUnwind(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunUnwindParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Seq <= 0 {
		return nil, invalidParams("seq must name an item of the session's conversation")
	}
	run := domain.RunID(p.RunID)
	err := s.cfg.Runs.Unwind(ctx, run, member, p.Seq, p.Undo, p.RestoreFiles, func(begin func() error) error {
		return s.admitControl(ctx, member, run, p.ACPLease, begin)
	})
	switch {
	case errors.Is(err, acphost.ErrUnwind), errors.Is(err, scheduler.ErrNotUnwindable), errors.As(err, new(*gitengine.RestoreRefused)):
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	case errors.Is(err, control.ErrOccupied):
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: err.Error()}
	case err != nil:
		return nil, acpError(err)
	}
	fresh, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, fresh)}, nil
}
