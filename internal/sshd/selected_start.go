package sshd

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Resolve once inside the idempotency receipt, before waiting for capacity.
// Admission checks access again after this potentially slow fetch.
func (s *Server) selectedStart(ctx context.Context, member domain.MemberID, p protocol.RunLaunchParams) (domain.LaunchBase, *protocol.Error) {
	ws := domain.WorkspaceID(p.WorkspaceID)
	if _, err := AuthorizeLaunch(ctx, s.cfg.Store, member, p.AccountMemberID, append([]domain.WorkspaceID{ws}, workspaceIDs(p.ExtraWorkspaceIDs)...)); err != nil {
		if errors.Is(err, permissions.ErrDenied) {
			return domain.LaunchBase{}, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunLaunch + ": " + err.Error()}
		}
		return domain.LaunchBase{}, rpcError(err)
	}
	base, pr, err := s.captureBranchStart(ctx, member, p)
	if err != nil {
		return domain.LaunchBase{}, rpcError(err)
	}
	if pr != nil {
		base.WorkingBranch, base.Branch, base.StartPR = pr.HeadBranch, pr.BaseBranch, pr
	} else if p.ContinueBranch {
		workspace, readErr := s.cfg.Store.GetWorkspace(ctx, ws)
		if readErr != nil {
			return domain.LaunchBase{}, rpcError(readErr)
		}
		base.WorkingBranch, base.Branch = base.Branch, workspace.BaseBranch
	}
	return base, nil
}
