package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunInterrupt, permissions.Steer, runTarget, (*Server).runInterrupt)
}

func (s *Server) runInterrupt(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunInterruptParams](raw)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	// Outside control admission, which a sleep's surface revocation waits for.
	if err = s.cfg.Runs.SettleSleep(ctx, run.ID); err != nil {
		return nil, rpcError(err)
	}
	var stopped func() error
	perr = s.admitWithoutLease(ctx, member, run.ID, protocol.MethodRunInterrupt, "the turn is theirs to interrupt", func() error {
		if turnErr := s.turnStill(ctx, run.ID, p.Turn); turnErr != nil {
			return turnErr
		}
		stopped, err = s.cfg.Runs.Interrupt(ctx, run, member)
		return err
	})
	if perr != nil {
		return nil, perr
	}
	// Outside control admission, which a turn slow to stop must not hold.
	if perr = acpError(stopped()); perr != nil {
		return nil, perr
	}
	return struct{}{}, nil
}
