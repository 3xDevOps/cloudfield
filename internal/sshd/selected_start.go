package sshd

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	base, err := s.captureBranchStart(ctx, member, p)
	if err != nil {
		return domain.LaunchBase{}, rpcError(err)
	}
	return base, nil
}
