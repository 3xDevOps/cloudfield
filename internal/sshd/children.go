package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ChildService is the human side of child runs.
type ChildService interface {
	Settings(ctx context.Context, member domain.MemberID) (protocol.ChildSettings, error)
	SetSettings(ctx context.Context, member domain.MemberID, p protocol.ChildSettingsParams) (protocol.ChildSettings, error)
	Allow(ctx context.Context, actor *domain.Member, run domain.RunID, value string) (protocol.RunChildrenAllowResult, error)
	Children(ctx context.Context, run domain.RunID) (protocol.RunChildrenResult, error)
	Limits(ctx context.Context, ws domain.WorkspaceID) (protocol.ChildLimits, error)
	SetLimits(ctx context.Context, p protocol.WorkspaceChildLimitsParams) (protocol.ChildLimits, error)
	// Resume refuses the resume of an ended run that its tie to its parent
	// forbids: a subsession of an ended parent or of one in Finished:
	// review without detach, or one that stays with its open parent on an
	// account its owner turned off for subsessions. It writes nothing.
	Resume(ctx context.Context, ended *domain.Run, detach bool, account *domain.Account) error
}

func init() {
	registerMethod(protocol.MethodChildSettings, (*Server).childSettings)
	registerGuarded(protocol.MethodRunChildren, permissions.View, runTarget, (*Server).runChildren)
	registerGuarded(protocol.MethodRunChildrenAllow, permissions.View, runTarget, (*Server).runChildrenAllow)
	registerMethod(protocol.MethodWorkspaceChildLimits, (*Server).workspaceChildLimits)
}

func (s *Server) children() (ChildService, *protocol.Error) {
	if s.cfg.Services.Children == nil {
		data, _ := json.Marshal(map[string]string{"reason": protocol.ErrorReasonChildrenUnavailable})
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "subsessions are unavailable on this server", Data: data}
	}
	return s.cfg.Services.Children, nil
}

func (s *Server) childSettings(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.children()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.ChildSettingsParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr = subsessionsOnFromAssistant(ctx, p); perr != nil {
		return nil, perr
	}
	if p.Enabled == nil && p.Choice == nil {
		out, err := svc.Settings(ctx, member)
		return childResult(out, err)
	}
	out, err := svc.SetSettings(ctx, member, p)
	return childResult(out, err)
}

func (s *Server) runChildren(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.children()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunChildrenParams](raw)
	if perr != nil {
		return nil, perr
	}
	out, err := svc.Children(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	for i := range out.Children {
		c := &out.Children[i]
		var run *domain.Run
		if c.Error != "" || c.Branch != "" && !reads.HidesNothing() {
			if run, err = s.cfg.Store.GetRun(ctx, domain.RunID(c.RunID)); errors.Is(err, store.ErrNotFound) {
				run, err = nil, nil
			}
			if err != nil {
				return nil, rpcError(err)
			}
		}
		reads.WireChild(ctx, c, run)
	}
	return out, nil
}

func (s *Server) runChildrenAllow(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.children()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.RunChildrenAllowParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	actor, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if fromAssistant(ctx) {
		if perr = s.assistantChildren(ctx, member, domain.RunID(p.RunID), p.Children); perr != nil {
			return nil, perr
		}
	}
	out, err := svc.Allow(ctx, actor, domain.RunID(p.RunID), p.Children)
	return childResult(out, err)
}

// assistantChildren refuses the Assistant a change of run's subsessions
// that could leave them on: on another member's session it only turns
// them off, and on the member's own it never turns them on.
func (s *Server) assistantChildren(ctx context.Context, member domain.MemberID, id domain.RunID, value string) *protocol.Error {
	refuse := func(msg string) *protocol.Error { return denied(protocol.MethodRunChildrenAllow + ": " + msg) }
	if value == domain.ChildrenOff {
		return nil
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return rpcError(err)
	}
	switch {
	case run.MemberID != member:
		return refuse(protocol.ChildrenOthersOffOnly)
	case value == domain.ChildrenOn:
		return refuse(protocol.ChildrenOnByHand)
	}
	settings, err := s.cfg.Store.ChildSettings(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	if settings.Enabled {
		return refuse(protocol.ChildrenDefaultOnByHand)
	}
	return nil
}

// workspaceChildLimits reads limits for a member who reaches the workspace
// and changes them for its admin.
func (s *Server) workspaceChildLimits(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.children()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.WorkspaceChildLimitsParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("workspace_id is required")
	}
	cap := permissions.WorkspaceAdmin
	if p.MaxLive == nil {
		cap = permissions.View
	}
	if cerr := checkIn(ctx, s.cfg.Store, member, cap, domain.WorkspaceID(p.WorkspaceID)); cerr != nil {
		return nil, checkError(protocol.MethodWorkspaceChildLimits, cerr)
	}
	if p.MaxLive == nil {
		out, err := svc.Limits(ctx, domain.WorkspaceID(p.WorkspaceID))
		return childResult(out, err)
	}
	out, err := svc.SetLimits(ctx, p)
	return childResult(out, err)
}

func childResult(out any, err error) (any, *protocol.Error) {
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

// setRunChildren records the launcher's child-run choice on the run it just
// started.
func (s *Server) setRunChildren(ctx context.Context, member domain.MemberID, run domain.RunID, value string) *protocol.Error {
	svc, perr := s.children()
	if perr != nil {
		return perr
	}
	actor, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	if _, err = svc.Allow(ctx, actor, run, value); err != nil {
		return rpcError(err)
	}
	return nil
}
