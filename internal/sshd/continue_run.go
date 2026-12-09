package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunContinueBrief, permissions.Handoff, runTarget, (*Server).runContinueBrief)
}

func (s *Server) runContinueBrief(ctx context.Context, _ domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := runIDParams(raw)
	if perr != nil {
		return nil, perr
	}
	task, err := s.cfg.Runs.ContinueBrief(ctx, p)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunContinueBriefResult{Task: task}, nil
}

// continuedRun is the run a launch's continue_run_id names, once member may
// take it over, as its owner or an admin, and it works in the launch's
// workspace alone.
func (s *Server) continuedRun(ctx context.Context, member domain.MemberID, p protocol.RunLaunchParams) (*domain.Run, *protocol.Error) {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	id := domain.RunID(p.ContinueRunID)
	target, err := resolveRunTarget(ctx, s.cfg.Store, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if cerr := permissions.Check(permissions.Handoff, actor, target); cerr != nil {
		if errors.Is(cerr, permissions.ErrNoAccess) {
			return nil, rpcError(cerr)
		}
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: continue_run_id %s: %v", protocol.MethodRunLaunch, id, cerr)}
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	switch {
	case string(run.WorkspaceID) != p.WorkspaceID:
		return nil, invalidParams(fmt.Sprintf("continue_run_id: session %s works in workspace %s, not %s", id, run.WorkspaceID, p.WorkspaceID))
	case len(run.ExtraWorkspaces()) > 0 || len(p.ExtraWorkspaceIDs) > 0:
		return nil, invalidParams("continue_run_id: continuing a session that works in more than one repository is not supported")
	}
	return run, nil
}
