package sshd

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestRunGetReadsACarriedSessionsRefusalsByKind: run.get gives another
// member's Assistant the line in place of git's error and the note of a
// carried session's unpublished branch, no branch its agent named, and the
// line in place of its refused checkout's error and what its VM reported;
// the member reads them as written.
func TestRunGetReadsACarriedSessionsRefusalsByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := c.run.ID
	const branch = "cloudfield/quokka-login"
	if err := c.db.SetRunBranch(ctx, run, branch, domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.UpdateRunStatus(ctx, run, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	written := protocol.PublishRefusal{Branch: branch, Outcome: string(domain.PublishCommitFailed), Error: "quokka hook", Note: "quokka note"}
	c.runs.mu.Lock()
	c.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{run: {written}}
	c.runs.mu.Unlock()
	if err := c.db.SetCheckoutRefused(ctx, run, run, time.Now(), "quokka error", "quokka reported"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	params := json.RawMessage(`{"run_id":"` + string(run) + `"}`)
	get := func(who string, local *Local) protocol.Run {
		t.Helper()
		raw, perr := local.Call(ctx, protocol.MethodRunGet, params)
		if perr != nil {
			t.Fatalf("%s: run.get: %v", who, perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Run.PublishRefusals) != 1 || out.Run.CheckoutRefused == nil {
			t.Fatalf("%s reads refusals %+v and refused checkout %+v, want one of each", who, out.Run.PublishRefusals, out.Run.CheckoutRefused)
		}
		return out.Run
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	agent := get("Bob's Assistant", c.srv.AssistantLocal(bob.ID))
	if p := agent.PublishRefusals[0]; p.Branch != "" || p.Error != line || p.Note != line {
		t.Errorf("Bob's Assistant reads the unpublished branch %+v, want no branch and the line as its error and note", p)
	}
	if r := agent.CheckoutRefused; r.Error != line || r.Reported != line {
		t.Errorf("Bob's Assistant reads the refused checkout %+v, want the line as its error and report", r)
	}
	person := get("Bob", c.srv.Local(bob.ID))
	if p := person.PublishRefusals[0]; p != written {
		t.Errorf("Bob reads the unpublished branch %+v, want %+v", p, written)
	}
	if r := person.CheckoutRefused; r.Error != "quokka error" || r.Reported != "quokka reported" {
		t.Errorf("Bob reads the refused checkout %+v, want it as written", r)
	}
}
