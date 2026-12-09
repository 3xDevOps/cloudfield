package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// run.republish is close's rule in person: whoever may close the session
// asks for its publish again from the app or the CLI; a viewer, a
// collaborator on someone else's protected session, the assistant and a
// connector are refused before anything is tried. A session that has not
// ended is refused too. The answer, and run.get after it, carry git's
// error.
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
		{"the owner's assistant", e.srv.AssistantLocal(e.member.ID), ended.ID, protocol.CodeDenied, "the assistant cannot"},
		{"the owner's connector", e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-1", "ChatGPT",
			[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}), ended.ID, protocol.CodeDenied, "no connector can"},
		{"the owner, of a running session", e.srv.Local(e.member.ID), e.run.ID, protocol.CodeInvalidState, "Cloudfield publishes its branch as it ends"},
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
