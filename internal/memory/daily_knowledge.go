package memory

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// equalRuleStore refuses a rule equal to one the store holds, as a write
// of it would.
type equalRuleStore interface {
	RefuseEqualKnowledge(ctx context.Context, item *store.KnowledgeItem) error
}

// VetProposal runs a new rule proposal's checks for member, in the order
// knowledge.propose runs them, then the store's equal-rule check, and writes
// nothing. It returns p as it would be saved, its text trimmed and its scope
// filled in, and whether member may make it active themselves.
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
		ScopeKind: store.KnowledgeScope(p.Scope), ScopeRef: p.ScopeRef, ExpiresAt: p.ExpiresAt,
		Current: store.KnowledgeVersion{Body: text, Source: store.MemoryFromMember, AuthorID: member}}
	if item.ScopeKind == "" {
		item.ScopeKind = store.KnowledgeScopeWorkspace
	}
	if err = checkExpiry(method, p.Directive, p.ExpiresAt); err != nil {
		return p, false, err
	}
	if err = s.checkScope(ctx, method, actor, nil, item); err != nil {
		return p, false, err
	}
	equal, ok := s.cfg.Store.(equalRuleStore)
	if !ok {
		return p, false, fail(method, fmt.Errorf("this server's store cannot look for an equal rule"))
	}
	if err = equal.RefuseEqualKnowledge(ctx, item); err != nil {
		return p, false, fail(method, err)
	}
	p.Text, p.Scope, p.ScopeRef = text, string(item.ScopeKind), item.ScopeRef
	return p, s.mayActivate(ctx, method, actor, item) == nil, nil
}

// KnowledgeRules lists the workspace's active rules member reads whose
// directive mark equals directive, newest first, at most limit of them.
func (s *Service) KnowledgeRules(ctx context.Context, member domain.MemberID, workspace string, directive bool, limit int) (protocol.KnowledgeListResult, error) {
	return s.knowledgeQuery(ctx, protocol.MethodKnowledgeList, member, store.KnowledgeQuery{Workspace: domain.WorkspaceID(workspace),
		Type: store.KnowledgeRule, Directive: &directive, Limit: limit})
}

// scopeRulesMax bounds the rules ScopeRules reads.
const scopeRulesMax = 1000

// ScopeRules are the active and proposed rules member reads in workspace
// with the scope of kind and ref, newest first, at most scopeRulesMax.
func (s *Service) ScopeRules(ctx context.Context, member domain.MemberID, workspace string, kind, ref string) ([]protocol.KnowledgeItem, error) {
	const method = protocol.MethodKnowledgeList
	reach, err := s.reach(ctx, member)
	if err != nil {
		return nil, fail(method, err)
	}
	found, err := s.cfg.Store.SearchKnowledge(ctx, store.KnowledgeQuery{Workspace: domain.WorkspaceID(workspace), Workspaces: reach,
		Type: store.KnowledgeRule, States: []store.KnowledgeState{store.KnowledgeActive, store.KnowledgeProposed},
		Scope: store.KnowledgeScope(kind), ScopeRef: ref, Limit: scopeRulesMax})
	if err != nil {
		return nil, fail(method, err)
	}
	out := make([]protocol.KnowledgeItem, len(found))
	for i, item := range found {
		out[i] = protocol.KnowledgeItemFromStore(item)
	}
	return out, nil
}
