package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// PictureService fetches GitHub pictures: a member's after they sign in on
// a new device, a workspace owner's after the workspace's repository is
// set, and a member's on their request. Workspace sets the icon of a
// workspace with a GitHub owner only after it asked GitHub about the owner.
type PictureService interface {
	Member(member domain.MemberID)
	Workspace(ctx context.Context, id domain.WorkspaceID) error
	Refresh(ctx context.Context, member domain.MemberID) error
}

func init() {
	registerMethod(protocol.MethodMemberPicture, (*Server).memberPicture)
	registerMethod(protocol.MethodMemberPictureRefresh, (*Server).memberPictureRefresh)
	registerMethod(protocol.MethodWorkspaceIcon, (*Server).workspaceIcon)
}

func (s *Server) fetchPicture(member domain.MemberID) {
	if s.cfg.Services.Pictures != nil {
		s.cfg.Services.Pictures.Member(member)
	}
}

// setIcon makes the picture of workspace id's GitHub owner its icon. The
// change that called it is stored, so a failure is logged, not returned.
func (s *Server) setIcon(ctx context.Context, id domain.WorkspaceID) {
	if s.cfg.Services.Pictures == nil {
		return
	}
	if err := s.cfg.Services.Pictures.Workspace(ctx, id); err != nil {
		slog.Warn("sshd: set workspace icon", "workspace", id, "error", err)
	}
}

// memberPicture serves a member's picture to whoever sees the member.
func (s *Server) memberPicture(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.MemberPictureParams](params)
	if perr != nil {
		return nil, perr
	}
	target := cmp.Or(domain.MemberID(p.MemberID), member)
	if _, err := s.visibleMember(ctx, member, target); err != nil {
		return nil, rpcError(err)
	}
	return pictureResult(s.cfg.Store.MemberPicture(ctx, target))
}

// workspaceIcon serves a workspace's icon to whoever reaches the
// workspace; to anyone else it does not exist.
func (s *Server) workspaceIcon(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.WorkspaceGetParams](params)
	if perr != nil {
		return nil, perr
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if !actor.Reaches(domain.WorkspaceID(p.WorkspaceID)) {
		return nil, rpcError(permissions.ErrNoAccess)
	}
	return pictureResult(s.cfg.Store.WorkspaceIcon(ctx, domain.WorkspaceID(p.WorkspaceID)))
}

func pictureResult(p *store.Picture, err error) (any, *protocol.Error) {
	if err == nil && p.SHA256 == "" {
		err = store.ErrNotFound
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.PictureResult{ContentType: p.ContentType, Bytes: p.Bytes, SHA256: p.SHA256}, nil
}

// memberPictureRefresh asks GitHub for a member's picture now, for the
// member themself or a super admin, and answers with GitHub's failure.
func (s *Server) memberPictureRefresh(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.MemberPictureParams](params)
	if perr != nil {
		return nil, perr
	}
	target := cmp.Or(domain.MemberID(p.MemberID), member)
	if aerr := s.editing(ctx, member, target, protocol.MethodMemberPictureRefresh); aerr != nil {
		return nil, aerr
	}
	if s.cfg.Services.Pictures == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server fetches no pictures"}
	}
	if err := s.cfg.Services.Pictures.Refresh(ctx, target); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodMemberPictureRefresh + ": " + err.Error()}
	}
	m, err := s.cfg.Store.GetMember(ctx, target)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.MemberPictureRefreshResult{Member: protocol.MemberFromDomain(m)}, nil
}
