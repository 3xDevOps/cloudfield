package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// run.republish is close's rule in person: whoever may close the session
// asks for its publish again from the app or the CLI; a viewer, a
// collaborator on someone else's protected session, the assistant with no card and a
// connector are refused before anything is tried. An open session reaches
// the scheduler, which refuses it while it has a sandbox. The answer, and
// run.get after it, carry git's error.
func TestRunRepublish(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	ended := createRunWithStatus(t, e, domain.RunAbandoned)
	if err := e.store.SetRunProtected(ctx, ended.ID, true); err != nil {
		t.Fatal(err)
	}
	failed := protocol.PublishRefusal{Branch: ended.Branch, Outcome: string(domain.PublishFailed), Head: "0123456789abcdef0123456789abcdef01234567",
		Error: "fatal: cannot lock ref 'refs/heads/b': Unable to create 'refs/heads/b.lock': File exists.", Note: "server words"}
	e.runs.mu.Lock()
	e.runs.republishedTo = []protocol.PublishRefusal{failed}
	e.runs.mu.Unlock()
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	_, collaborator := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	params := func(id domain.RunID) json.RawMessage { return json.RawMessage(`{"run_id":"` + string(id) + `"}`) }
	for _, c := range []struct {
		name   string
		caller *Local
		run    domain.RunID
		code   int
		want   string
	}{
		{"a viewer", e.srv.Local(viewer.ID), ended.ID, protocol.CodeDenied, "run.republish: "},
		{"a collaborator on another's protected session", e.srv.Local(collaborator.ID), ended.ID, protocol.CodeDenied, "run.republish: "},
		{"the owner's assistant", e.srv.AssistantLocal(e.member.ID), ended.ID, protocol.CodeDenied, "only from a card you approve"},
		{"the owner's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-1", "ChatGPT",
			[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}), ended.ID, protocol.CodeDenied, "no connector can"},
	} {
		_, perr := c.caller.Call(ctx, protocol.MethodRunRepublish, params(c.run))
		if perr == nil || perr.Code != c.code || !strings.Contains(perr.Message, c.want) {
			t.Fatalf("run.republish by %s = %v; want code %d with %q", c.name, perr, c.code, c.want)
		}
	}
	e.runs.mu.Lock()
	tried := len(e.runs.republished)
	e.runs.mu.Unlock()
	if tried != 0 {
		t.Fatalf("the refused calls tried %d publishes, want none", tried)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunRepublish, params(e.run.ID)); perr != nil {
		t.Fatalf("run.republish of an open session by its owner: %v", perr)
	}

	raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunRepublish, params(ended.ID))
	if perr != nil {
		t.Fatalf("run.republish by the owner: %v", perr)
	}
	var res protocol.RunRepublishResult
	if err := json.Unmarshal(raw, &res); err != nil || len(res.PublishRefusals) != 1 || res.PublishRefusals[0] != failed {
		t.Fatalf("run.republish = %s, %v; want the failed publish with git's error", raw, err)
	}
	raw, perr = e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunGet, params(ended.ID))
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Run.PublishRefusals) != 1 || got.Run.PublishRefusals[0].Error != failed.Error {
		t.Fatalf("run.get after the try = %s, %v; want publish_refusals with git's error", raw, err)
	}

	e.runs.mu.Lock()
	e.runs.republishedTo = nil
	e.runs.mu.Unlock()
	if raw, perr = e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunRepublish, params(ended.ID)); perr != nil || string(raw) != `{"publish_refusals":[]}` {
		t.Fatalf("run.republish once published = %s, %v; want an empty list", raw, perr)
	}
}

// run.discard deletes what only a kept checkout holds, so it takes close's
// rule: a viewer, a collaborator on someone else's protected session and
// any connector are refused, as is a session on another machine, before
// the scheduler is asked. The assistant may, since its card asks the
// member first; the scheduler is told who discarded. server.info says the
// server has it, so a dashboard offers Discard only there.
func TestRunDiscard(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	ended := createRunWithStatus(t, e, domain.RunAbandoned)
	if err := e.store.SetRunProtected(ctx, ended.ID, true); err != nil {
		t.Fatal(err)
	}
	elsewhere := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunAbandoned, Machine: "host-a"}
	if err := e.store.CreateRun(ctx, elsewhere); err != nil {
		t.Fatal(err)
	}
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	_, collaborator := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	params := func(id domain.RunID) json.RawMessage { return json.RawMessage(`{"run_id":"` + string(id) + `"}`) }
	for _, c := range []struct {
		name   string
		caller *Local
		run    domain.RunID
		code   int
		want   string
	}{
		{"a viewer", e.srv.Local(viewer.ID), ended.ID, protocol.CodeDenied, "run.discard: "},
		{"a collaborator on another's protected session", e.srv.Local(collaborator.ID), ended.ID, protocol.CodeDenied, "run.discard: "},
		{"the owner's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-1", "ChatGPT",
			[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}), ended.ID, protocol.CodeDenied, "no connector can"},
		{"the owner, of a session on another machine", e.srv.Local(e.member.ID), elsewhere.ID, protocol.CodeInvalidState, `on machine "host-a"`},
	} {
		_, perr := c.caller.Call(ctx, protocol.MethodRunDiscard, params(c.run))
		if perr == nil || perr.Code != c.code || !strings.Contains(perr.Message, c.want) {
			t.Fatalf("run.discard by %s = %v; want code %d with %q", c.name, perr, c.code, c.want)
		}
	}
	if calls := e.runs.Calls(); len(calls) != 0 {
		t.Fatalf("the refused calls reached the scheduler: %v", calls)
	}
	for _, caller := range []*Local{e.srv.AssistantLocal(e.member.ID), e.srv.Local(e.member.ID)} {
		if raw, perr := caller.Call(ctx, protocol.MethodRunDiscard, params(ended.ID)); perr != nil || string(raw) != `{}` {
			t.Fatalf("run.discard by the owner = %s, %v", raw, perr)
		}
	}
	want := "discard:" + string(ended.ID) + ":" + string(e.member.ID)
	if got := e.runs.Calls(); !slices.Equal(got, []string{want, want}) {
		t.Fatalf("scheduler calls = %v, want %s from the assistant and the owner", got, want)
	}
	raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodServerInfo, nil)
	var info protocol.ServerInfoResult
	if perr != nil || json.Unmarshal(raw, &info) != nil || !slices.Contains(info.Features, protocol.FeatureDiscard) {
		t.Fatalf("server.info = %s, %v; want the %q feature", raw, perr, protocol.FeatureDiscard)
	}
}
