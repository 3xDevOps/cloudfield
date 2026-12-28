package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A member writes only their own grant, from the CLI or the dashboard,
// inside the workspace's ceiling, which only an admin writes; the Assistant
// reads and pauses but cannot widen, and connectors are refused all of it.
// Every change leaves the store's own audit entry, naming the door.
func TestGrantMethods(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	ws := string(e.run.WorkspaceID)
	cli := controlClient(t, e)
	call := func(method string, params, out any) *protocol.Error {
		t.Helper()
		var perr *protocol.Error
		if err := cli.Call(method, params, out); err != nil && !errors.As(err, &perr) {
			t.Fatalf("%s: %v", method, err)
		}
		return perr
	}
	wsParams := protocol.GrantWorkspaceParams{WorkspaceID: ws}

	var got protocol.GrantGetResult
	if perr := call(protocol.MethodGrantGet, wsParams, &got); perr != nil || got.Grant != nil || got.Pause != nil ||
		got.Ceiling.Version != 0 || strings.Join(got.Ceiling.Capabilities, ",") != strings.Join(capabilityNames(slices.Sorted(slices.Values(store.DefaultCeiling()))), ",") {
		t.Fatalf("grant.get before any grant = %+v, %v", got, perr)
	}

	set := protocol.GrantSetParams{WorkspaceID: ws, Capabilities: []string{"answer.questions", "observe"}}
	var res protocol.GrantResult
	if perr := call(protocol.MethodGrantSet, set, &res); perr != nil || res.Grant.Version != 1 || res.Grant.WrittenVia != ViaCLI ||
		strings.Join(res.Grant.Capabilities, ",") != "answer.questions,observe" {
		t.Fatalf("grant.set = %+v, %v", res, perr)
	}
	if perr := call(protocol.MethodGrantSet, set, nil); perr == nil || perr.Code != protocol.CodeConflict ||
		!strings.Contains(perr.Message, "the grant is at version 1, not 0") {
		t.Fatalf("grant.set on a stale base = %v, want the store's conflict", perr)
	}
	late := protocol.GrantSetParams{WorkspaceID: ws, Capabilities: []string{"act.launch"}, BaseVersion: 1}
	if perr := call(protocol.MethodGrantSet, late, nil); perr == nil || perr.Code != protocol.CodeInvalidParams ||
		!strings.Contains(perr.Message, "act.launch is not granted in this release") {
		t.Fatalf("grant.set of an unreleased capability = %v", perr)
	}

	var ceiling protocol.CeilingResult
	if perr := call(protocol.MethodCeilingSet, protocol.CeilingSetParams{WorkspaceID: ws, Capabilities: []string{"observe"}}, &ceiling); perr != nil ||
		ceiling.Ceiling.Version != 1 || strings.Join(ceiling.Ceiling.Capabilities, ",") != "observe" {
		t.Fatalf("ceiling.set by an admin = %+v, %v", ceiling, perr)
	}
	set.BaseVersion = 1
	if perr := call(protocol.MethodGrantSet, set, nil); perr == nil || perr.Code != protocol.CodeDenied ||
		!strings.Contains(perr.Message, "ceiling does not allow answer.questions") {
		t.Fatalf("grant.set above the ceiling = %v", perr)
	}

	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	asBob := e.srv.Local(bob.ID)
	if _, perr := asBob.Call(ctx, protocol.MethodGrantSet, json.RawMessage(`{"workspace_id":"`+ws+`","member_id":"`+string(e.member.ID)+
		`","capabilities":["observe"],"base_version":1}`)); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("grant.set naming another member = %v, want refused", perr)
	}
	raw, perr := asBob.Call(ctx, protocol.MethodGrantSet, json.RawMessage(`{"workspace_id":"`+ws+`","capabilities":["observe"]}`))
	if perr != nil || json.Unmarshal(raw, &res) != nil || res.Grant.Version != 1 || res.Grant.WrittenVia != ViaDashboard {
		t.Fatalf("grant.set by Bob = %s, %v", raw, perr)
	}
	if g, err := e.db.GetGrant(ctx, e.member.ID, e.run.WorkspaceID); err != nil || g.Version != 1 {
		t.Fatalf("Ada's grant after Bob's writes = %+v, %v; want version 1", g, err)
	}
	if _, cerr := asBob.Call(ctx, protocol.MethodCeilingSet, json.RawMessage(`{"workspace_id":"`+ws+`","capabilities":["observe"],"base_version":1}`)); cerr == nil ||
		cerr.Code != protocol.CodeDenied {
		t.Fatalf("ceiling.set by a collaborator = %v, want denied", cerr)
	}

	assistant := e.srv.AssistantLocal(e.member.ID)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	wsRaw := json.RawMessage(`{"workspace_id":"` + ws + `"}`)
	writes := map[string]json.RawMessage{
		protocol.MethodGrantSet:       json.RawMessage(`{"workspace_id":"` + ws + `","capabilities":["observe"],"base_version":1}`),
		protocol.MethodGrantRevoke:    wsRaw,
		protocol.MethodCeilingSet:     json.RawMessage(`{"workspace_id":"` + ws + `","capabilities":["observe"],"base_version":1}`),
		protocol.MethodDelegateResume: nil,
	}
	reads := map[string]json.RawMessage{protocol.MethodGrantGet: wsRaw, protocol.MethodCeilingGet: wsRaw}
	for method, params := range writes {
		if _, cerr := assistant.Call(ctx, method, params); cerr == nil || cerr.Code != protocol.CodeDenied {
			t.Errorf("%s from the Assistant = %v, want denied", method, cerr)
		}
	}
	for method, params := range reads {
		if _, cerr := assistant.Call(ctx, method, params); cerr != nil {
			t.Errorf("%s from the Assistant: %v", method, cerr)
		}
	}
	all := map[string]json.RawMessage{protocol.MethodDelegatePause: nil}
	for _, m := range []map[string]json.RawMessage{writes, reads} {
		for method, params := range m {
			all[method] = params
		}
	}
	for method, params := range all {
		if _, cerr := connector.Call(ctx, method, params); cerr == nil || cerr.Code != protocol.CodeDenied {
			t.Errorf("%s from a connector = %v, want denied", method, cerr)
		}
		if _, listed := connectorMethodScopes[method]; listed {
			t.Errorf("connectors may call %s", method)
		}
	}
	var paused protocol.DelegatePauseResult
	if raw, perr = assistant.Call(ctx, protocol.MethodDelegatePause, nil); perr != nil || json.Unmarshal(raw, &paused) != nil || paused.Pause.Via != ViaAssistant {
		t.Fatalf("delegate.pause from the Assistant = %s, %v", raw, perr)
	}
	if perr := call(protocol.MethodGrantGet, wsParams, &got); perr != nil || got.Pause == nil || got.Grant == nil || got.Grant.Version != 1 {
		t.Fatalf("grant.get while paused = %+v, %v", got, perr)
	}
	var resumed protocol.DelegateResumeResult
	if perr := call(protocol.MethodDelegateResume, struct{}{}, &resumed); perr != nil || !resumed.Resumed {
		t.Fatalf("delegate.resume = %+v, %v", resumed, perr)
	}
	if perr := call(protocol.MethodGrantRevoke, wsParams, &res); perr != nil || !res.Grant.Revoked || res.Grant.Version != 2 || len(res.Grant.Capabilities) != 0 {
		t.Fatalf("grant.revoke = %+v, %v", res, perr)
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var written []string
	for _, a := range entries {
		if a.Security && a.Code == 0 && (strings.HasPrefix(a.Method, "grant.") || strings.HasPrefix(a.Method, "delegate.") || strings.HasPrefix(a.Method, "ceiling.")) {
			written = append(written, string(a.Member)+" "+a.Via+" "+a.Method)
		}
	}
	ada, b := string(e.member.ID), string(bob.ID)
	want := []string{ada + " cli grant.revoke", ada + " cli grant.resume", ada + " assistant grant.pause",
		b + " dashboard grant.set", ada + " cli grant.ceiling.set", ada + " cli grant.set"}
	if strings.Join(written, "\n") != strings.Join(want, "\n") {
		t.Fatalf("audit entries, newest first:\n%s\nwant:\n%s", strings.Join(written, "\n"), strings.Join(want, "\n"))
	}
}
