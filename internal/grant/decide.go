// Package grant decides whether a member's grant lets their delegate make
// a call without asking, as docs/plans/2026-12-04-assistant-liaison.md
// (Grants, Enforcement) sets out.
package grant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Kind is what a decision lets the caller do.
type Kind int

const (
	// Rules: no grant passes the call; an approval rule, auto-approval or a
	// card decides it, as without grants.
	Rules Kind = iota
	// CardOnly: a connector turn whose scopes, as they are now, do not
	// cover the method; only a card passes it.
	CardOnly
	// Pass: the grant covers the call; it runs without a card.
	Pass
	// Park: no running turn vouches for the call of a member who uses
	// grants; it waits on a card and never runs without one.
	Park
	// Refuse: no running turn vouches for the call and no card may pass
	// it: restricted, another member's session, paused or revoked.
	Refuse
)

// Origin is the turn a call came from. Running is false when no queued
// turn runs: nothing vouches for the call, so no grant passes it, and for
// a member who uses grants it is unattended.
type Origin struct {
	Name      string
	Connector bool
	Scopes    []string
	Running   bool
}

// Call is one call of member's delegate. Confirmed marks a call the
// approver judges, as opposed to a reversible one; OtherMember is the
// card's mark of a call on another member's session or account.
type Call struct {
	Origin      Origin
	Member      domain.MemberID
	Method      string
	Params      json.RawMessage
	Confirmed   bool
	OtherMember bool
}

// Decision is Decide's answer. A Pass names the capability, the grant
// version and the need the call answers.
type Decision struct {
	Kind         Kind
	Reason       string
	Capability   store.GrantCapability
	GrantID      string
	GrantVersion int
	NeedKey      string
	// Held marks a CardOnly from the hold since turning the Assistant off.
	Held bool
}

// Store is what Decide reads.
type Store interface {
	DelegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*store.Authority, error)
	DelegateEngaged(ctx context.Context, member domain.MemberID) (bool, error)
	GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error)
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	QuestionByID(ctx context.Context, id string) (*store.Question, error)
	AssistantSettings(ctx context.Context, member domain.MemberID) (store.AssistantSettings, error)
}

// Decider decides calls. Scopes names the connector scopes, any one of
// which lets a connector call a method, and QuestionScopes those that let
// it answer a question.
type Decider struct {
	Store          Store
	Scopes         func(method string) []string
	QuestionScopes func(q *store.Question) []string
	Now            func() time.Time
	// Holds is the server's assistant-wake option: only with it on does
	// the hold since turning the Assistant off keep rules, grants and
	// auto-approval from passing a call.
	Holds bool
	// Actions is the server's assistant-actions option: while it is on, a
	// launch naming permission_prompts or branch, and an answer to a later
	// version of a question, runs only from a card.
	Actions bool
}

// RuleMethods are the methods an approval rule or auto-approval may pass.
var RuleMethods = []string{protocol.MethodRunLaunch, protocol.MethodRunInject, protocol.MethodRunKill, protocol.MethodEnvSave}

// restricted is never granted (the plan's restricted list, as the
// Assistant's methods reach it).
var restricted = []string{
	protocol.MethodTemplateLaunch, protocol.MethodEnvSave, protocol.MethodLaunchDefaultsSet, protocol.MethodRunProtect,
	protocol.MethodRunHandoff, protocol.MethodRunAdopt, protocol.MethodMemoryPin, protocol.MethodMemoryUnpin,
	protocol.MethodAssistantRemember, protocol.MethodAssistantForget, protocol.MethodRunDiscard,
	protocol.MethodRunReview,
}

// ungranted are the methods that change state but no capability names.
var ungranted = []string{protocol.MethodMemoryAdd, protocol.MethodAssistantMyMemoryWrite, protocol.MethodAssistantMyMemoryRetire,
	protocol.MethodAssistantPresent}

var capabilities = map[string]store.GrantCapability{
	protocol.MethodQuestionAnswer:  store.CapAnswerQuestions,
	protocol.MethodRunInputRespond: store.CapAnswerPermissions,
	protocol.MethodRunInject:       store.CapActMessage,
	protocol.MethodRunRoomPost:     store.CapActMessage,
	protocol.MethodRunLaunch:       store.CapActLaunch,
	protocol.MethodRunRelaunch:     store.CapActLaunch,
	protocol.MethodRunModeSwitch:   store.CapActSteer,
	protocol.MethodRunPause:        store.CapActSteer,
	protocol.MethodRunResume:       store.CapActSteer,
	protocol.MethodRunKill:         store.CapActClose,
	protocol.MethodRunClose:        store.CapActClose,
	protocol.MethodRunArchive:      store.CapActClose,
	protocol.MethodRunPRCreate:     store.CapActPRCreate,
	protocol.MethodRunPRMerge:      store.CapMergeWhen,
	protocol.MethodWatchCreate:     store.CapObserve,
	protocol.MethodWatchUpdate:     store.CapObserve,
	protocol.MethodWatchDelete:     store.CapObserve,
}

// released are the capabilities a grant may pass so far: decision D1
// gives R2 observe and answering questions, and observe gates no call.
var released = []store.GrantCapability{store.CapAnswerQuestions}

// Grantable lists the capabilities a grant may hold in this release: observe
// and the released ones. A grant holding a later capability would widen
// when a release adds it, which only a person may do.
func Grantable() []store.GrantCapability {
	return append([]store.GrantCapability{store.CapObserve}, released...)
}

// Capability is the capability a grant needs for method; restricted is
// true for a method no grant passes, and ok false for one no capability
// names. A confirmed watch.create or watch.update relays, which is
// act.message.
func Capability(method string, confirmed bool) (c store.GrantCapability, isRestricted, ok bool) {
	if slices.Contains(restricted, method) {
		return "", true, false
	}
	c, ok = capabilities[method]
	if confirmed && (method == protocol.MethodWatchCreate || method == protocol.MethodWatchUpdate) {
		c = store.CapActMessage
	}
	return c, false, ok
}

// Acts reports whether method changes state: it names a capability, is
// restricted, or is ungranted.
func Acts(method string) bool {
	_, ok := capabilities[method]
	return ok || slices.Contains(restricted, method) || slices.Contains(ungranted, method)
}

// Covers reports whether a call of method from o may pass without a card
// as far as connector scopes go: any turn not from a connector, or one
// whose connector holds one of the scopes method needs, which scopes names
// (none for a method no connector may call).
func Covers(o Origin, method string, scopes func(method string) []string) bool {
	if !o.Connector {
		return true
	}
	return scopes != nil && holdsAny(o, scopes(method))
}

func holdsAny(o Origin, need []string) bool {
	return slices.ContainsFunc(need, func(s string) bool { return slices.Contains(o.Scopes, s) })
}

// Decide is the effective authority for c: not paused, the grant's current
// version (not revoked, not expired), the ceiling, the released
// capabilities and, in a connector turn, the connector's live scopes. The
// member's role stays the handler's. A Pause, or a revoked grant in the
// call's workspace, leaves a call a rule or auto-approval could pass to a
// card. A member with neither a grant nor a Pause gets Rules, as before
// grants.
func (d *Decider) Decide(ctx context.Context, c Call) (Decision, error) {
	if !c.Origin.Running {
		engaged, err := d.Store.DelegateEngaged(ctx, c.Member)
		if err != nil {
			return refuse("your grants could not be read: " + err.Error()), fmt.Errorf("grant: read whether %s uses grants: %w", c.Member, err)
		}
		if engaged {
			return d.Unattended(ctx, c)
		}
	}
	if d.Actions && LaunchNeedsCard(c.Method, c.Params) {
		return Decision{Kind: CardOnly, Reason: c.Method + " with permission_prompts or branch runs only from a card you approve"}, nil
	}
	if !Covers(c.Origin, c.Method, d.Scopes) {
		return Decision{Kind: CardOnly, Reason: "the connector's scopes do not cover " + c.Method}, nil
	}
	if c.Confirmed && d.Holds {
		st, err := d.Store.AssistantSettings(ctx, c.Member)
		if err != nil {
			return Decision{Kind: CardOnly}, fmt.Errorf("grant: read the Assistant hold: %w", err)
		}
		if st.HeldSince != nil {
			return Decision{Kind: CardOnly, Held: true, Reason: "held since " + st.HeldSince.UTC().Format(time.RFC3339) +
				": your rules, grants and auto-approval pass nothing until you resume them"}, nil
		}
	}
	// With no turn, a member who uses no grants was read above.
	if c.Origin.Running && c.Confirmed && !c.OtherMember && slices.Contains(RuleMethods, c.Method) {
		return d.stopped(ctx, c)
	}
	capability, isRestricted, ok := Capability(c.Method, c.Confirmed)
	if c.Method == protocol.MethodRunResume && d.resumesEnded(ctx, c) {
		capability = store.CapActLaunch
	}
	switch {
	case isRestricted:
		return rules(c.Method + " is never granted"), nil
	case !ok:
		return rules("no capability names " + c.Method), nil
	case !slices.Contains(released, capability):
		return rules(string(capability) + " is not granted in this release"), nil
	case c.OtherMember:
		return rules("another member's session is never granted"), nil
	case !c.Origin.Running:
		return rules("no running turn vouches for the call"), nil
	}
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](c.Params)
	if err != nil || p.QuestionID == "" {
		return rules("the call names no question"), nil
	}
	if p.OptionID == "" || p.Text != "" {
		return rules("a grant answers only with one of the question's options"), nil
	}
	q, err := d.Store.QuestionByID(ctx, p.QuestionID)
	if errors.Is(err, store.ErrNotFound) {
		return rules("question " + p.QuestionID + " not found"), nil
	}
	if err != nil {
		return rules(""), fmt.Errorf("grant: read question %s: %w", p.QuestionID, err)
	}
	switch {
	case c.Origin.Connector && !holdsAny(c.Origin, d.QuestionScopes(q)):
		return Decision{Kind: CardOnly, Reason: "the connector's scopes do not cover answering question " + q.ID}, nil
	case q.InPerson:
		return rules("question " + q.ID + " is for a person"), nil
	case d.Actions && (q.Version > 1 || p.Version > 1):
		return Decision{Kind: CardOnly, Reason: "an answer to a later version of question " + q.ID + " runs only from a card you approve"}, nil
	case q.State != protocol.QuestionOpen:
		return rules("question " + q.ID + " is " + q.State + "; only a person answers it now"), nil
	case !slices.ContainsFunc(q.Options, func(o store.QuestionOption) bool { return o.ID == p.OptionID }):
		return rules("question " + q.ID + " has no option " + p.OptionID), nil
	}
	run, err := d.Store.GetRun(ctx, q.RunID)
	if errors.Is(err, store.ErrNotFound) {
		return rules("session " + string(q.RunID) + " not found"), nil
	}
	if err != nil {
		return rules(""), fmt.Errorf("grant: read session %s: %w", q.RunID, err)
	}
	if run.MemberID != c.Member || run.AdoptionNeeded {
		return rules("session " + string(run.ID) + " is not the member's own, or they received it and have not adopted it"), nil
	}
	a, err := d.Store.DelegateAuthority(ctx, c.Member, run.WorkspaceID)
	if errors.Is(err, store.ErrNotFound) {
		return rules("workspace " + string(run.WorkspaceID) + " not found"), nil
	}
	if err != nil {
		return rules(""), fmt.Errorf("grant: read the grant in %s: %w", run.WorkspaceID, err)
	}
	dec := Holds(a, run.WorkspaceID, capability, d.Now())
	if dec.Kind == Pass {
		dec.NeedKey = domain.QuestionNeed(q.ID)
	}
	return dec, nil
}

// resumesEnded reports a run.resume of an ended session, which reopens it
// as run.relaunch does and so needs what a launch needs. A session that
// cannot be read is left to the handler.
func (d *Decider) resumesEnded(ctx context.Context, c Call) bool {
	p, err := protocol.DecodeParams[protocol.RunResumeParams](c.Params)
	if err != nil || p.RunID == "" {
		return false
	}
	run, err := d.Store.GetRun(ctx, domain.RunID(p.RunID))
	return err == nil && run.Status.Terminal()
}

// Holds is whether a, a member's authority in workspace ws, lets their
// delegate use capability at now: a Pass naming the grant version, or why
// not. It reads no turn, connector or call.
func Holds(a *store.Authority, ws domain.WorkspaceID, capability store.GrantCapability, now time.Time) Decision {
	g := a.Grant
	switch {
	case !slices.Contains(released, capability):
		return rules(string(capability) + " is not granted in this release")
	case g == nil:
		return rules("no grant in workspace " + string(ws))
	case a.Pause != nil:
		return paused(a.Pause)
	case g.Revoked:
		return revoked(ws)
	case g.ExpiresAt != nil && !now.Before(*g.ExpiresAt):
		return rules("the grant expired at " + g.ExpiresAt.UTC().Format(time.RFC3339))
	case !slices.Contains(g.Capabilities, capability):
		return rules("the grant does not hold " + string(capability))
	case !slices.Contains(a.Ceiling.Capabilities, capability):
		return rules("the workspace's ceiling does not allow " + string(capability))
	}
	return Decision{Kind: Pass, Capability: capability, GrantID: g.ID, GrantVersion: g.Version}
}

// Observes is whether a lets the delegate observe at now: a grant that is
// not paused, revoked or expired holds a capability the ceiling allows.
// Observe is the least capability, so any of them observes.
func Observes(a *store.Authority, now time.Time) bool {
	g := a.Grant
	if g == nil || a.Pause != nil || g.Revoked || g.ExpiresAt != nil && !now.Before(*g.ExpiresAt) {
		return false
	}
	return slices.ContainsFunc(g.Capabilities, func(c store.GrantCapability) bool { return slices.Contains(a.Ceiling.Capabilities, c) })
}

// stopped decides a call a rule or auto-approval could pass: CardOnly
// while the member is paused or their grant in any workspace the call acts
// in is revoked, else Rules. A store fault leaves it to a card.
func (d *Decider) stopped(ctx context.Context, c Call) (Decision, error) {
	engaged, err := d.Store.DelegateEngaged(ctx, c.Member)
	if err != nil {
		return Decision{Kind: CardOnly}, fmt.Errorf("grant: read whether grants apply: %w", err)
	}
	if !engaged {
		return rules("no grant or Pause"), nil
	}
	pause, err := d.Store.GetPause(ctx, c.Member)
	if err != nil {
		return Decision{Kind: CardOnly}, fmt.Errorf("grant: read the Pause: %w", err)
	}
	if pause != nil {
		return paused(pause), nil
	}
	workspaces, err := d.workspaces(ctx, c)
	if err != nil {
		return Decision{Kind: CardOnly}, err
	}
	for _, ws := range workspaces {
		a, aerr := d.Store.DelegateAuthority(ctx, c.Member, ws)
		if errors.Is(aerr, store.ErrNotFound) {
			continue
		}
		if aerr != nil {
			return Decision{Kind: CardOnly}, fmt.Errorf("grant: read the grant in %s: %w", ws, aerr)
		}
		if a.Grant != nil && a.Grant.Revoked {
			return revoked(ws), nil
		}
	}
	return rules("the grant is not paused or revoked"), nil
}

// workspaces are those c acts in: a launch's workspace and extra
// workspaces, or those of the session it names. An unknown session acts in
// none; its handler refuses it.
func (d *Decider) workspaces(ctx context.Context, c Call) ([]domain.WorkspaceID, error) {
	if c.Method == protocol.MethodRunLaunch {
		p, err := protocol.DecodeParams[protocol.RunLaunchParams](c.Params)
		if err != nil {
			return nil, nil
		}
		out := []domain.WorkspaceID{domain.WorkspaceID(p.WorkspaceID)}
		for _, id := range p.ExtraWorkspaceIDs {
			out = append(out, domain.WorkspaceID(id))
		}
		return out, nil
	}
	var p struct {
		RunID domain.RunID `json:"run_id"`
	}
	if json.Unmarshal(c.Params, &p) != nil || p.RunID == "" {
		return nil, nil
	}
	run, err := d.Store.GetRun(ctx, p.RunID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("grant: read session %s: %w", p.RunID, err)
	}
	return append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...), nil
}

func paused(p *store.Pause) Decision {
	return Decision{Kind: CardOnly, Reason: "paused at " + p.PausedAt.UTC().Format(time.RFC3339) + " from " + p.Via}
}

func revoked(ws domain.WorkspaceID) Decision {
	return Decision{Kind: CardOnly, Reason: "the grant in workspace " + string(ws) + " is revoked"}
}

// Unattended is the plan's Unattended column for a call no running turn
// vouches for, whether or not the member uses grants. Until wake turns
// vouch for calls, a grant passes none of them: what is not refused parks,
// and approval rules and auto-approval are never read (D3).
func (d *Decider) Unattended(ctx context.Context, c Call) (Decision, error) {
	if _, isRestricted, _ := Capability(c.Method, c.Confirmed); isRestricted {
		return refuse(c.Method + " is never granted, and no running turn of your Assistant asked for it"), nil
	}
	if c.OtherMember {
		return refuse("no running turn of your Assistant asked for it, and it acts on another member's session"), nil
	}
	pause, err := d.Store.GetPause(ctx, c.Member)
	if err != nil {
		return refuse("your Pause could not be read: " + err.Error()), fmt.Errorf("grant: read the Pause: %w", err)
	}
	if pause != nil {
		return refuse(paused(pause).Reason), nil
	}
	var run *domain.Run
	var workspace domain.WorkspaceID
	var workspaces []domain.WorkspaceID
	if c.Method == protocol.MethodRunLaunch {
		if p, perr := protocol.DecodeParams[protocol.RunLaunchParams](c.Params); perr == nil {
			workspace = domain.WorkspaceID(p.WorkspaceID)
			for _, id := range p.ExtraWorkspaceIDs {
				workspaces = append(workspaces, domain.WorkspaceID(id))
			}
		}
	} else {
		run, workspace, err = d.target(ctx, c.Params)
		if errors.Is(err, store.ErrNotFound) {
			return refuse(err.Error()), nil
		}
		if err != nil {
			return refuse(err.Error()), err
		}
		if run != nil && run.MemberID != c.Member {
			return refuse("no running turn of your Assistant asked for it, and session " + string(run.ID) + " is another member's"), nil
		}
		if run != nil {
			workspaces = run.ExtraWorkspaces()
		}
	}
	if workspace != "" {
		workspaces = append([]domain.WorkspaceID{workspace}, workspaces...)
	}
	for _, ws := range workspaces {
		var a *store.Authority
		a, err = d.Store.DelegateAuthority(ctx, c.Member, ws)
		if errors.Is(err, store.ErrNotFound) && ws != workspace {
			continue
		}
		if errors.Is(err, store.ErrNotFound) {
			return refuse("workspace " + string(ws) + " not found"), nil
		}
		if err != nil {
			return refuse(err.Error()), fmt.Errorf("grant: read the grant in %s: %w", ws, err)
		}
		if a.Grant != nil && a.Grant.Revoked {
			return refuse("your grant in workspace " + string(ws) + " is revoked"), nil
		}
	}
	return Decision{Kind: Park, Reason: "no running turn of your Assistant vouches for it"}, nil
}

// target is the session and workspace a call names, resolved on the
// server: run_id, a question's session, or else workspace_id.
func (d *Decider) target(ctx context.Context, params json.RawMessage) (*domain.Run, domain.WorkspaceID, error) {
	var p struct {
		RunID       string `json:"run_id"`
		QuestionID  string `json:"question_id"`
		WorkspaceID string `json:"workspace_id"`
	}
	_ = json.Unmarshal(params, &p)
	id := domain.RunID(p.RunID)
	if id == "" && p.QuestionID != "" {
		q, err := d.Store.QuestionByID(ctx, p.QuestionID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, "", fmt.Errorf("question %s: %w", p.QuestionID, err)
		}
		if err != nil {
			return nil, "", fmt.Errorf("grant: read question %s: %w", p.QuestionID, err)
		}
		id = q.RunID
	}
	if id == "" {
		return nil, domain.WorkspaceID(p.WorkspaceID), nil
	}
	run, err := d.Store.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", fmt.Errorf("session %s: %w", id, err)
	}
	if err != nil {
		return nil, "", fmt.Errorf("grant: read session %s: %w", id, err)
	}
	return run, run.WorkspaceID, nil
}

// Relay decides a watch relay into run, which writes into it with no turn:
// for a member who uses grants, never while paused and never into another
// member's session. The card that approved the relay stays its authority.
func (d *Decider) Relay(ctx context.Context, member domain.MemberID, run *domain.Run) (Decision, error) {
	engaged, err := d.Store.DelegateEngaged(ctx, member)
	if err != nil {
		return refuse("your grants could not be read: " + err.Error()), fmt.Errorf("grant: read whether %s uses grants: %w", member, err)
	}
	if !engaged {
		return rules("no grants"), nil
	}
	pause, err := d.Store.GetPause(ctx, member)
	switch {
	case err != nil:
		return refuse("your Pause could not be read: " + err.Error()), fmt.Errorf("grant: read the Pause: %w", err)
	case pause != nil:
		return refuse(paused(pause).Reason), nil
	case run.MemberID != member:
		return refuse("session " + string(run.ID) + " is another member's, and your Assistant writes into it only in a turn"), nil
	}
	return rules("the relay's card approved it"), nil
}

func rules(reason string) Decision { return Decision{Kind: Rules, Reason: reason} }

func refuse(reason string) Decision { return Decision{Kind: Refuse, Reason: reason} }

type passKey struct{}

// Passed is a call a grant passed, as its audit entry records it.
type Passed struct {
	Origin       string
	NeedKey      string
	GrantID      string
	GrantVersion int
}

// WithPass marks ctx as carrying a call p passed.
func WithPass(ctx context.Context, p Passed) context.Context {
	return context.WithValue(ctx, passKey{}, p)
}

// PassOf returns the pass WithPass put on ctx.
func PassOf(ctx context.Context) (Passed, bool) {
	p, ok := ctx.Value(passKey{}).(Passed)
	return p, ok
}

type voucherKey struct{}

// Voucher is what vouches for a delegate's call: Turn, the queued turn
// that asked for it and still runs; Card, the card a person approved for it.
type Voucher struct {
	Turn string
	Card string
}

// WithVoucher marks ctx as carrying v.
func WithVoucher(ctx context.Context, v Voucher) context.Context {
	return context.WithValue(ctx, voucherKey{}, v)
}

// VoucherOf returns the voucher WithVoucher put on ctx.
func VoucherOf(ctx context.Context) Voucher {
	v, _ := ctx.Value(voucherKey{}).(Voucher)
	return v
}
