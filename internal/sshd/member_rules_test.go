package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// fakeRules records each call the Rules page methods make of the store.
type fakeRules struct {
	mu     sync.Mutex
	on     bool
	calls  []string
	writes []store.RuleWrite
	actors []store.RuleActor
	// rows, when set, are the member's rules List and Get answer from.
	rows []store.MemberRule
}

func (f *fakeRules) record(call string, by store.RuleActor) *store.MemberRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	f.actors = append(f.actors, by)
	return &store.MemberRule{ID: "rul-1", Words: "ask me before merging anything", Enforcement: "judged", State: "active"}
}

func (f *fakeRules) AssistantMemoryOn() bool { return f.on }

func (f *fakeRules) HasMemberRules(context.Context, domain.MemberID) (bool, error) { return true, nil }

func (f *fakeRules) ListMemberRules(context.Context, domain.MemberID, store.RuleList) ([]store.MemberRule, error) {
	r := f.record("list", store.RuleActor{})
	if f.rows != nil {
		return f.rows, nil
	}
	return []store.MemberRule{*r}, nil
}

func (f *fakeRules) GetMemberRule(_ context.Context, _ domain.MemberID, id string) (*store.MemberRule, error) {
	r := f.record("get", store.RuleActor{})
	for i := range f.rows {
		if f.rows[i].ID == id {
			return &f.rows[i], nil
		}
	}
	return r, nil
}

func (f *fakeRules) MemberRuleEvents(context.Context, domain.MemberID, string) ([]store.RuleEvent, error) {
	return nil, nil
}

func (f *fakeRules) AddMemberRule(_ context.Context, w store.RuleWrite) (*store.MemberRule, error) {
	f.mu.Lock()
	f.writes = append(f.writes, w)
	f.mu.Unlock()
	return f.record("add", w.Actor), nil
}

func (f *fakeRules) ParkedPresentRule(context.Context, domain.MemberID, string, string) (store.PresentRequest, error) {
	return store.PresentRequest{}, store.ErrNotFound
}

func (f *fakeRules) AddMemberRuleFromRequest(context.Context, store.RuleWrite, string, string, json.RawMessage) (*store.MemberRule, store.PresentRequest, error) {
	return nil, store.PresentRequest{}, store.ErrNotFound
}

func (f *fakeRules) PresentRuleRequestsNaming(context.Context, domain.MemberID, string) ([]store.PresentRequest, error) {
	return nil, nil
}

func (f *fakeRules) SavedPresentRule(context.Context, domain.MemberID, string) (store.PresentRequest, error) {
	return store.PresentRequest{}, store.ErrNotFound
}

func (f *fakeRules) PresentRequest(_ context.Context, member domain.MemberID, id string) (store.PresentRequest, error) {
	f.record("request "+string(member)+" "+id, store.RuleActor{})
	return store.PresentRequest{}, store.ErrNotFound
}

func (f *fakeRules) DismissPresentRule(_ context.Context, member domain.MemberID, id string) (store.PresentRequest, error) {
	f.record("dismiss "+string(member)+" "+id, store.RuleActor{})
	return store.PresentRequest{ID: id, MemberID: member, Kind: "rule", State: "dismissed", WorkspaceID: "ws-shop"}, nil
}

func (f *fakeRules) SetMemberRuleState(_ context.Context, _ domain.MemberID, _ string, _ time.Time, state string, by store.RuleActor, _ time.Time) (*store.MemberRule, error) {
	return f.record("set_state "+state, by), nil
}

func (f *fakeRules) UndoMemberRule(_ context.Context, _ domain.MemberID, _ string, by store.RuleActor, _ time.Time) (*store.MemberRule, *store.MemberRule, error) {
	return f.record("undo", by), nil, nil
}

func (f *fakeRules) LiftRuleHold(_ context.Context, _ domain.MemberID, _ string, by store.RuleActor) (*store.MemberRule, error) {
	return f.record("lift_hold", by), nil
}

func (f *fakeRules) RemoveLapsedRule(_ context.Context, _ domain.MemberID, _ string, by store.RuleActor, _ time.Time) (*store.MemberRule, error) {
	return f.record("remove", by), nil
}

func (f *fakeRules) KeepLapsedRule(_ context.Context, _ domain.MemberID, _ string, _ time.Time, _ *time.Time, _ string, by store.RuleActor, _ time.Time) (*store.MemberRule, error) {
	return f.record("keep", by), nil
}

func (f *fakeRules) RulesForMemory(context.Context, domain.MemberID, time.Time) ([]memfile.Rule, []string, error) {
	return nil, nil, nil
}

func (f *fakeRules) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

var ruleMethodParams = map[string]string{
	protocol.MethodMemberRulesList:     `{}`,
	protocol.MethodMemberRulesRead:     `{"id":"rul-1"}`,
	protocol.MethodMemberRulesAdd:      `{"words":"ask me before merging anything"}`,
	protocol.MethodMemberRulesEdit:     `{"id":"rul-1","expected_changed_at":"2026-12-15T10:00:00Z","words":"ask me before merging to main"}`,
	protocol.MethodMemberRulesSetState: `{"id":"rul-1","expected_changed_at":"2026-12-15T10:00:00Z","state":"off"}`,
	protocol.MethodMemberRulesUndo:     `{"id":"rul-1"}`,
	protocol.MethodMemberRulesLiftHold: `{"id":"rul-1"}`,
	protocol.MethodMemberRulesRemove:   `{"id":"rul-1"}`,
	protocol.MethodMemberRulesDismiss:  `{"request_id":"prs-1"}`,
	protocol.MethodMemberRulesRequest:  `{"request_id":"prs-1"}`,
}

func newRulesEnv(t *testing.T) (*testEnv, *fakeRules) {
	t.Helper()
	rules := &fakeRules{on: true}
	return newTestEnv(t, func(c *Config) { c.Services.MemberRules = rules }), rules
}

func onDevice(e *testEnv, device domain.DeviceID) context.Context {
	return context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: e.member.ID, device: device})
}

func TestRulesMethodsRefuseAssistantAndConnector(t *testing.T) {
	t.Parallel()
	e, rules := newRulesEnv(t)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for method, params := range ruleMethodParams {
		_, perr := e.srv.AssistantLocal(e.member.ID).Call(context.Background(), method, json.RawMessage(params))
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "only you can change what the Assistant may do without asking") {
			t.Errorf("%s from the Assistant = %v, want the member-only refusal", method, perr)
		}
		if _, perr = connector.Call(context.Background(), method, json.RawMessage(params)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s from a connector = %v, want denied", method, perr)
		}
	}
	if got := rules.took(); len(got) != 0 {
		t.Fatalf("a refused caller reached the rules: %v", got)
	}
}

func TestDeviceLessCannotAuthorize(t *testing.T) {
	t.Parallel()
	e, rules := newRulesEnv(t)
	relaxing := []string{protocol.MethodMemberRulesEdit, protocol.MethodMemberRulesSetState, protocol.MethodMemberRulesUndo,
		protocol.MethodMemberRulesLiftHold, protocol.MethodMemberRulesRemove}
	for _, method := range relaxing {
		_, perr := e.srv.dispatch(onDevice(e, ""), e.member.ID, method, json.RawMessage(ruleMethodParams[method]))
		if perr == nil || perr.Code != protocol.CodeDenied ||
			perr.Message != method+": rules are changed only by you in the Cloudfield app or CLI on a signed-in device" {
			t.Errorf("%s with no device = %v", method, perr)
		}
	}
	if got := rules.took(); len(got) != 0 {
		t.Fatalf("a device-less call changed a rule: %v", got)
	}
	for _, method := range relaxing {
		if _, perr := e.srv.dispatch(onDevice(e, "dev-phone"), e.member.ID, method, json.RawMessage(ruleMethodParams[method])); perr != nil {
			t.Errorf("%s from a signed-in device = %v", method, perr)
		}
	}
	rules.mu.Lock()
	calls, actors := rules.calls, rules.actors
	rules.mu.Unlock()
	for i, call := range calls {
		if call != "get" && call != "list" && actors[i].Device != "dev-phone" {
			t.Errorf("%s recorded device %q", call, actors[i].Device)
		}
	}
}

// Dismiss of a waiting rule request is the person's own, from a signed-in
// device, and reaches only their own request.
func TestRuleRequestDismissNeedsTheMemberOnADevice(t *testing.T) {
	t.Parallel()
	e, rules := newRulesEnv(t)
	params := json.RawMessage(ruleMethodParams[protocol.MethodMemberRulesDismiss])
	_, perr := e.srv.dispatch(onDevice(e, ""), e.member.ID, protocol.MethodMemberRulesDismiss, params)
	if perr == nil || perr.Code != protocol.CodeDenied ||
		perr.Message != protocol.MethodMemberRulesDismiss+": rules are changed only by you in the Cloudfield app or CLI on a signed-in device" {
		t.Fatalf("dismiss with no device = %v", perr)
	}
	if got := rules.took(); len(got) != 0 {
		t.Fatalf("a device-less dismiss reached the store: %v", got)
	}
	var res protocol.RulesDismissResult
	raw, perr := e.srv.dispatch(onDevice(e, "dev-phone"), e.member.ID, protocol.MethodMemberRulesDismiss, params)
	if perr != nil {
		t.Fatal(perr)
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.RequestID != "prs-1" || res.State != "dismissed" {
		t.Fatalf("dismiss = %+v, %v", res, err)
	}
	if got := rules.took(); len(got) != 1 || got[0] != "dismiss "+string(e.member.ID)+" prs-1" {
		t.Fatalf("store calls = %v; want one dismiss of the caller's own request", got)
	}
}

func TestRulesAddTypedIsJudgedNarrowing(t *testing.T) {
	t.Parallel()
	e, rules := newRulesEnv(t)
	ctx := onDevice(e, "")
	for _, field := range []string{`"predicate":{}`, `"direction":"widen"`, `"enforcement":"enforced"`} {
		_, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodMemberRulesAdd, json.RawMessage(`{"words":"ask me before merging anything",`+field+`}`))
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "unknown param") {
			t.Errorf("add with %s = %v, want an unknown param", field, perr)
		}
	}
	if _, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodMemberRulesAdd, json.RawMessage(ruleMethodParams[protocol.MethodMemberRulesAdd])); perr != nil {
		t.Fatal(perr)
	}
	rules.mu.Lock()
	w := rules.writes[0]
	rules.mu.Unlock()
	if w.Predicate != nil || w.Source != "settings" || w.Member != e.member.ID || w.Words != "ask me before merging anything" {
		t.Fatalf("typed rule = %+v, want a judged narrowing from settings", w)
	}

	rules.on = false
	_, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodMemberRulesAdd, json.RawMessage(ruleMethodParams[protocol.MethodMemberRulesAdd]))
	if perr == nil || perr.Message != protocol.MethodMemberRulesAdd+": the Assistant's memory is not switched on on this server" {
		t.Fatalf("add with the switch off = %v", perr)
	}
	for _, method := range []string{protocol.MethodMemberRulesList, protocol.MethodMemberRulesRead, protocol.MethodMemberRulesLiftHold, protocol.MethodMemberRulesSetState} {
		if _, perr := e.srv.dispatch(onDevice(e, "dev-phone"), e.member.ID, method, json.RawMessage(ruleMethodParams[method])); perr != nil {
			t.Errorf("%s with the switch off = %v", method, perr)
		}
	}
}

func TestRuleWireNamesItsPlaceAndChain(t *testing.T) {
	t.Parallel()
	e, rules := newRulesEnv(t)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Title: "Fix the cart", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	rules.rows = []store.MemberRule{
		{ID: "rul-old", Words: "ask before merging", Direction: "narrow", Enforcement: "enforced", State: "superseded",
			Workspace: e.ws.ID, WorkID: run.ID, Predicate: json.RawMessage(`{"capability":"merge.when"}`), CreatedAt: at, ChangedAt: at},
		{ID: "rul-new", Words: "ask before merging to main", Direction: "narrow", Enforcement: "enforced", State: "active",
			Workspace: e.ws.ID, WorkID: run.ID, UntilAt: &until, Supersedes: "rul-old",
			Predicate: json.RawMessage(`{"capability":"merge.when","branch":"main"}`), CreatedAt: at, ChangedAt: at},
		{ID: "rul-held", Held: true, Direction: "narrow", Enforcement: "enforced", State: "active",
			Predicate: json.RawMessage(`{"capability":"merge.when"}`), CreatedAt: at, ChangedAt: at},
	}
	raw, perr := e.srv.dispatch(onDevice(e, "dev-phone"), e.member.ID, protocol.MethodMemberRulesRead, json.RawMessage(`{"id":"rul-new"}`))
	if perr != nil {
		t.Fatal(perr)
	}
	b, _ := json.Marshal(raw)
	var got protocol.RulesReadResult
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	r := got.Rule
	if r.WorkspaceName != e.ws.Name || r.WorkName != "Fix the cart" || r.Versions != 2 || r.HeldAt != nil {
		t.Errorf("rule = %+v, want its workspace and session named and two versions", r)
	}
	want := "I ask you first before I merge pull requests on Fix the cart and its subsessions on branch main (the session's branch or the one it merges into), until Fri 18 Dec."
	if r.Sentence != want {
		t.Errorf("sentence = %q, want %q", r.Sentence, want)
	}
	if len(got.Chain) != 2 || got.Chain[0].ID != "rul-old" || got.Chain[1].ID != "rul-new" {
		t.Errorf("chain = %+v, want rul-old then rul-new", got.Chain)
	}

	raw, perr = e.srv.dispatch(onDevice(e, "dev-phone"), e.member.ID, protocol.MethodMemberRulesLiftHold, json.RawMessage(`{"id":"rul-held"}`))
	if perr != nil {
		t.Fatal(perr)
	}
	b, _ = json.Marshal(raw)
	var held protocol.MemberRuleResult
	if err := json.Unmarshal(b, &held); err != nil {
		t.Fatal(err)
	}
	if held.Rule.ID != "rul-1" {
		t.Errorf("lift_hold answered %+v, want the rule the store returned under rule", held.Rule)
	}
}
