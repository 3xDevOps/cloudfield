package sshd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	for method, h := range map[string]struct {
		resolve targetResolver
		call    methodHandler
	}{
		protocol.MethodDailyKnowledgeRead:    {workspaceTarget, (*Server).dailyKnowledgeRead},
		protocol.MethodDailyKnowledgeCard:    {proposalTarget, (*Server).dailyKnowledgeCard},
		protocol.MethodDailyKnowledgePropose: {workspaceTarget, (*Server).dailyKnowledgePropose},
	} {
		inner := guarded(method, permissions.View, h.resolve, h.call)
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

// knowledgeCards is what the memory service gives the Assistant's
// knowledge cards and reads beyond a member's own methods.
type knowledgeCards interface {
	MemoryService
	VetProposal(ctx context.Context, method string, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeWriteParams, bool, error)
	KnowledgeRules(ctx context.Context, member domain.MemberID, workspace string, directive bool, limit int) (protocol.KnowledgeListResult, error)
	ScopeRules(ctx context.Context, member domain.MemberID, workspace string, kind, ref string) ([]protocol.KnowledgeItem, error)
}

func (s *Server) knowledgeCards(method string) (knowledgeCards, *protocol.Error) {
	svc, perr := s.memory(method)
	if perr != nil {
		return nil, perr
	}
	cards, ok := svc.(knowledgeCards)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server's team memory cannot serve the Assistant's knowledge cards"}
	}
	return cards, nil
}

// proposalTarget resolves the workspace of a daily.knowledge.card's
// proposal.
func proposalTarget(s *Server, ctx context.Context, params json.RawMessage) (permissions.Target, *protocol.Error) {
	p, perr := decodeParams[protocol.DailyKnowledgeCardParams](params)
	if perr != nil {
		return permissions.Target{}, perr
	}
	raw, _ := json.Marshal(struct {
		WorkspaceID string `json:"workspace_id"`
	}{p.Proposal.WorkspaceID})
	return workspaceTarget(s, ctx, raw)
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
	svc, perr := s.knowledgeCards(method)
	if perr != nil {
		return nil, perr
	}
	switch {
	case p.Type == protocol.KnowledgeTypePreference:
		return nil, invalidParams(method + ": type must be rule, knowledge, lesson or decision; a member's preferences are their own")
	case p.Directive != nil && (p.Action != protocol.DailyKnowledgeList || p.Type != string(store.KnowledgeRule)):
		return nil, invalidParams(method + ": directive marks rules in a list; set action list and type rule")
	}
	var found protocol.KnowledgeListResult
	var err error
	switch p.Action {
	case protocol.DailyKnowledgeList:
		if p.Directive != nil {
			found, err = svc.KnowledgeRules(ctx, member, p.WorkspaceID, *p.Directive, dailyKnowledgeRows)
		} else {
			found, err = svc.KnowledgeList(ctx, member, protocol.KnowledgeListParams{WorkspaceID: p.WorkspaceID, Type: p.Type, Limit: dailyKnowledgeRows})
		}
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
	return protocol.DailyKnowledgeReadResult{Items: found.Items}, nil
}

// refuseRevision refuses a proposal that names an existing rule.
func refuseRevision(p protocol.KnowledgeWriteParams) *protocol.Error {
	if p.ID == "" {
		return nil
	}
	return invalidParams(fmt.Sprintf("%s: propose a new rule; change rule %s in Knowledge", protocol.MethodDailyKnowledgePropose, p.ID))
}

// dailyKnowledgeCard writes the card of a proposal after the checks
// knowledge.propose runs, with its params pinned to what the card shows,
// or reads only the facts the card pins.
func (s *Server) dailyKnowledgeCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodDailyKnowledgePropose
	c, perr := decodeLaunchParams[protocol.DailyKnowledgeCardParams](raw)
	if perr != nil {
		return nil, perr
	}
	p := c.Proposal
	if perr = refuseRevision(p); perr != nil {
		return nil, perr
	}
	svc, perr := s.knowledgeCards(method)
	if perr != nil {
		return nil, perr
	}
	if c.Facts {
		facts, factsErr := s.proposalFacts(ctx, member, svc, p)
		if factsErr != nil {
			return nil, factsErr
		}
		return protocol.DailyKnowledgeCardResult{Params: p, Card: protocol.DailyCard{Facts: facts}}, nil
	}
	ws, perr := s.knowledgeOn(ctx, method, p.WorkspaceID)
	if perr != nil {
		return nil, perr
	}
	pinned, self, err := svc.VetProposal(ctx, method, member, p)
	if err != nil {
		return nil, rpcError(err)
	}
	applies, approves, perr := s.proposedRuleScope(ctx, member, pinned, self)
	if perr != nil {
		return nil, perr
	}
	lines := []protocol.DailyLine{{Label: "Applies to", Value: applies}, {Label: "Kind", Value: "Rule"}}
	if pinned.Directive {
		lines[1].Value = "Directive"
		lines = append(lines, protocol.DailyLine{Label: "Expires", Value: pinned.ExpiresAt.UTC().Format(time.RFC3339Nano)})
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

// proposalFacts are the facts a proposal's card pins, read as member sees
// them now: the workspace's knowledge switch, member's role in it, a
// session scope's owner, and the rules of the proposal's scope member
// reads, active or proposed, by id, version and state.
func (s *Server) proposalFacts(ctx context.Context, member domain.MemberID, svc knowledgeCards, p protocol.KnowledgeWriteParams) ([]protocol.DailyFact, *protocol.Error) {
	ws, err := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID))
	if err != nil {
		return nil, rpcError(err)
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	on := "off"
	if ws.Knowledge {
		on = "on"
	}
	facts := []protocol.DailyFact{{Name: "knowledge_switch", Label: "Knowledge in the workspace", Value: on},
		{Name: "role", Label: "Your role in the workspace", Value: workspaceWire(actor, ws).Role}}
	kind := cmp.Or(p.Scope, string(store.KnowledgeScopeWorkspace))
	if kind == string(store.KnowledgeScopeRun) {
		owner := "not visible to you"
		if run, runErr := s.reachableRun(ctx, member, domain.RunID(p.ScopeRef)); runErr == nil {
			owner = string(run.MemberID)
		}
		facts = append(facts, protocol.DailyFact{Name: "run_owner", Label: "Session owner", Value: owner})
	}
	rules, err := svc.ScopeRules(ctx, member, p.WorkspaceID, kind, p.ScopeRef)
	if err != nil {
		return nil, rpcError(err)
	}
	rows := make([]string, len(rules))
	for i, r := range rules {
		rows[i] = fmt.Sprintf("%s %d %s", r.ID, r.Version, r.State)
	}
	slices.Sort(rows)
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n")))
	return append(facts, protocol.DailyFact{Name: "scope_rules", Label: "Rules in this scope",
		Value: fmt.Sprintf("%d (SHA-256 %s)", len(rules), cardDigest(hex.EncodeToString(sum[:])))}), nil
}

// proposedRuleScope is what a proposal's card says the rule applies to and who
// may approve it: a workspace admin, the member a member scope names or
// the owner of a session scope's session, and member when self is set.
// A member that member does not see is refused as one that does not
// exist.
func (s *Server) proposedRuleScope(ctx context.Context, member domain.MemberID, p protocol.KnowledgeWriteParams, self bool) (applies, approves string, perr *protocol.Error) {
	name := func(id domain.MemberID) (string, *protocol.Error) {
		if id == member {
			return "you", nil
		}
		m, err := s.visibleMember(ctx, member, id)
		if err != nil {
			return "", &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: no member %s", protocol.MethodDailyKnowledgePropose, id)}
		}
		return fmt.Sprintf("%s (%s)", cmp.Or(m.DisplayName, string(m.ID)), m.ID), nil
	}
	var other domain.MemberID
	switch store.KnowledgeScope(p.Scope) {
	case store.KnowledgeScopeWorkspace:
		applies = "The whole workspace"
	case store.KnowledgeScopeRepository:
		applies = "Repository " + p.ScopeRef
	case store.KnowledgeScopePath:
		applies = "Paths:\n" + p.ScopeRef
	case store.KnowledgeScopeRun:
		run, err := s.reachableRun(ctx, member, domain.RunID(p.ScopeRef))
		if err != nil {
			return "", "", rpcError(err)
		}
		owner, ownerErr := name(run.MemberID)
		if ownerErr != nil {
			return "", "", ownerErr
		}
		applies, other = "Session "+p.ScopeRef+", owned by "+owner, run.MemberID
	default:
		target, targetErr := name(domain.MemberID(p.ScopeRef))
		if targetErr != nil {
			return "", "", targetErr
		}
		applies, other = "The sessions of "+target, domain.MemberID(p.ScopeRef)
		if other == member {
			applies = "Your sessions"
		}
	}
	var who []string
	if self {
		who = append(who, "You")
	}
	if other != "" && other != member {
		n, otherErr := name(other)
		if otherErr != nil {
			return "", "", otherErr
		}
		who = append(who, n)
	}
	if len(who) == 0 {
		return applies, "A workspace admin, in Knowledge", nil
	}
	return applies, strings.Join(who, ", ") + " or a workspace admin, in Knowledge", nil
}

// dailyKnowledgePropose saves a proposal only from the running card a
// person approved for exactly these params.
func (s *Server) dailyKnowledgePropose(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodDailyKnowledgePropose
	p, perr := decodeLaunchParams[protocol.KnowledgeWriteParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr = refuseRevision(p); perr != nil {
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
