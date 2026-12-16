package sshd

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestRunGetGivesACarriedBranchOnlyToThoseWhoReadIt: run.get gives
// another member's Assistant no branch of a carried session its agent
// named, on the run or any of its repos, and marks it; the member reads
// it as a person.
func TestRunGetGivesACarriedBranchOnlyToThoseWhoReadIt(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := c.run.ID
	lib := &domain.Workspace{Name: "lib", BaseBranch: domain.DefaultBaseBranch}
	if err := c.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	const branch = "cloudfield/quokka-login"
	if err := c.db.SetRunRepos(ctx, run, []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", Branch: branch, BaseBranch: "main"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.db.SetRunBranch(ctx, run, branch, domain.BranchByAgent); err != nil {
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
		if len(out.Run.Repos) != 2 {
			t.Fatalf("%s reads repos %+v, want the primary and lib", who, out.Run.Repos)
		}
		return out.Run
	}
	agent := get("Bob's Assistant", c.srv.AssistantLocal(bob.ID))
	if agent.Branch != "" || !agent.BranchRedacted || agent.Repos[0].Branch != "" || agent.Repos[1].Branch != "" {
		t.Errorf("Bob's Assistant reads branch %q (redacted %v), repos %+v; want none, marked", agent.Branch, agent.BranchRedacted, agent.Repos)
	}
	person := get("Bob", c.srv.Local(bob.ID))
	if person.Branch != branch || person.BranchRedacted || person.Repos[0].Branch != branch || person.Repos[1].Branch != branch {
		t.Errorf("Bob reads branch %q (redacted %v), repos %+v; want %q everywhere", person.Branch, person.BranchRedacted, person.Repos, branch)
	}
}
