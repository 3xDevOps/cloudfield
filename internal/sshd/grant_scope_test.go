package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestOnlyAdminsSetCapAndPause: a workspace's admin caps and pauses its
// Assistants and a super admin pauses the server's, never a collaborator,
// the Assistant or a connector; raising a cap and resuming need a
// signed-in device.
func TestOnlyAdminsSetCapAndPause(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, carryAnswersOn)
	ws := string(e.run.WorkspaceID)
	as := func(ctx context.Context, member domain.MemberID, method string, params any, out any) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		res, perr := e.srv.dispatch(ctx, member, method, raw)
		if perr == nil && out != nil {
			if err = json.Unmarshal(res, out); err != nil {
				t.Fatalf("%s: %v: %s", method, err, res)
			}
		}
		return perr
	}
	admin := e.member.ID
	setUp(t, e, admin, time.Now())
	device := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: admin, device: "dev-laptop"})
	noDevice := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: admin})
	lift := "lifting a limit on Assistants needs the Cloudfield app or CLI on a signed-in device"

	var ceiling protocol.CeilingResult
	if perr := as(noDevice, admin, protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: ws, Level: "ask_everything"}, &ceiling); perr != nil ||
		ceiling.Ceiling.Level != "ask_everything" || ceiling.Ceiling.Version != 1 || len(ceiling.Ceiling.Capabilities) != 0 {
		t.Fatalf("cap lowered without a device = %+v, %v", ceiling, perr)
	}
	raise := protocol.CeilingSetParams{WorkspaceID: ws, Level: "carry", BaseVersion: 1}
	if perr := as(noDevice, admin, protocol.MethodCeilingSet, raise, nil); perr == nil || !strings.Contains(perr.Message, lift) {
		t.Fatalf("cap raised without a device = %v", perr)
	}
	if perr := as(noDevice, admin, protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: ws, Capabilities: []string{"observe"},
		BaseVersion: 1}, nil); perr == nil || !strings.Contains(perr.Message, lift) {
		t.Fatalf("ceiling raised by capabilities without a device = %v", perr)
	}
	if perr := as(device, admin, protocol.MethodCeilingSet, raise, &ceiling); perr != nil || ceiling.Ceiling.Level != "carry" || ceiling.Ceiling.Version != 2 {
		t.Fatalf("cap raised from a device = %+v, %v", ceiling, perr)
	}
	for _, bad := range []protocol.CeilingSetParams{
		{WorkspaceID: ws, Level: "carry", Capabilities: []string{"observe"}, BaseVersion: 2},
		{WorkspaceID: ws, BaseVersion: 2},
		{WorkspaceID: ws, Level: "most", BaseVersion: 2},
	} {
		if perr := as(device, admin, protocol.MethodCeilingSet, bad, nil); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("ceiling.set %+v = %v, want invalid params", bad, perr)
		}
	}

	wsScope := protocol.DelegateScopeParams{WorkspaceID: ws}
	serverScope := protocol.DelegateScopeParams{Server: true}
	var paused protocol.DelegateScopePauseResult
	if perr := as(noDevice, admin, protocol.MethodDelegateScopePause, wsScope, &paused); perr != nil || paused.Pause.WorkspaceID != ws ||
		paused.Pause.PausedBy != string(admin) {
		t.Fatalf("workspace pause = %+v, %v", paused, perr)
	}
	if perr := as(noDevice, admin, protocol.MethodCeilingGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &ceiling); perr != nil ||
		ceiling.Pause == nil || ceiling.Pause.WorkspaceID != ws {
		t.Fatalf("ceiling.get while paused = %+v, %v", ceiling, perr)
	}
	if perr := as(noDevice, admin, protocol.MethodDelegateScopeResume, wsScope, nil); perr == nil || !strings.Contains(perr.Message, lift) {
		t.Fatalf("resume without a device = %v", perr)
	}
	var resumed protocol.DelegateResumeResult
	if perr := as(device, admin, protocol.MethodDelegateScopeResume, wsScope, &resumed); perr != nil || !resumed.Resumed {
		t.Fatalf("resume from a device = %+v, %v", resumed, perr)
	}
	if perr := as(noDevice, admin, protocol.MethodDelegateScopePause, serverScope, &paused); perr != nil || !paused.Pause.Server {
		t.Fatalf("server pause by a super admin = %+v, %v", paused, perr)
	}
	ceiling = protocol.CeilingResult{}
	if perr := as(noDevice, admin, protocol.MethodCeilingGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &ceiling); perr != nil ||
		ceiling.Pause != nil || ceiling.ServerPause == nil || !ceiling.ServerPause.Server {
		t.Fatalf("ceiling.get while the server is paused = %+v, %v", ceiling, perr)
	}
	if perr := as(noDevice, admin, protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{WorkspaceID: ws, Server: true}, nil); perr == nil ||
		perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("pause naming both = %v", perr)
	}

	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(t.Context(), e.run.WorkspaceID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	asBob := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: bob.ID, device: "dev-bob"})
	for method, params := range map[string]any{
		protocol.MethodCeilingSet:          protocol.CeilingSetParams{WorkspaceID: ws, Level: "ask_everything", BaseVersion: 2},
		protocol.MethodDelegateScopePause:  wsScope,
		protocol.MethodDelegateScopeResume: serverScope,
	} {
		if perr := as(asBob, bob.ID, method, params, nil); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s by a collaborator = %v, want denied", method, perr)
		}
	}
	if perr := as(asBob, bob.ID, protocol.MethodDelegateScopePause, serverScope, nil); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("server pause by a collaborator = %v, want denied", perr)
	}

	assistant := e.srv.AssistantLocal(admin)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: admin}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	writes := map[string]string{
		protocol.MethodCeilingSet:          `{"workspace_id":"` + ws + `","level":"carry","base_version":2}`,
		protocol.MethodDelegateScopePause:  `{"workspace_id":"` + ws + `"}`,
		protocol.MethodDelegateScopeResume: `{"server":true}`,
		protocol.MethodAssistantLevelSet:   `{"level":"carry"}`,
	}
	for method, params := range writes {
		if _, perr := assistant.Call(t.Context(), method, json.RawMessage(params)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s from the Assistant = %v, want denied", method, perr)
		}
		if _, perr := connector.Call(t.Context(), method, json.RawMessage(params)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s from a connector = %v, want denied", method, perr)
		}
		if _, listed := connectorMethodScopes[method]; listed {
			t.Errorf("connectors may call %s", method)
		}
	}
	if p, err := e.db.GetScopePause(t.Context(), store.ServerScope); err != nil || p == nil {
		t.Fatalf("server pause after the refused resumes = %+v, %v", p, err)
	}
}

// TestAssistantLevelSetAndGet: a member saves a level from Settings, and
// the level read names it per workspace with the cap and the Pauses.
func TestAssistantLevelSetAndGet(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, carryAnswersOn)
	ws := string(e.run.WorkspaceID)
	member := e.member.ID
	setUp(t, e, member, time.Now())
	ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member, device: registerSetupDevice(t, e, member)})
	call := func(method string, params, out any) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		res, perr := e.srv.dispatch(ctx, member, method, raw)
		if perr == nil && out != nil {
			if err = json.Unmarshal(res, out); err != nil {
				t.Fatalf("%s: %v: %s", method, err, res)
			}
		}
		return perr
	}
	var got protocol.AssistantLevelGetResult
	if perr := call(protocol.MethodAssistantLevelGet, struct{}{}, &got); perr != nil || got.Level != nil || len(got.Changes) != 0 {
		t.Fatalf("level before any = %+v, %v", got, perr)
	}

	var set protocol.AssistantLevelSetResult
	if perr := call(protocol.MethodAssistantLevelSet, protocol.AssistantLevelSetParams{Level: "carry"}, &set); perr != nil ||
		set.Level.Level != "carry" || set.Level.Version != 1 {
		t.Fatalf("level set = %+v, %v", set, perr)
	}
	conflictSaved := func(perr *protocol.Error, step, level string, version int) {
		t.Helper()
		var saved protocol.AssistantLevel
		if perr == nil || perr.Code != protocol.CodeConflict || json.Unmarshal(perr.Data, &saved) != nil ||
			saved.Level != level || saved.Version != version {
			t.Fatalf("%s = %v (data %+v); want a conflict naming %s v%d", step, perr, saved, level, version)
		}
	}
	conflictSaved(call(protocol.MethodAssistantLevelSet, protocol.AssistantLevelSetParams{Level: "ask_everything", BaseVersion: 0}, nil),
		"a first save after a level is saved", "carry", 1)
	if perr := call(protocol.MethodAssistantLevelSet, protocol.AssistantLevelSetParams{Level: "keep_moving", BaseVersion: 1}, &set); perr != nil ||
		set.Level.Version != 2 {
		t.Fatalf("level set from base 1 = %+v, %v", set, perr)
	}
	conflictSaved(call(protocol.MethodAssistantLevelSet, protocol.AssistantLevelSetParams{Level: "carry", BaseVersion: 1}, nil),
		"level set from a stale base", "keep_moving", 2)
	if perr := call(protocol.MethodAssistantLevelSet, protocol.AssistantLevelSetParams{Level: "most", BaseVersion: 2}, nil); perr == nil ||
		perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("unknown level = %v", perr)
	}
	if perr := call(protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: ws, Level: "answer_routine"}, nil); perr != nil {
		t.Fatal(perr)
	}
	if perr := call(protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{Server: true}, nil); perr != nil {
		t.Fatal(perr)
	}

	if perr := call(protocol.MethodAssistantLevelGet, protocol.AssistantLevelGetParams{Limit: 1}, &got); perr != nil {
		t.Fatal(perr)
	}
	if got.Level == nil || got.Level.Level != "keep_moving" || got.ServerPause == nil || len(got.Changes) != 1 ||
		got.Changes[0].Words != "Keep work moving" || got.Changes[0].SourceRef != "settings" || got.Before != "2" {
		t.Fatalf("level read = %+v", got)
	}
	var row *protocol.AssistantLevelWorkspace
	for i := range got.Workspaces {
		if got.Workspaces[i].WorkspaceID == ws {
			row = &got.Workspaces[i]
		}
	}
	if row == nil || row.Max != "answer_routine" || row.Effective != "paused" || row.Pending {
		t.Fatalf("workspace row = %+v", row)
	}
	var grant protocol.GrantGetResult
	if perr := call(protocol.MethodGrantGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &grant); perr != nil || grant.Grant == nil ||
		grant.Grant.Level != "keep_moving" || grant.Grant.LevelVersion != 2 {
		t.Fatalf("grant.get after the level = %+v, %v", grant, perr)
	}
	if _, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodAssistantLevelGet, nil); perr != nil {
		t.Fatalf("level read from the Assistant: %v", perr)
	}
}

// TestWorkspaceOwnerCapsAndPausesOnlyTheirWorkspace: an admin who owns a
// workspace and is not a super admin caps, pauses and resumes it, and
// neither another workspace nor the server.
func TestWorkspaceOwnerCapsAndPausesOnlyTheirWorkspace(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, carryAnswersOn)
	ctx := t.Context()
	_, olu := addMember(t, e, "Olu", domain.RoleAdmin, false)
	if _, err := e.db.SetWorkspaceOwner(ctx, e.run.WorkspaceID, olu.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	other := &domain.Workspace{Name: "lib", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	device := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: olu.ID, device: "dev-olu"})
	call := func(method string, params any) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.dispatch(device, olu.ID, method, raw)
		return perr
	}
	own := string(e.run.WorkspaceID)
	if perr := call(protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: own, Level: "answer_routine"}); perr != nil {
		t.Fatalf("cap of the owned workspace: %v", perr)
	}
	if perr := call(protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{WorkspaceID: own}); perr != nil {
		t.Fatalf("pause of the owned workspace: %v", perr)
	}
	if perr := call(protocol.MethodDelegateScopeResume, protocol.DelegateScopeParams{WorkspaceID: own}); perr != nil {
		t.Fatalf("resume of the owned workspace: %v", perr)
	}
	for _, refused := range []struct {
		method string
		params any
	}{
		{protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: string(other.ID), Level: "answer_routine"}},
		{protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{WorkspaceID: string(other.ID)}},
		{protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{Server: true}},
		{protocol.MethodDelegateScopeResume, protocol.DelegateScopeParams{Server: true}},
	} {
		if perr := call(refused.method, refused.params); perr == nil {
			t.Errorf("%s %+v by a workspace owner = nil, want refused", refused.method, refused.params)
		}
	}
	if p, err := e.db.GetScopePause(ctx, store.ServerScope); err != nil || p != nil {
		t.Fatalf("server pause = %+v, %v; want none", p, err)
	}
}

// TestRaisingANamedCapNeedsADevice: raising a cap to a higher level, even
// one with the same capabilities, and replacing a named cap by
// capabilities both need a signed-in device; lowering does not.
func TestRaisingANamedCapNeedsADevice(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, carryAnswersOn)
	ws := string(e.run.WorkspaceID)
	admin := e.member.ID
	set := func(ctx context.Context, p protocol.CeilingSetParams) (protocol.CeilingResult, *protocol.Error) {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var out protocol.CeilingResult
		res, perr := e.srv.dispatch(ctx, admin, protocol.MethodCeilingSet, raw)
		if perr == nil {
			if err = json.Unmarshal(res, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, perr
	}
	device := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: admin, device: "dev-laptop"})
	noDevice := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: admin})
	lift := "lifting a limit on Assistants needs the Cloudfield app or CLI on a signed-in device"
	routine, perr := set(noDevice, protocol.CeilingSetParams{WorkspaceID: ws, Level: "answer_routine"})
	if perr != nil || routine.Ceiling.Version != 1 {
		t.Fatalf("cap set to answer_routine = %+v, %v", routine, perr)
	}
	for name, p := range map[string]protocol.CeilingSetParams{
		"raised to carry":              {WorkspaceID: ws, Level: "carry", BaseVersion: 1},
		"replaced by its capabilities": {WorkspaceID: ws, Capabilities: routine.Ceiling.Capabilities, BaseVersion: 1},
	} {
		if _, perr = set(noDevice, p); perr == nil || !strings.Contains(perr.Message, lift) {
			t.Errorf("cap %s without a device = %v; want refused", name, perr)
		}
	}
	if got, lerr := set(noDevice, protocol.CeilingSetParams{WorkspaceID: ws, Level: "ask_everything", BaseVersion: 1}); lerr != nil ||
		got.Ceiling.Version != 2 {
		t.Fatalf("cap lowered without a device = %+v, %v", got, lerr)
	}
	if got, rerr := set(device, protocol.CeilingSetParams{WorkspaceID: ws, Level: "carry", BaseVersion: 2}); rerr != nil ||
		got.Ceiling.Level != "carry" {
		t.Fatalf("cap raised from a device = %+v, %v", got, rerr)
	}
	if _, perr = set(device, protocol.CeilingSetParams{WorkspaceID: ws, Level: "keep_moving", BaseVersion: 1}); perr == nil ||
		perr.Code != protocol.CodeConflict {
		t.Fatalf("cap set from a stale version = %v; want a conflict", perr)
	}
}

// TestAssistantLevelRaiseNeedsDevice: raising the level, a first level
// above ask_everything included, needs the member on a signed-in device;
// lowering it does not.
func TestAssistantLevelRaiseNeedsDevice(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, carryAnswersOn)
	member := e.member.ID
	setUp(t, e, member, time.Now())
	device := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member, device: registerSetupDevice(t, e, member)})
	noDevice := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member})
	set := func(ctx context.Context, level string, base int) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(protocol.AssistantLevelSetParams{Level: level, BaseVersion: base})
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.dispatch(ctx, member, protocol.MethodAssistantLevelSet, raw)
		return perr
	}
	const refusal = "assistant.level.set: changing what the Assistant may do without asking needs the Cloudfield app or CLI on a signed-in device"
	if perr := set(noDevice, "carry", 0); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != refusal {
		t.Fatalf("first level carry without a device = %v, want %q", perr, refusal)
	}
	if lv, err := e.db.MemberLevel(t.Context(), member); err != nil || lv != nil {
		t.Fatalf("level after the refusal = %+v, %v; want none", lv, err)
	}
	if perr := set(noDevice, "ask_everything", 0); perr != nil {
		t.Fatalf("first level ask_everything without a device = %v", perr)
	}
	if perr := set(noDevice, "answer_routine", 1); perr == nil || perr.Message != refusal {
		t.Fatalf("raise without a device = %v, want %q", perr, refusal)
	}
	if perr := set(device, "carry", 1); perr != nil {
		t.Fatalf("raise on a signed-in device = %v", perr)
	}
	if perr := set(noDevice, "answer_routine", 2); perr != nil {
		t.Fatalf("lower without a device = %v", perr)
	}
}

// carryAnswersOn switches assistant-carry-answers on, as levels and Pauses need.
func carryAnswersOn(c *Config) { c.CarryAnswers = true }

// TestCarryOffRefusesLevelAndPause: with assistant-carry-answers off, the
// level, a cap by level and a workspace or server Pause are refused and
// nothing is saved; a ceiling and a grant set by capabilities still hold.
func TestCarryOffRefusesLevelAndPause(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, nil)
	admin := e.member.ID
	ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: admin, device: registerSetupDevice(t, e, admin)})
	call := func(method string, params any) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.dispatch(ctx, admin, method, raw)
		return perr
	}
	for _, c := range []struct {
		method string
		params any
	}{
		{protocol.MethodAssistantLevelGet, protocol.AssistantLevelGetParams{}},
		{protocol.MethodAssistantLevelSet, protocol.AssistantLevelSetParams{Level: "carry"}},
		{protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{WorkspaceID: string(e.run.WorkspaceID)}},
		{protocol.MethodDelegateScopePause, protocol.DelegateScopeParams{Server: true}},
		{protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: string(e.run.WorkspaceID), Level: "answer_routine"}},
	} {
		want := c.method + ": carrying is not switched on on this server (assistant-carry-answers)"
		if perr := call(c.method, c.params); perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != want {
			t.Errorf("%s %+v = %v, want %q", c.method, c.params, perr, want)
		}
	}
	if lv, err := e.db.MemberLevel(t.Context(), admin); err != nil || lv != nil {
		t.Errorf("level after refusal = %+v, %v, want none", lv, err)
	}
	for _, scope := range []string{store.WorkspaceScope(e.run.WorkspaceID), store.ServerScope} {
		if p, err := e.db.GetScopePause(t.Context(), scope); err != nil || p != nil {
			t.Errorf("pause %s after refusal = %+v, %v, want none", scope, p, err)
		}
	}
	if c, err := e.db.GetCeiling(t.Context(), e.run.WorkspaceID); err != nil || c.Version != 0 {
		t.Fatalf("ceiling after refusal = %+v, %v, want none written", c, err)
	}
	if perr := call(protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: string(e.run.WorkspaceID),
		Capabilities: []string{string(store.CapObserve), string(store.CapAnswerQuestions)}}); perr != nil {
		t.Fatalf("ceiling by capabilities = %v", perr)
	}
	if perr := call(protocol.MethodGrantSet, protocol.GrantSetParams{WorkspaceID: string(e.run.WorkspaceID),
		Capabilities: []string{string(store.CapAnswerQuestions)}}); perr != nil {
		t.Fatalf("grant by capabilities = %v", perr)
	}
	a, err := e.db.DelegateAuthority(t.Context(), admin, e.run.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	a.StepsOn = []int{}
	if d := grants.Holds(a, e.run.WorkspaceID, store.CapAnswerQuestions, time.Now()); d.Kind != grants.Pass {
		t.Errorf("hand-set grant = %+v, want a pass", d)
	}
}

// TestAssistantLevelNeedsSetup: a level is saved only after the member set
// up their Assistant.
func TestAssistantLevelNeedsSetup(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, carryAnswersOn)
	member := e.member.ID
	ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member, device: registerSetupDevice(t, e, member)})
	set := func() *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(protocol.AssistantLevelSetParams{Level: "ask_everything"})
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.dispatch(ctx, member, protocol.MethodAssistantLevelSet, raw)
		return perr
	}
	if perr := set(); perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != "assistant.level.set: set up your Assistant first" {
		t.Fatalf("level before setup = %v, want the setup refusal", perr)
	}
	if lv, err := e.db.MemberLevel(t.Context(), member); err != nil || lv != nil {
		t.Fatalf("level before setup = %+v, %v, want none", lv, err)
	}
	setUp(t, e, member, time.Now())
	if perr := set(); perr != nil {
		t.Fatalf("level after setup = %v", perr)
	}
}
