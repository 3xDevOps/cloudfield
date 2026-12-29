package sshd

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// CarryCIStatement records a workspace admin's statement of whether GitHub
// Actions in a repository may write; it is *carry.CI.
type CarryCIStatement interface {
	State(ctx context.Context, repository, stated string, by domain.MemberID) error
}

func init() {
	registerMethod(protocol.MethodCarryCIState, (*Server).carryCIState)
}

func (s *Server) carryCIState(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodCarryCIState
	if id, _ := ctx.Value(connIdentityKey{}).(connIdentity); fromAssistant(ctx) || id.connector != "" {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a person states this in Cloudfield, not a connector or the Assistant"}
	}
	var p protocol.CarryCIStateParams
	if perr := decodeRunRepo(raw, &p); perr != nil {
		return nil, perr
	}
	if p.Default != "" && p.Default != "read" && p.Default != "write" {
		return nil, invalidParams(method + ": default must be read or write")
	}
	if s.cfg.Services.CarryCI == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": carried sessions are not available on this server"}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	ws := domain.WorkspaceID(p.WorkspaceID)
	if ws == "" || !actor.Reaches(ws) {
		return nil, rpcError(permissions.ErrNoAccess)
	}
	workspace, err := s.cfg.Store.GetWorkspace(ctx, ws)
	if err != nil {
		return nil, rpcError(err)
	}
	repository, _ := carry.GitHubRepository(workspace.Origin)
	repository = strings.ToLower(repository)
	if repository == "" || !strings.EqualFold(p.Repository, repository) {
		return nil, invalidParams(method + ": " + p.Repository + " is not the GitHub repository of workspace " + workspace.Name)
	}
	if permissions.Check(permissions.WorkspaceAdmin, actor, permissions.Target{Workspace: ws}) != nil {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": permission denied: only a workspace admin can state what GitHub Actions in " + repository + " may write"}
	}
	if err := s.cfg.Services.CarryCI.State(ctx, repository, p.Default, member); err != nil {
		return nil, rpcError(err)
	}
	return protocol.CarryCIStateResult{Repository: repository, Default: p.Default}, nil
}
