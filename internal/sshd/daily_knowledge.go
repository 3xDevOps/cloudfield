package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	for method, h := range map[string]methodHandler{
		protocol.MethodDailyKnowledgeRead:    (*Server).dailyKnowledgeRead,
		protocol.MethodDailyKnowledgeCard:    (*Server).dailyKnowledgeCard,
		protocol.MethodDailyKnowledgePropose: (*Server).dailyKnowledgePropose,
	} {
		inner := guarded(method, permissions.View, workspaceTarget, h)
		registerMethod(method, func(s *Server, ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
			if !fromAssistant(ctx) || !s.cfg.AssistantActions {
				return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
			}
			return inner(s, ctx, member, params)
		})
	}
	assistantReads[protocol.MethodDailyKnowledgeRead] = true
	assistantReads[protocol.MethodDailyKnowledgeCard] = true
}

// dailyKnowledgeRows is the most items a list returns.
const dailyKnowledgeRows = 50

// proposalVetter is the memory service's check of a rule proposal, which
// writes nothing.
type proposalVetter interface {
	VetProposal(ctx context.Context, method string, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeWriteParams, bool, error)
}

// knowledgeOn reads workspace id and refuses method there unless its
// knowledge switch is on.
func (s *Server) knowledgeOn(ctx context.Context, method, id string) (*domain.Workspace, *protocol.Error) {
	ws, err := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(id))
	if err != nil {
		return nil, rpcError(err)
	}
	if !ws.Knowledge {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: knowledge is not switched on in %s", method, ws.Name)}
	}
	return ws, nil
}

func (s *Server) dailyKnowledgeRead(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodDailyKnowledgeRead
	p, perr := decodeLaunchParams[protocol.DailyKnowledgeReadParams](raw)
	if perr != nil {
		return nil, perr
	}
	if _, perr = s.knowledgeOn(ctx, method, p.WorkspaceID); perr != nil {
		return nil, perr
	}
	svc, perr := s.memory(method)
	if perr != nil {
		return nil, perr
	}
	switch {
	case p.Type == protocol.KnowledgeTypePreference:
		return nil, invalidParams(method + ": type must be rule, knowledge, lesson or decision; a member's preferences are their own")
	case p.Directive != nil && p.Type != string(store.KnowledgeRule):
		return nil, invalidParams(method + ": directive marks rules; set type rule")
	}
	var found protocol.KnowledgeListResult
	var err error
	switch p.Action {
	case protocol.DailyKnowledgeList:
		found, err = svc.KnowledgeList(ctx, member, protocol.KnowledgeListParams{WorkspaceID: p.WorkspaceID, Type: p.Type})
	case protocol.DailyKnowledgeSearch:
		found, err = svc.KnowledgeSearch(ctx, member, protocol.KnowledgeSearchParams{WorkspaceID: p.WorkspaceID, Words: p.Words, Type: p.Type})
	case protocol.DailyKnowledgeShow:
		shown, showErr := svc.KnowledgeShow(ctx, member, protocol.KnowledgeShowParams{WorkspaceID: p.WorkspaceID, ID: p.ID})
		if showErr != nil {
			return nil, rpcError(showErr)
		}
		return protocol.DailyKnowledgeReadResult{Items: []protocol.KnowledgeItem{shown.Item}, Versions: shown.Versions}, nil
	default:
		return nil, invalidParams(fmt.Sprintf("%s: action must be list, search or show; got %q", method, p.Action))
	}
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.DailyKnowledgeReadResult{Items: []protocol.KnowledgeItem{}}
	for _, item := range found.Items {
		if (p.Directive == nil || item.Directive == *p.Directive) && len(out.Items) < dailyKnowledgeRows {
			out.Items = append(out.Items, item)
		}
	}
	return out, nil
}

// decodeProposal decodes a proposal's params as knowledge.propose does and
// refuses a revision of an existing rule.
func decodeProposal(raw json.RawMessage) (protocol.KnowledgeWriteParams, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.KnowledgeWriteParams](raw)
	if perr != nil {
		return p, perr
	}
	if p.ID != "" {
		return p, invalidParams(fmt.Sprintf("%s: propose a new rule; change rule %s in Knowledge", protocol.MethodDailyKnowledgePropose, p.ID))
	}
	return p, nil
}

// dailyKnowledgeCard writes the card of a proposal after the checks
// knowledge.propose runs, with its params pinned to what the card shows.
func (s *Server) dailyKnowledgeCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodDailyKnowledgePropose
	p, perr := decodeProposal(raw)
	if perr != nil {
		return nil, perr
	}
	ws, perr := s.knowledgeOn(ctx, method, p.WorkspaceID)
	if perr != nil {
		return nil, perr
	}
	svc, perr := s.memory(method)
	if perr != nil {
		return nil, perr
	}
	vet, ok := svc.(proposalVetter)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server's team memory cannot check a proposal"}
	}
	pinned, self, err := vet.VetProposal(ctx, method, member, p)
	if err != nil {
		return nil, rpcError(err)
	}
	applies, perr := s.ruleScope(ctx, member, pinned)
	if perr != nil {
		return nil, perr
	}
	lines := []protocol.DailyLine{{Label: "Applies to", Value: applies}, {Label: "Kind", Value: "Rule"}}
	if pinned.Directive {
		lines[1].Value = "Directive"
		lines = append(lines, protocol.DailyLine{Label: "Expires", Value: pinned.ExpiresAt.UTC().Format(time.RFC3339)})
	}
	approves := "A workspace admin, in Knowledge"
	if self {
		approves = "You or a workspace admin, in Knowledge"
	}
	lines = append(lines, protocol.DailyLine{Label: "Who approves", Value: approves})
	return protocol.DailyKnowledgeCardResult{Params: pinned, Card: protocol.DailyCard{
		Title:   "Propose a team rule",
		Target:  protocol.DailyTarget{Kind: protocol.DailyTargetWorkspace, ID: string(ws.ID), Label: ws.Name},
		Lines:   lines,
		Body:    &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Rule text", Text: pinned.Text},
		Confirm: "Propose rule",
	}}, nil
}

// ruleScope is what a proposal's card says the rule applies to.
func (s *Server) ruleScope(ctx context.Context, member domain.MemberID, p protocol.KnowledgeWriteParams) (string, *protocol.Error) {
	switch store.KnowledgeScope(p.Scope) {
	case store.KnowledgeScopeWorkspace:
		return "The whole workspace", nil
	case store.KnowledgeScopeRepository:
		return "Repository " + p.ScopeRef, nil
	case store.KnowledgeScopePath:
		return "Paths:\n" + p.ScopeRef, nil
	case store.KnowledgeScopeRun:
		return "Session " + p.ScopeRef, nil
	}
	if p.ScopeRef == string(member) {
		return "Your sessions", nil
	}
	m, err := s.cfg.Store.GetMember(ctx, domain.MemberID(p.ScopeRef))
	if err != nil {
		return "", rpcError(err)
	}
	return fmt.Sprintf("The sessions of %s (%s)", cmp.Or(m.DisplayName, string(m.ID)), m.ID), nil
}

// dailyKnowledgePropose saves a proposal only from the running card a
// person approved for exactly these params.
func (s *Server) dailyKnowledgePropose(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodDailyKnowledgePropose
	p, perr := decodeProposal(raw)
	if perr != nil {
		return nil, perr
	}
	if perr = s.cardCall(ctx, member, method, raw); perr != nil {
		return nil, perr
	}
	if _, perr = s.knowledgeOn(ctx, method, p.WorkspaceID); perr != nil {
		return nil, perr
	}
	svc, perr := s.memory(method)
	if perr != nil {
		return nil, perr
	}
	out, err := svc.KnowledgePropose(ctx, member, p)
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}
