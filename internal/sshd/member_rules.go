package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberrule"
	"github.com/3xDevOps/cloudfield/internal/memfile"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// MemberRuleService keeps each member's rules for the Rules page; every
// method takes the member first.
type MemberRuleService interface {
	// MemoryOn is whether the server's -assistant-memory switch is on.
	AssistantMemoryOn() bool
	// HasMemberRules is whether the member saved any rule; with the switch
	// off only such a member reaches the Rules page.
	HasMemberRules(ctx context.Context, member domain.MemberID) (bool, error)
	ListMemberRules(ctx context.Context, member domain.MemberID, q store.RuleList) ([]store.MemberRule, error)
	GetMemberRule(ctx context.Context, member domain.MemberID, id string) (*store.MemberRule, error)
	MemberRuleEvents(ctx context.Context, member domain.MemberID, id string) ([]store.RuleEvent, error)
	AddMemberRule(ctx context.Context, w store.RuleWrite) (*store.MemberRule, error)
	ParkedPresentRule(ctx context.Context, member domain.MemberID, id, hash string) (store.PresentRequest, error)
	AddMemberRuleFromRequest(ctx context.Context, w store.RuleWrite, id, hash string, nearest json.RawMessage) (*store.MemberRule, store.PresentRequest, error)
	PresentRuleRequestsNaming(ctx context.Context, member domain.MemberID, ruleID string) ([]store.PresentRequest, error)
	SavedPresentRule(ctx context.Context, member domain.MemberID, id string) (store.PresentRequest, error)
	PresentRuleRequestsOfEntry(ctx context.Context, member domain.MemberID, id string) ([]store.PresentRequest, error)
	SetMemberRuleState(ctx context.Context, member domain.MemberID, id string, expected time.Time, state string, by store.RuleActor, now time.Time) (*store.MemberRule, error)
	UndoMemberRule(ctx context.Context, member domain.MemberID, id string, by store.RuleActor, now time.Time) (*store.MemberRule, *store.MemberRule, error)
	LiftRuleHold(ctx context.Context, member domain.MemberID, id string, by store.RuleActor) (*store.MemberRule, error)
	RemoveLapsedRule(ctx context.Context, member domain.MemberID, id string, by store.RuleActor, now time.Time) (*store.MemberRule, error)
	KeepLapsedRule(ctx context.Context, member domain.MemberID, id string, expected time.Time, untilAt *time.Time, untilEvent string, by store.RuleActor, now time.Time) (*store.MemberRule, error)
	RulesForMemory(ctx context.Context, member domain.MemberID, now time.Time) (rules []memfile.Rule, left []string, err error)
}

const (
	maxRuleWords  = 500
	maxRuleReason = 300
)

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
		if !svc.AssistantMemoryOn() {
			has, err := svc.HasMemberRules(ctx, member)
			if err != nil {
				return nil, ruleError(name, err)
			}
			if !has {
				return nil, ruleError(name, errMemoryOff)
			}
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

// actorOf is who changed a rule: the device or tailnet node of the person
// present, if any.
func (s *Server) actorOf(ctx context.Context) store.RuleActor {
	device, _ := s.PersonPresent(ctx)
	return store.RuleActor{Via: "cloudfield", Device: device}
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
	rules, left, err := svc.RulesForMemory(ctx, member, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	v, err := s.ruleView(ctx, svc, member)
	if err != nil {
		return nil, err
	}
	out := protocol.RulesListResult{Rules: make([]protocol.MemberRule, 0, len(rows)),
		Budget: protocol.RulesBudget{Bytes: memfile.RulesBytes(rules), Limit: memfile.RulesBudget, LeftIDs: append([]string{}, left...)}}
	for i := range rows {
		out.Rules = append(out.Rules, v.wire(&rows[i]))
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
	v, err := s.ruleView(ctx, svc, member)
	if err != nil {
		return nil, err
	}
	out := protocol.RulesReadResult{Rule: v.wire(r), Chain: []protocol.MemberRule{}, Events: make([]protocol.MemberRuleEvent, 0, len(evs))}
	for _, c := range ruleChain(r, v.all) {
		out.Chain = append(out.Chain, v.wire(&c))
	}
	for _, e := range evs {
		out.Events = append(out.Events, protocol.MemberRuleEvent{Kind: e.Kind, At: e.At, Via: e.Via, Device: e.Device})
	}
	return out, nil
}

// ruleChain is every rule r replaced by Edit, r itself, and every rule
// that replaced it, oldest first.
func ruleChain(r *store.MemberRule, all []store.MemberRule) []store.MemberRule {
	byID := map[string]store.MemberRule{}
	next := map[string]string{}
	for _, x := range all {
		byID[x.ID] = x
		if x.Supersedes != "" {
			next[x.Supersedes] = x.ID
		}
	}
	chain := []store.MemberRule{*r}
	for id := r.Supersedes; id != ""; id = byID[id].Supersedes {
		chain = append([]store.MemberRule{byID[id]}, chain...)
	}
	for id := next[r.ID]; id != ""; id = next[id] {
		chain = append(chain, byID[id])
	}
	return chain
}

func (s *Server) rulesAdd(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesAddParams) (any, error) {
	if !svc.AssistantMemoryOn() {
		return nil, errMemoryOff
	}
	if len(p.Merges) > 0 {
		if _, ok := s.PersonPresent(ctx); !ok {
			return nil, errNoDevice
		}
	}
	if p.RequestID != "" {
		return s.rulesAddRequest(svc, ctx, member, p)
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
	return s.ruleResult(ctx, svc, member, r)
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
	w := store.RuleWrite{Member: member, Words: words, Source: "settings", SaidAt: now, Reason: reason, Actor: s.actorOf(ctx)}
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
	if !svc.AssistantMemoryOn() {
		return nil, errMemoryOff
	}
	if _, ok := s.PersonPresent(ctx); !ok {
		return nil, errNoDevice
	}
	old, err := svc.GetMemberRule(ctx, member, p.ID)
	if err != nil {
		return nil, err
	}
	if old.State == "retired" && old.EndedReason == "lapsed" {
		return s.rulesKeep(svc, ctx, member, old, p)
	}
	var nearest json.RawMessage
	if p.NearestOf != "" {
		if p.Judged {
			return nil, &memberrule.FieldError{Field: "nearest_of", Reason: "send nearest_of or judged, not both"}
		}
		if nearest, err = s.nearestOf(ctx, svc, member, old, p.NearestOf); err != nil {
			return nil, err
		}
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
			if err = json.Unmarshal(p.Scope, &scope); err != nil {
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
			if err = json.Unmarshal(p.Until, &until); err != nil {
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
	switch {
	case nearest != nil:
		w.Predicate = nearest
	case !p.Judged:
		w.Predicate = old.Predicate
	}
	w.Supersedes, w.BaseChangedAt = old.ID, p.ExpectedChangedAt
	var r *store.MemberRule
	save := func() (err error) {
		r, err = svc.AddMemberRule(ctx, w)
		return err
	}
	// A rule from a preference that keeps no versions is changed in place,
	// so its preference's replaced text is recorded as a preference edit's.
	origin := ""
	if old.FromPreference && !old.KeepsHistory && old.EntryID != "" && w.Words != old.Words {
		e, gerr := s.cfg.Store.GetMemoryEntry(ctx, member, old.EntryID, memstore.AudiencePage)
		if gerr != nil {
			return nil, gerr
		}
		origin = e.PrefOrigin
	}
	switch prefs := s.cfg.Services.Preferences; {
	case origin == "":
		err = save()
	case prefs == nil:
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "preference service not configured"}
	default:
		err = prefs.RecordEdit(ctx, member, origin, save)
	}
	if err != nil {
		return nil, err
	}
	return s.ruleResult(ctx, svc, member, r)
}

// rulesKeep is Edit of a lapsed rule, Keep: it applies again as it was,
// until the new end. Its scope is checked again.
func (s *Server) rulesKeep(svc MemberRuleService, ctx context.Context, member domain.MemberID, old *store.MemberRule, p protocol.RulesEditParams) (any, error) {
	if p.Words != nil || p.Reason != nil || p.Scope != nil || p.NearestOf != "" || p.Judged {
		return nil, &memberrule.FieldError{Field: "id", Reason: old.ID + " has lapsed: keep it with a new end first, then edit it"}
	}
	var w store.RuleWrite
	if err := s.ruleScope(ctx, member, &protocol.MemberRuleScope{Workspace: string(old.Workspace), SessionTree: string(old.WorkID)}, &w); err != nil {
		return nil, err
	}
	untilAt, untilEvent := old.UntilAt, old.UntilEvent
	if p.Until != nil {
		var until *protocol.MemberRuleUntil
		if string(p.Until) != "null" {
			if err := json.Unmarshal(p.Until, &until); err != nil {
				return nil, &memberrule.FieldError{Field: "until", Reason: err.Error()}
			}
		}
		var err error
		if untilAt, untilEvent, err = memberrule.ParseUntil(until, time.Now().UTC()); err != nil {
			return nil, err
		}
	}
	r, err := svc.KeepLapsedRule(ctx, member, old.ID, p.ExpectedChangedAt, untilAt, untilEvent, s.actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return s.ruleResult(ctx, svc, member, r)
}

// nearestOf is the validated nearest predicate the member's saved rule
// request id offered for old or a version of it; a predicate reaches a rule
// only this way, never typed.
func (s *Server) nearestOf(ctx context.Context, svc MemberRuleService, member domain.MemberID, old *store.MemberRule, id string) (json.RawMessage, error) {
	notFound := &protocol.Error{Code: protocol.CodeNotFound, Message: "request " + id + " not found"}
	req, err := svc.SavedPresentRule(ctx, member, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	var body struct {
		RuleID  string          `json:"rule_id"`
		Nearest json.RawMessage `json:"nearest"`
	}
	if err = json.Unmarshal([]byte(req.Body), &body); err != nil {
		return nil, fmt.Errorf("rule request %s: %w", req.ID, err)
	}
	if len(body.Nearest) == 0 || string(body.Nearest) == "null" {
		return nil, &memberrule.FieldError{Field: "nearest_of", Reason: "request " + id + " offered no predicate"}
	}
	v, err := s.ruleView(ctx, svc, member)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(ruleChain(old, v.all), func(x store.MemberRule) bool { return x.ID == body.RuleID }) {
		return nil, notFound
	}
	pred, err := memberrule.ParsePredicate(body.Nearest)
	if err != nil {
		return nil, err
	}
	if err = memberrule.Validate(pred); err != nil {
		return nil, err
	}
	return json.Marshal(pred)
}

func (s *Server) rulesSetState(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.RulesSetStateParams) (any, error) {
	switch p.State {
	case "off":
		if _, ok := s.PersonPresent(ctx); !ok {
			return nil, errNoDevice
		}
	case "active":
		if !svc.AssistantMemoryOn() {
			return nil, errMemoryOff
		}
		if _, ok := s.PersonPresent(ctx); !ok {
			return nil, errNoDevice
		}
	default:
		return nil, &memberrule.FieldError{Field: "state", Reason: p.State + " is not off or active"}
	}
	r, err := svc.SetMemberRuleState(ctx, member, p.ID, p.ExpectedChangedAt, p.State, s.actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return s.ruleResult(ctx, svc, member, r)
}

func (s *Server) rulesUndo(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	if !svc.AssistantMemoryOn() {
		return nil, errMemoryOff
	}
	if _, ok := s.PersonPresent(ctx); !ok {
		return nil, errNoDevice
	}
	r, restored, err := svc.UndoMemberRule(ctx, member, p.ID, s.actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	v, err := s.ruleView(ctx, svc, member)
	if err != nil {
		return nil, err
	}
	if err = s.replaceRuleChips(ctx, svc, member, r.ID, protocol.PresentWithdrawn); err != nil {
		return nil, err
	}
	out := protocol.RulesUndoResult{Rule: v.wire(r)}
	if restored != nil {
		wr := v.wire(restored)
		out.Restored = &wr
	}
	return out, nil
}

func (s *Server) rulesLiftHold(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	if _, ok := s.PersonPresent(ctx); !ok {
		return nil, errNoDevice
	}
	r, err := svc.LiftRuleHold(ctx, member, p.ID, s.actorOf(ctx))
	if err != nil {
		return nil, err
	}
	return s.ruleResult(ctx, svc, member, r)
}

func (s *Server) rulesRemove(svc MemberRuleService, ctx context.Context, member domain.MemberID, p protocol.MemberRuleIDParams) (any, error) {
	if !svc.AssistantMemoryOn() {
		return nil, errMemoryOff
	}
	if _, ok := s.PersonPresent(ctx); !ok {
		return nil, errNoDevice
	}
	r, err := svc.RemoveLapsedRule(ctx, member, p.ID, s.actorOf(ctx), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return s.ruleResult(ctx, svc, member, r)
}

// ruleView is what a rule's row shows besides the rule: the names of its
// workspaces and session trees, every rule of the member, for the length
// of its supersede chain, the member's approval rules a narrowing
// overrides, and the cards that wait on the member because of a rule.
type ruleView struct {
	names     memberrule.Names
	all       []store.MemberRule
	approvals []store.AssistantRule
	waiting   map[string]*protocol.MemberRuleWaiting
	// entries is each rules/ entry's current version and path.
	entries map[string]memstore.Entry
	actor   permissions.Actor
}

// ruleView reads the member's rules and the names their rows show; a name
// that cannot be read is left empty.
func (s *Server) ruleView(ctx context.Context, svc MemberRuleService, member domain.MemberID) (ruleView, error) {
	all, err := svc.ListMemberRules(ctx, member, store.RuleList{View: "all"})
	if err != nil {
		return ruleView{}, err
	}
	v := ruleView{all: all, names: memberrule.Names{Workspaces: map[string]string{}, Sessions: map[string]string{}}}
	if v.actor, err = resolveActor(ctx, s.cfg.Store, member); err != nil {
		return ruleView{}, err
	}
	if ws, werr := s.cfg.Store.ListWorkspaces(ctx); werr == nil {
		for _, w := range ws {
			if v.actor.Reaches(w.ID) {
				v.names.Workspaces[string(w.ID)] = w.Name
			}
		}
	}
	for _, r := range all {
		sessions := []string{string(r.WorkID)}
		if _, id, ok := strings.Cut(r.UntilEvent, ":"); ok {
			sessions = append(sessions, id)
		}
		for _, id := range sessions {
			if _, seen := v.names.Sessions[id]; id == "" || seen {
				continue
			}
			v.names.Sessions[id] = ""
			if run, rerr := s.cfg.Store.GetRun(ctx, domain.RunID(id)); rerr == nil && run.MemberID == member {
				v.names.Sessions[id] = run.Title
			}
		}
	}
	if v.approvals, err = s.cfg.Store.AssistantRules(ctx, member); err != nil {
		return ruleView{}, err
	}
	if v.waiting, err = s.ruleWaiting(ctx, member); err != nil {
		return ruleView{}, err
	}
	if v.entries, err = s.ruleEntryVersions(ctx, member); err != nil {
		return ruleView{}, err
	}
	return v, nil
}

// ruleEntryVersions is the current version and path of each of member's rules/
// entries, in every state.
func (s *Server) ruleEntryVersions(ctx context.Context, member domain.MemberID) (map[string]memstore.Entry, error) {
	out := map[string]memstore.Entry{}
	q := memstore.List{Kind: memstore.KindRule, Audience: memstore.AudiencePage}
	for {
		entries, page, err := s.cfg.Store.ListMemoryEntries(ctx, member, q)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			out[e.ID] = e
		}
		if page.Next == "" {
			return out, nil
		}
		q.Cursor = page.Next
	}
}

// ruleWaiting is, per rule id, the member's pending cards that rule asked
// for, oldest first.
func (s *Server) ruleWaiting(ctx context.Context, member domain.MemberID) (map[string]*protocol.MemberRuleWaiting, error) {
	cards, err := s.cfg.Store.AssistantCards(ctx, member, protocol.AssistantCardPending)
	if err != nil {
		return nil, err
	}
	out := map[string]*protocol.MemberRuleWaiting{}
	for _, c := range cards {
		var conf protocol.AssistantConfirmation
		if err = json.Unmarshal([]byte(c.Card), &conf); err != nil {
			return nil, fmt.Errorf("card %s: %w", c.ID, err)
		}
		if conf.AskedBy == nil || conf.AskedBy.RuleID == "" {
			continue
		}
		item := protocol.MemberRuleWaitingItem{Kind: "card", ID: c.ID, Since: c.CreatedAt}
		var p struct {
			RunID string `json:"run_id"`
		}
		_ = json.Unmarshal([]byte(c.Params), &p)
		if p.RunID != "" {
			item.RunID = p.RunID
			if run, rerr := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID)); rerr == nil {
				item.WorkspaceID = string(run.WorkspaceID)
			}
		}
		w := out[conf.AskedBy.RuleID]
		if w == nil {
			w = &protocol.MemberRuleWaiting{OldestAt: c.CreatedAt}
			out[conf.AskedBy.RuleID] = w
		}
		w.Count++
		w.Items = append(w.Items, item)
	}
	return out, nil
}

// overrides are the member's approval rules that pass a call r, an
// enforced narrowing, now asks before: those of r's action, or of any
// action r covers, in r's workspace or every workspace r covers.
func (v ruleView) overrides(r *store.MemberRule) []string {
	if r.Enforcement != protocol.MemberRuleEnforced || r.Direction != "narrow" || r.State != "active" {
		return nil
	}
	p, err := memberrule.ParsePredicate(r.Predicate)
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range v.approvals {
		capability, gated := memberrule.GatedCapability(a.Key.Method)
		if !gated || p.Capability != "" && p.Capability != capability {
			continue
		}
		if r.Workspace != "" && a.Key.WorkspaceID != string(r.Workspace) ||
			a.Key.WorkspaceID != "" && !v.actor.Reaches(domain.WorkspaceID(a.Key.WorkspaceID)) {
			continue
		}
		out = append(out, a.ID)
	}
	return out
}

func (v ruleView) wire(r *store.MemberRule) protocol.MemberRule {
	out := protocol.MemberRule{ID: r.ID, Words: r.Words, Held: r.Held, Direction: r.Direction, Enforcement: r.Enforcement,
		WorkspaceID: string(r.Workspace), WorkID: string(r.WorkID), UntilAt: r.UntilAt, UntilEvent: r.UntilEvent,
		SaidAt: r.SaidAt, Source: r.Source, Reason: r.Reason, ReasonBy: r.ReasonBy, AppliedCount: r.AppliedCount,
		LastAppliedAt: r.LastAppliedAt, State: r.State, EndedReason: r.EndedReason,
		Lapsed: r.State == "retired" && r.EndedReason == "lapsed", ReviewedAt: r.ReviewedAt, FromPreference: r.FromPreference,
		KeepsHistory: r.KeepsHistory, Versions: len(ruleChain(r, v.all)), CreatedAt: r.CreatedAt, ChangedAt: r.ChangedAt}
	if r.Workspace != "" {
		out.WorkspaceName = v.names.Workspaces[string(r.Workspace)]
		out.Unreached = !v.actor.Reaches(r.Workspace)
	}
	if r.WorkID != "" {
		out.WorkName = v.names.Sessions[string(r.WorkID)]
	}
	if r.Held {
		at := r.ChangedAt
		out.HeldAt = &at
	}
	out.Overrides, out.Waiting = v.overrides(r), v.waiting[r.ID]
	if e, ok := v.entries[r.EntryID]; ok {
		out.EntryID, out.EntryVersion, out.EntryPath = r.EntryID, e.Version, e.Path()
	}
	if r.Predicate != nil {
		if p, err := memberrule.ParsePredicate(r.Predicate); err == nil {
			out.Sentence = memberrule.Sentence(&p, memberrule.Scope{Workspace: string(r.Workspace), WorkID: string(r.WorkID),
				UntilAt: r.UntilAt, UntilEvent: r.UntilEvent}, v.names)
		}
	}
	return out
}

// ruleResult is the answer of a method that changed one rule.
func (s *Server) ruleResult(ctx context.Context, svc MemberRuleService, member domain.MemberID, r *store.MemberRule) (any, error) {
	v, err := s.ruleView(ctx, svc, member)
	if err != nil {
		return nil, err
	}
	return protocol.MemberRuleResult{Rule: v.wire(r)}, nil
}
