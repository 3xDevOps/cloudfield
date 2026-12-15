package memory

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// VetProposal runs a new rule proposal's checks for member, in the order
// knowledge.propose runs them, and writes nothing. It returns p as it would
// be saved, its text trimmed and its scope filled in, and whether member
// may make it active themselves.
func (s *Service) VetProposal(ctx context.Context, method string, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeWriteParams, bool, error) {
	workspace := domain.WorkspaceID(p.WorkspaceID)
	if workspace == "" {
		return p, false, invalid(method, "workspace is required")
	}
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return p, false, fail(method, err)
	}
	if p.Type != string(store.KnowledgeRule) {
		return p, false, invalid(method, fmt.Sprintf("type must be rule; got %q; notes are written with memory add", p.Type))
	}
	text, err := vetText(method, p.Text)
	if err != nil {
		return p, false, err
	}
	item := &store.KnowledgeItem{Type: store.KnowledgeRule, Directive: p.Directive, WorkspaceID: workspace,
		ScopeKind: store.KnowledgeScope(p.Scope), ScopeRef: p.ScopeRef, ExpiresAt: p.ExpiresAt}
	if item.ScopeKind == "" {
		item.ScopeKind = store.KnowledgeScopeWorkspace
	}
	if err = checkExpiry(method, p.Directive, p.ExpiresAt); err != nil {
		return p, false, err
	}
	if err = s.checkScope(ctx, method, actor, nil, item); err != nil {
		return p, false, err
	}
	p.Text, p.Scope, p.ScopeRef = text, string(item.ScopeKind), item.ScopeRef
	return p, s.mayActivate(ctx, method, actor, item) == nil, nil
}
