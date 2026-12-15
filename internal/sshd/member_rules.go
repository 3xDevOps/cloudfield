package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberrule"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// MemberRuleService keeps each member's rules for the Rules page; every
// method takes the member first.
type MemberRuleService interface {
	// MemoryOn is whether the server's -assistant-memory switch is on.
	MemoryOn() bool
	ListMemberRules(ctx context.Context, member domain.MemberID, q store.RuleList) ([]store.MemberRule, error)
	GetMemberRule(ctx context.Context, member domain.MemberID, id string) (*store.MemberRule, error)
	MemberRuleEvents(ctx context.Context, member domain.MemberID, id string) ([]store.RuleEvent, error)
	AddMemberRule(ctx context.Context, w store.RuleWrite) (*store.MemberRule, error)
	SetMemberRuleState(ctx context.Context, member domain.MemberID, id string, expected time.Time, state string, by store.RuleActor, now time.Time) (*store.MemberRule, error)
	UndoMemberRule(ctx context.Context, member domain.MemberID, id string, by store.RuleActor, now time.Time) (*store.MemberRule, *store.MemberRule, error)
	LiftRuleHold(ctx context.Context, member domain.MemberID, id string, by store.RuleActor) (*store.MemberRule, error)
	RemoveLapsedRule(ctx context.Context, member domain.MemberID, id string, by store.RuleActor, now time.Time) (*store.MemberRule, error)
	RulesForMemory(ctx context.Context, member domain.MemberID, now time.Time) (loaded, left []store.MemberRule, bytes int, err error)
}

const (
	maxRuleWords  = 500
	maxRuleReason = 300
)

// personPresent reports whether the call behind ctx is a person at a
// signed-in device: what ending or relaxing a rule needs.
func personPresent(ctx context.Context) bool { return connDevice(ctx) != "" }

func init() {
	ruleMethod(protocol.MethodMemberRulesList, (*Server).rulesList)
	ruleMethod(protocol.MethodMemberRulesRead, (*Server).rulesRead)
	ruleMethod(protocol.MethodMemberRulesAdd, (*Server).rulesAdd)
	ruleMethod(protocol.MethodMemberRulesEdit, (*Server).rulesEdit)
	ruleMethod(protocol.MethodMemberRulesSetState, (*Server).rulesSetState)
	ruleMethod(protocol.MethodMemberRulesUndo, (*Server).rulesUndo)
	ruleMethod(protocol.MethodMemberRulesLiftHold, (*Server).rulesLiftHold)
	ruleMethod(protocol.MethodMemberRulesRemove, (*Server).rulesRemove)
}

type ruleCall[P any] func(s *Server, svc MemberRuleService, ctx context.Context, member domain.MemberID, p P) (any, error)

// ruleMethod serves a Rules page method to the member in person, refusing
// the Assistant, a connector and any call made through one. Params with a
// field the method does not name are refused.
func ruleMethod[P any](name string, call ruleCall[P]) {
	registerGuarded(name, permissions.View, nil, func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		if perr := memberOnly(ctx, name); perr != nil {
			return nil, perr
		}
		if domain.ViaFrom(ctx) != "" {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: name + ": only you can change what the Assistant may do without asking, from the Cloudfield app or the cloudfield CLI"}
		}
		svc := s.cfg.Services.MemberRules
		if svc == nil {
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: name + ": rules are not available on this server"}
		}
		p, perr := decodeLaunchParams[P](raw)
		if perr != nil {
			return nil, perr
		}
		out, err := call(s, svc, ctx, member, p)
		if err != nil {
			return nil, ruleError(name, err)
		}
		return out, nil
	})
}

var (
	errMemoryOff = errors.New("the Assistant's memory is not switched on on this server")
	errNoDevice  = errors.New("rules are changed only by you in the Cloudfield app or CLI on a signed-in device")
)

func ruleError(method string, err error) *protocol.Error {
	var ended store.ErrRuleEnded
	switch {
	case errors.As(err, &ended):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "This rule ended on " + memberrule.EndDate(ended.At) + ". Set a new end with Edit."}
	case errors.Is(err, store.ErrRuleLimit):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	case errors.Is(err, errNoDevice):
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": " + err.Error()}
	case errors.Is(err, errMemoryOff):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": " + err.Error()}
	}
	var fe *memberrule.FieldError
	if errors.As(err, &fe) {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + fe.Error()}
	}
	perr := rpcError(err)
	perr.Message = method + ": " + perr.Message
	return perr
}

func actorOf(ctx context.Context) store.RuleActor {
	via := string(domain.ViaFrom(ctx))
	if via == "" {
		via = "cloudfield"
	}
	return store.RuleActor{Via: via, Device: string(connDevice(ctx))}
}

func (s *Server) rulesList(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesListParams) (any, error) {
	view := p.View
	if view == "" {
		view = "active"
	}
	rows, err := svc.ListMemberRules(ctx, member, store.RuleList{View: view, Workspace: domain.WorkspaceID(p.WorkspaceID)})
	if err != nil {
		return nil, err
	}
	_, left, bytes, err := svc.RulesForMemory(ctx, member, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	names := s.ruleNames(ctx)
	out := protocol.RulesListResult{Rules: make([]protocol.MemberRule, 0, len(rows)),
		Budget: protocol.RulesBudget{Bytes: bytes, Limit: store.RulesBudget, LeftIDs: []string{}}}
	for i := range rows {
		out.Rules = append(out.Rules, wireRule(&rows[i], names))
	}
	for _, r := range left {
		out.Budget.LeftIDs = append(out.Budget.LeftIDs, r.ID)
	}
	return out, nil
}

func (s *Server) rulesRead(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	r, err := svc.GetMemberRule(ctx, member, p.ID)
	if err != nil {
		return nil, err
	}
	evs, err := svc.MemberRuleEvents(ctx, member, p.ID)
	if err != nil {
		return nil, err
	}
	all, err := svc.ListMemberRules(ctx, member, store.RuleList{View: "all"})
	if err != nil {
		return nil, err
	}
	names := s.ruleNames(ctx)
	out := protocol.RulesReadResult{Rule: wireRule(r, names), Chain: []protocol.MemberRule{}, Events: make([]protocol.MemberRuleEvent, 0, len(evs))}
	for _, c := range ruleChain(r, all) {
		out.Chain = append(out.Chain, wireRule(&c, names))
	}
	for _, e := range evs {
		out.Events = append(out.Events, protocol.MemberRuleEvent{Kind: e.Kind, At: e.At, Via: e.Via, Device: e.Device})
	}
	return out, nil
}

// ruleChain is every rule r replaced by Edit, and every rule that replaced
// it, oldest first, r left out.
func ruleChain(r *store.MemberRule, all []store.MemberRule) []store.MemberRule {
	byID := map[string]store.MemberRule{}
	next := map[string]string{}
	for _, x := range all {
		byID[x.ID] = x
		if x.Supersedes != "" {
			next[x.Supersedes] = x.ID
		}
	}
	var before []store.MemberRule
	for id := r.Supersedes; id != ""; id = byID[id].Supersedes {
		before = append([]store.MemberRule{byID[id]}, before...)
	}
	for id := next[r.ID]; id != ""; id = next[id] {
		before = append(before, byID[id])
	}
	return before
}

func (s *Server) rulesAdd(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesAddParams) (any, error) {
	if !svc.MemoryOn() {
		return nil, errMemoryOff
	}
	if p.RequestID != "" {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "request " + p.RequestID + " not found"}
	}
	w, err := s.typedRule(ctx, member, p.Words, p.Reason, p.Scope, p.Until)
	if err != nil {
		return nil, err
	}
	w.Merges = p.Merges
	r, err := svc.AddMemberRule(ctx, w)
	if err != nil {
		return nil, err
	}
	return wireRule(r, s.ruleNames(ctx)), nil
}

// typedRule checks a rule a person typed: always a judged narrowing.
func (s *Server) typedRule(ctx context.Context, member domain.MemberID, words, reason string, scope *protocol.MemberRuleScope, until *protocol.MemberRuleUntil) (store.RuleWrite, error) {
	now := time.Now().UTC()
	words = strings.TrimSpace(words)
	switch {
	case words == "":
		return store.RuleWrite{}, &memberrule.FieldError{Field: "words", Reason: "is empty"}
	case len([]rune(words)) > maxRuleWords:
		return store.RuleWrite{}, &memberrule.FieldError{Field: "words", Reason: "is longer than 500 characters"}
	case len([]rune(reason)) > maxRuleReason:
		return store.RuleWrite{}, &memberrule.FieldError{Field: "reason", Reason: "is longer than 300 characters"}
	}
	w := store.RuleWrite{Member: member, Words: words, Source: "settings", SaidAt: now, Reason: reason, Actor: actorOf(ctx)}
	if reason != "" {
		w.ReasonBy = "person"
	}
	if err := s.ruleScope(ctx, member, scope, &w); err != nil {
		return store.RuleWrite{}, err
	}
	var err error
	if w.UntilAt, w.UntilEvent, err = memberrule.ParseUntil(until, now); err != nil {
		return store.RuleWrite{}, err
	}
	return w, nil
}

// ruleScope checks that member reaches the scope's workspace and owns its
// root session there.
func (s *Server) ruleScope(ctx context.Context, member domain.MemberID, scope *protocol.MemberRuleScope, w *store.RuleWrite) error {
	w.Workspace, w.WorkID = "", ""
	if scope == nil {
		return nil
	}
	if scope.Workspace != "" {
		if err := s.preferenceWorkspace(ctx, member, scope.Workspace); err != nil {
			return &memberrule.FieldError{Field: "scope.workspace", Reason: scope.Workspace + " not found"}
		}
		w.Workspace = domain.WorkspaceID(scope.Workspace)
	}
	if scope.SessionTree != "" {
		run, err := s.cfg.Store.GetRun(ctx, domain.RunID(scope.SessionTree))
		if err != nil || run.MemberID != member || run.RootRunID != "" && run.RootRunID != run.ID || string(run.WorkspaceID) != scope.Workspace {
			return &memberrule.FieldError{Field: "scope.session_tree", Reason: scope.SessionTree + " is not a root session of yours in the scope's workspace"}
		}
		w.WorkID = run.ID
	}
	return nil
}

func (s *Server) rulesEdit(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesEditParams) (any, error) {
	if !svc.MemoryOn() {
		return nil, errMemoryOff
	}
	if !personPresent(ctx) {
		return nil, errNoDevice
	}
	old, err := svc.GetMemberRule(ctx, member, p.ID)
	if err != nil {
		return nil, err
	}
	if p.NearestOf != "" {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "request " + p.NearestOf + " not found"}
	}
	words, reason := old.Words, old.Reason
	if p.Words != nil {
		words = *p.Words
	}
	if p.Reason != nil {
		reason = *p.Reason
	}
	scope := &protocol.MemberRuleScope{Workspace: string(old.Workspace), SessionTree: string(old.WorkID)}
	if p.Scope != nil {
		scope = nil
		if string(p.Scope) != "null" {
			if err := json.Unmarshal(p.Scope, &scope); err != nil {
				return nil, &memberrule.FieldError{Field: "scope", Reason: err.Error()}
			}
		}
	}
	w, err := s.typedRule(ctx, member, words, reason, scope, nil)
	if err != nil {
		return nil, err
	}
	w.UntilAt, w.UntilEvent = old.UntilAt, old.UntilEvent
	if p.Until != nil {
		var until *protocol.MemberRuleUntil
		if string(p.Until) != "null" {
			if err := json.Unmarshal(p.Until, &until); err != nil {
				return nil, &memberrule.FieldError{Field: "until", Reason: err.Error()}
			}
		}
		if w.UntilAt, w.UntilEvent, err = memberrule.ParseUntil(until, time.Now().UTC()); err != nil {
			return nil, err
		}
	}
	if p.Reason == nil {
		w.ReasonBy = old.ReasonBy
	}
	if !p.Judged {
		w.Predicate = old.Predicate
	}
	w.Supersedes, w.BaseChangedAt = old.ID, p.ExpectedChangedAt
	r, err := svc.AddMemberRule(ctx, w)
	if err != nil {
		return nil, err
	}
	return wireRule(r, s.ruleNames(ctx)), nil
}

func (s *Server) rulesSetState(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesSetStateParams) (any, error) {
	switch p.State {
	case "off":
		if !personPresent(ctx) {
			return nil, errNoDevice
		}
	case "active":
		if !svc.MemoryOn() {
			return nil, errMemoryOff
		}
	default:
		return nil, &memberrule.FieldError{Field: "state", Reason: p.State + " is not off or active"}
	}
	r, err := svc.SetMemberRuleState(ctx, member, p.ID, p.ExpectedChangedAt, p.State, actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return wireRule(r, s.ruleNames(ctx)), nil
}

func (s *Server) rulesUndo(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	if !svc.MemoryOn() {
		return nil, errMemoryOff
	}
	if !personPresent(ctx) {
		return nil, errNoDevice
	}
	r, restored, err := svc.UndoMemberRule(ctx, member, p.ID, actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	names := s.ruleNames(ctx)
	out := protocol.RulesUndoResult{Rule: wireRule(r, names)}
	if restored != nil {
		wr := wireRule(restored, names)
		out.Restored = &wr
	}
	return out, nil
}

func (s *Server) rulesLiftHold(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	if !personPresent(ctx) {
		return nil, errNoDevice
	}
	r, err := svc.LiftRuleHold(ctx, member, p.ID, actorOf(ctx))
	if err != nil {
		return nil, err
	}
	return wireRule(r, s.ruleNames(ctx)), nil
}

func (s *Server) rulesRemove(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	if !svc.MemoryOn() {
		return nil, errMemoryOff
	}
	if !personPresent(ctx) {
		return nil, errNoDevice
	}
	r, err := svc.RemoveLapsedRule(ctx, member, p.ID, actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return wireRule(r, s.ruleNames(ctx)), nil
}

// ruleNames names the workspaces a rule's sentence shows; a workspace that
// cannot be read shows its id.
func (s *Server) ruleNames(ctx context.Context) memberrule.Names {
	names := memberrule.Names{Workspaces: map[string]string{}}
	if ws, err := s.cfg.Store.ListWorkspaces(ctx); err == nil {
		for _, w := range ws {
			names.Workspaces[string(w.ID)] = w.Name
		}
	}
	return names
}

func wireRule(r *store.MemberRule, names memberrule.Names) protocol.MemberRule {
	out := protocol.MemberRule{ID: r.ID, Words: r.Words, Enforcement: r.Enforcement,
		Scope:   protocol.MemberRuleScope{Workspace: string(r.Workspace), SessionTree: string(r.WorkID)},
		UntilAt: r.UntilAt, SaidAt: r.SaidAt, Reason: r.Reason, ReasonBy: r.ReasonBy, Source: r.Source, State: r.State,
		EndedReason: r.EndedReason, Held: r.Held, Lapsed: r.State == "retired" && r.EndedReason == "lapsed", Supersedes: r.Supersedes,
		AppliedCount: r.AppliedCount, LastAppliedAt: r.LastAppliedAt, CreatedAt: r.CreatedAt, ChangedAt: r.ChangedAt}
	if kind, session, ok := strings.Cut(r.UntilEvent, ":"); ok {
		out.UntilEvent = &protocol.MemberRuleUntilEvent{Kind: kind, Session: session}
	}
	if r.Predicate != nil {
		if p, err := memberrule.ParsePredicate(r.Predicate); err == nil {
			out.Predicate = &p
			out.Sentence = memberrule.Sentence(&p, memberrule.Scope{Workspace: string(r.Workspace), WorkID: string(r.WorkID),
				UntilAt: r.UntilAt, UntilEvent: r.UntilEvent}, names)
		}
	}
	return out
}
