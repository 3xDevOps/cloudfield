package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// fakeRules records each call the Rules page methods make of the store.
type fakeRules struct {
	mu     sync.Mutex
	on     bool
	calls  []string
	writes []store.RuleWrite
	actors []store.RuleActor
}

func (f *fakeRules) record(call string, by store.RuleActor) *store.MemberRule {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	f.actors = append(f.actors, by)
	return &store.MemberRule{ID: "rul-1", Words: "ask me before merging anything", Enforcement: "judged", State: "active"}
}

func (f *fakeRules) MemoryOn() bool { return f.on }

func (f *fakeRules) ListMemberRules(context.Context, domain.MemberID, store.RuleList) ([]store.MemberRule, error) {
	return []store.MemberRule{*f.record("list", store.RuleActor{})}, nil
}

func (f *fakeRules) GetMemberRule(context.Context, domain.MemberID, string) (*store.MemberRule, error) {
	return f.record("get", store.RuleActor{}), nil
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

func (f *fakeRules) RulesForMemory(context.Context, domain.MemberID, time.Time) ([]store.MemberRule, []store.MemberRule, int, error) {
	return nil, nil, 0, nil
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
		if call != "get" && actors[i].Device != "dev-phone" {
			t.Errorf("%s recorded device %q", call, actors[i].Device)
		}
	}
	on := json.RawMessage(`{"id":"rul-1","expected_changed_at":"2026-12-15T10:00:00Z","state":"active"}`)
	if _, perr := e.srv.dispatch(onDevice(e, ""), e.member.ID, protocol.MethodMemberRulesSetState, on); perr != nil {
		t.Errorf("On, which only narrows, from no device = %v", perr)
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
