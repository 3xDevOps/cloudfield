package sshd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodRunHeld, (*Server).runHeld)
}

// HeldReader reports what held a session's VM back for CPU.
type HeldReader interface {
	Held(domain.RunID) domain.RunHeld
}

func (s *Server) runHeld(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	id, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.reachableRun(ctx, member, id)
	if err != nil {
		return nil, rpcError(err)
	}
	reader := s.cfg.Services.Held
	if reader == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "run.held: the server was not started with a scheduler"}
	}
	held := reader.Held(run.ID)
	return protocol.RunHeld{
		Lines: append([]string{}, held.Lines...), WindowSeconds: int(held.Window.Round(time.Second).Seconds()),
		Periods: held.Periods, ThrottledPeriods: held.ThrottledPeriods, LimitCPUs: held.LimitCPUs, CPUWaitedPercent: held.WaitedPercent,
	}, nil
}
