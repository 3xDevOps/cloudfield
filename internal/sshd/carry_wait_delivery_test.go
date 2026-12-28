package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCarriedWaitDetailReadsTheLineToOutsideAgents: run.wait.cancel and
// the wait conditions of run.get of a session that waits on a carried
// session answer the waiter's owner's Assistant, outside the carried
// tree, with the line in place of the carried session's reason, and the
// owner in person with the reason.
func TestCarriedWaitDetailReadsTheLineToOutsideAgents(t *testing.T) {
	c := newLiftEnv(t)
	carried := c.run.ID
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, c.testEnv, "Eve", domain.RoleCollaborator, false)
	waiter := &domain.Run{WorkspaceID: c.ws.ID, MemberID: eve.ID, Task: "wait for it", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := c.db.CreateRun(t.Context(), waiter); err != nil {
		t.Fatal(err)
	}
	c.srv.cfg.Services.Watches = fakeRunWaits{waits: []protocol.WaitCondition{{ID: "wat-carried", Spec: "run:" + string(carried) + ":finished",
		Kind: protocol.WaitKindRunFinished, RunID: string(carried), State: protocol.WaitCancelled, Detail: "quokka reason"}}}
	raw := []byte(`{"run_id":"` + string(waiter.ID) + `","wait_id":"wat-carried"}`)
	cancel := func(ctx context.Context) string {
		t.Helper()
		res, perr := c.srv.runWaitCancel(ctx, eve.ID, raw)
		if perr != nil {
			t.Fatal(perr)
		}
		return res.(protocol.RunWaitCancelResult).Wait.Detail
	}
	if got, want := cancel(context.WithValue(t.Context(), assistantCallKey{}, true)), fmt.Sprintf(carry.HiddenLine, "Ada"); got != want {
		t.Errorf("run.wait.cancel by the waiter's owner's Assistant has detail %q, want %q", got, want)
	}
	if got := cancel(t.Context()); got != "quokka reason" {
		t.Errorf("run.wait.cancel by the waiter's owner in person has detail %q, want the carried session's reason", got)
	}
	listed := func(ctx context.Context) string {
		t.Helper()
		out := make([]protocol.Run, 1)
		if err := c.srv.fillWaitConditions(ctx, eve.ID, []*domain.Run{waiter}, out); err != nil {
			t.Fatal(err)
		}
		if len(out[0].WaitConditions) != 1 {
			t.Fatalf("the waiter's wait conditions = %+v, want the one on the carried session", out[0].WaitConditions)
		}
		return out[0].WaitConditions[0].Detail
	}
	if got, want := listed(context.WithValue(t.Context(), assistantCallKey{}, true)), fmt.Sprintf(carry.HiddenLine, "Ada"); got != want {
		t.Errorf("run.get by the waiter's owner's Assistant has a wait detail %q, want %q", got, want)
	}
	if got := listed(t.Context()); got != "quokka reason" {
		t.Errorf("run.get by the waiter's owner in person has a wait detail %q, want the carried session's reason", got)
	}
}

// TestCarriedPullRequestWaitDetailReadsTheLineToOutsideAgents: the detail
// of a wait on a pull request a carried session recorded, its check
// names, reads in run.get and run.wait.cancel to an agent outside the
// carried tree as the line, and to the waiter's owner in person as it is.
func TestCarriedPullRequestWaitDetailReadsTheLineToOutsideAgents(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	if err := c.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: c.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7",
		State: "open", Title: "quokkapr", HeadBranch: "cloudfield/run", BaseBranch: "main", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, eve := addMember(t, c.testEnv, "Eve", domain.RoleCollaborator, false)
	waiter := &domain.Run{WorkspaceID: c.ws.ID, MemberID: eve.ID, Task: "wait for checks", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := c.db.CreateRun(ctx, waiter); err != nil {
		t.Fatal(err)
	}
	c.srv.cfg.Services.Watches = fakeRunWaits{waits: []protocol.WaitCondition{{ID: "wat-pr", Spec: "pr:acme/app#7:checks",
		Kind: protocol.WaitKindPRChecks, Repo: "acme/app", Number: 7, State: protocol.WaitCancelled, Detail: "quokka-check failed"}}}
	assistant := context.WithValue(ctx, assistantCallKey{}, true)
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	cancel := func(ctx context.Context) string {
		t.Helper()
		res, perr := c.srv.runWaitCancel(ctx, eve.ID, []byte(`{"run_id":"`+string(waiter.ID)+`","wait_id":"wat-pr"}`))
		if perr != nil {
			t.Fatal(perr)
		}
		return res.(protocol.RunWaitCancelResult).Wait.Detail
	}
	listed := func(ctx context.Context) string {
		t.Helper()
		out := make([]protocol.Run, 1)
		if err := c.srv.fillWaitConditions(ctx, eve.ID, []*domain.Run{waiter}, out); err != nil {
			t.Fatal(err)
		}
		if len(out[0].WaitConditions) != 1 {
			t.Fatalf("the waiter's wait conditions = %+v, want the one on the pull request", out[0].WaitConditions)
		}
		return out[0].WaitConditions[0].Detail
	}
	for name, read := range map[string]func(context.Context) string{"run.wait.cancel": cancel, "run.get": listed} {
		if got := read(assistant); got != line {
			t.Errorf("%s by the waiter's owner's Assistant has a pull request wait detail %q, want %q", name, got, line)
		}
		if got := read(ctx); got != "quokka-check failed" {
			t.Errorf("%s by the waiter's owner in person has a pull request wait detail %q, want the check names", name, got)
		}
	}
}

// TestCarriedWaitersConditionsReadTheLineToOutsideAgents: what a carried
// session waits on reads as its own text in run.get and run.wait.cancel, a
// condition with no detail included.
func TestCarriedWaitersConditionsReadTheLineToOutsideAgents(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	_, admin := addMember(t, c.testEnv, "Abe", domain.RoleSuperAdmin, false)
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	terminal := protocol.WaitCondition{ID: "wat-1", Spec: "terminal:quokka:exited", Kind: protocol.WaitKindTerminalExited, State: protocol.WaitCancelled,
		Summary: "the command in terminal quokka is running", LastError: "read terminal quokka", Observed: protocol.WaitObserved{Command: "quokka"}}
	pull := protocol.WaitCondition{ID: "wat-1", Spec: "pr:acme/quokka#77:checks@face1234", Kind: protocol.WaitKindPRChecks, Repo: "acme/quokka", Number: 77,
		HeadSHA: "face1234", State: protocol.WaitError, Summary: "Cloudfield cannot read the target", Observed: protocol.WaitObserved{HeadSHA: "face1234"}}
	session := protocol.WaitCondition{ID: "wat-1", Spec: "run:run-quokka:finished", Kind: protocol.WaitKindRunFinished, RunID: string(c.run.ID), State: protocol.WaitError}
	cancel := func(ctx context.Context) protocol.WaitCondition {
		t.Helper()
		res, perr := c.srv.runWaitCancel(ctx, admin.ID, []byte(`{"run_id":"`+string(c.run.ID)+`","wait_id":"wat-1"}`))
		if perr != nil {
			t.Fatal(perr)
		}
		return res.(protocol.RunWaitCancelResult).Wait
	}
	listed := func(ctx context.Context) protocol.WaitCondition {
		t.Helper()
		out := make([]protocol.Run, 1)
		if err := c.srv.fillWaitConditions(ctx, admin.ID, []*domain.Run{c.run}, out); err != nil {
			t.Fatal(err)
		}
		return out[0].WaitConditions[0]
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	for _, written := range []protocol.WaitCondition{terminal, pull, session} {
		c.srv.cfg.Services.Watches = fakeRunWaits{waits: []protocol.WaitCondition{written}}
		for name, read := range map[string]func(context.Context) protocol.WaitCondition{"run.wait.cancel": cancel, "run.get": listed} {
			got := read(context.WithValue(ctx, assistantCallKey{}, true))
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if text := string(raw); got.Spec != line || got.RunID != "" || strings.Contains(text, "quokka") || strings.Contains(text, "77") || strings.Contains(text, "face1234") {
				t.Errorf("%s of %s by an admin's Assistant = %s, want the line and nothing of the target", name, written.Spec, text)
			}
			if got := read(ctx); got.Spec != written.Spec || got.Repo != written.Repo || got.Number != written.Number || got.RunID != written.RunID || got.HeadSHA != written.HeadSHA || got.Observed != written.Observed {
				t.Errorf("%s of %s by an admin in person = %+v, want it as written", name, written.Spec, got)
			}
		}
	}
}

// TestCarriedDeliveryReadsTheLineToOutsideAgents: knowledge.delivery of a
// carried session's pack answers an admin's Assistant, outside the tree,
// with the line in place of a subsession's task, which the
// carried session wrote, and in place of the pack's text; the
// admin in person and the tree owner's Assistant read both.
func TestCarriedDeliveryReadsTheLineToOutsideAgents(t *testing.T) {
	ctx := t.Context()
	e := newScopedMemoryEnv(t)
	svc := carry.NewService(e.db, &carrytest.Marks{}, &carrytest.Sink{})
	_, cara := addMember(t, e, "Cara", domain.RoleCollaborator, false)
	svc.SetSessions(&carrytest.Sessions{Read: e.db.GetRun, Names: map[domain.MemberID]string{cara.ID: "Cara"}})
	e.srv.cfg.Carry = svc
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, cara.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	root := &domain.Run{WorkspaceID: e.ws.ID, MemberID: cara.ID, Task: "ship the release", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, root); err != nil {
		t.Fatal(err)
	}
	child := newCarryChild(t, e, root, cara.ID, "quokka-child")
	if _, err := e.db.AdoptCarriedTrees(ctx, cara.ID, []domain.RunID{root.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	if err := e.db.SetWorkspaceKnowledge(ctx, e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	gen, err := e.db.MarkKnowledgeResolve(ctx, root.ID, string(store.KnowledgeLaunch))
	if err != nil {
		t.Fatal(err)
	}
	const body = "<cloudfield-context>quokka-child</cloudfield-context>"
	if _, err = e.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: root.ID, Member: cara.ID, Resolve: gen, Seq: 1, Hash: "sha256:1",
		Event: store.KnowledgeLaunch, Channel: "system prompt", Attempt: "launch", Body: body, InlineBody: body, Lines: []store.KnowledgePackLine{
			{Form: store.KnowledgeFormInline, RunID: child.ID, Block: "reference", Shown: "omitted", Why: "finished in the last 48h"},
		}}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(protocol.KnowledgeDeliveryParams{RunID: string(root.ID), Text: true})
	if err != nil {
		t.Fatal(err)
	}
	read := func(client *Local, who string) *protocol.KnowledgeDelivery {
		t.Helper()
		out, perr := client.Call(ctx, protocol.MethodKnowledgeDelivery, raw)
		if perr != nil {
			t.Fatalf("knowledge.delivery by %s: %v", who, perr)
		}
		var res protocol.KnowledgeDeliveryResult
		if err := json.Unmarshal(out, &res); err != nil || res.Delivery == nil || len(res.Delivery.Lines) != 1 {
			t.Fatalf("knowledge.delivery by %s = %s, want the pack and its one line", who, out)
		}
		return res.Delivery
	}
	got := read(e.srv.AssistantLocal(e.member.ID), "an admin's Assistant")
	if want := fmt.Sprintf(carry.HiddenLine, "Cara"); got.Text != want || got.Lines[0].Title != want {
		t.Errorf("knowledge.delivery by an admin's Assistant = text %q, title %q; want the line in place of both", got.Text, got.Lines[0].Title)
	}
	for who, client := range map[string]*Local{"the admin in person": e.srv.Local(e.member.ID), "the tree owner's Assistant": e.srv.AssistantLocal(cara.ID)} {
		if got := read(client, who); got.Text != body || !strings.HasPrefix(got.Lines[0].Title, "quokka-child") {
			t.Errorf("knowledge.delivery by %s = text %q, title %q; want the pack's text and the subsession's task", who, got.Text, got.Lines[0].Title)
		}
	}
}
