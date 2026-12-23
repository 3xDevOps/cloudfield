package sshd

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunStartElsewhere, permissions.Steer, runTarget, (*Server).runStartElsewhere)
}

// lostMachineRuns is a RunController whose sessions can leave a machine a
// person removed.
type lostMachineRuns interface {
	BringFromLostMachine(ctx context.Context, run domain.RunID, actor domain.MemberID) error
}

// runStartElsewhere starts a session whose machine was removed again on
// this server, from its last save. Once it is this server's it is resumed as any other ended
// session, with every check of that.
func (s *Server) runStartElsewhere(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodRunStartElsewhere
	p, perr := decodeParams[protocol.RunStartElsewhereParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	runs, ok := s.cfg.Runs.(lostMachineRuns)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": this server has no joined machines"}
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	// One that is this server's already was brought by an earlier call that
	// could not start it.
	if run.ChosenMachine != "" {
		if err = runs.BringFromLostMachine(ctx, run.ID, member); err != nil {
			return nil, rpcError(err)
		}
		noteChange(ctx)
	}
	resume, err := json.Marshal(protocol.RunResumeParams{RunID: p.RunID})
	if err != nil {
		return nil, rpcError(err)
	}
	return s.resume(ctx, member, resume, method)
}
