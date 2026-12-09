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
	// Continuing closes a session: the assistant, whose launch approvals do
	// not name it, may not, and a connector needs the scope run.close needs.
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "continue a session in another agent from the session menu"}
	}
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && id.connector != "" {
		if perr := scopeRefusal(id, protocol.MethodRunLaunch+" with continue_run_id", scopeControl); perr != nil {
			return nil, perr
		}
	}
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
	case run.Harness == p.Harness:
		return nil, invalidParams(fmt.Sprintf("continue_run_id: session %s already runs %s; pick another agent", id, run.Harness))
	case len(run.ExtraWorkspaces()) > 0 || len(p.ExtraWorkspaceIDs) > 0:
		return nil, invalidParams("continue_run_id: continuing a session that works in more than one repository is not supported")
	}
	return run, nil
}

// resumedAfter is perr, the refusal of a launch that continued run, once run
// is resumed as it was; a failed resume is added to it.
func resumedAfter(perr *protocol.Error, run *domain.Run, resume func() error) *protocol.Error {
	if run == nil {
		return perr
	}
	if err := resume(); err != nil {
		return &protocol.Error{Code: perr.Code, Data: perr.Data, Message: fmt.Sprintf("%s; session %s stays paused: resuming it failed: %v", perr.Message, run.ID, err)}
	}
	return perr
}

// continueStarted reports whether a replayed launch's session got past
// provisioning, so the session it continues may close.
func continueStarted(run *domain.Run) bool {
	switch run.Status {
	case domain.RunQueued, domain.RunProvisioning, domain.RunFailed:
		return false
	}
	return true
}
