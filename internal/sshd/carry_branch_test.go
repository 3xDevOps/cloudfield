package sshd

import (
	"context"
	"encoding/json"
	"slices"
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

type listedChildren struct {
	ChildService
	children []protocol.Child
}

func (l listedChildren) Children(context.Context, domain.RunID) (protocol.RunChildrenResult, error) {
	return protocol.RunChildrenResult{Children: slices.Clone(l.children)}, nil
}

// TestASubsessionsBranchesReadByTheRuleOfWhoNamedThem: another member's
// Assistant reads, of a carried session's subsessions, in run.children
// only a branch a person typed at launch, and in run.get a base taken
// from the parent's branch only as it reads that branch.
func TestASubsessionsBranchesReadByTheRuleOfWhoNamedThem(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	root := c.run
	const parentBranch = "cloudfield/quokka-parent"
	if err := c.db.SetRunBranch(ctx, root.ID, parentBranch, domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{root.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	var listed []protocol.Child
	sub := func(key, branch string, source domain.BranchSource) domain.RunID {
		t.Helper()
		r, _, err := c.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: root.ID, RootRunID: root.ID, TreeKey: string(root.ID),
			WorkspaceID: c.ws.ID, OwnerID: c.member.ID, AccountID: c.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: key,
			Task: key, BaseBranch: parentBranch, IdempotencyKey: key, RequestHash: key})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.db.CreateRunWithID(ctx, &domain.Run{ID: r.RunID, WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: key, Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: branch, BranchSource: source, BaseBranch: parentBranch,
			BaseSource: domain.BaseFromRun}); err != nil {
			t.Fatal(err)
		}
		listed = append(listed, protocol.Child{RunID: string(r.RunID), ParentRunID: string(root.ID), Branch: branch})
		return r.RunID
	}
	typed := sub("typed", "cloudfield/typed-at-launch", domain.BranchLaunch)
	named := sub("named", "cloudfield/quokka-named", domain.BranchByAgent)
	c.srv.cfg.Services.Children = listedChildren{children: listed}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)

	for _, r := range []struct {
		who    string
		local  *Local
		person bool
	}{{"Bob's Assistant", c.srv.AssistantLocal(bob.ID), false}, {"Bob", c.srv.Local(bob.ID), true}} {
		raw, perr := r.local.Call(ctx, protocol.MethodRunChildren, json.RawMessage(`{"run_id":"`+string(root.ID)+`"}`))
		if perr != nil {
			t.Fatalf("%s: run.children: %v", r.who, perr)
		}
		var children protocol.RunChildrenResult
		if err := json.Unmarshal(raw, &children); err != nil {
			t.Fatal(err)
		}
		branches := map[domain.RunID]string{}
		for _, ch := range children.Children {
			branches[domain.RunID(ch.RunID)] = ch.Branch
		}
		wantNamed := ""
		if r.person {
			wantNamed = "cloudfield/quokka-named"
		}
		if branches[typed] != "cloudfield/typed-at-launch" || branches[named] != wantNamed {
			t.Errorf("%s reads branches %v in run.children; want the typed one and %q for the named one", r.who, branches, wantNamed)
		}
		raw, perr = r.local.Call(ctx, protocol.MethodRunGet, json.RawMessage(`{"run_id":"`+string(named)+`"}`))
		if perr != nil {
			t.Fatalf("%s: run.get: %v", r.who, perr)
		}
		var got protocol.RunResult
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		wantBase := ""
		if r.person {
			wantBase = parentBranch
		}
		if got.Run.BaseBranch != wantBase {
			t.Errorf("%s reads the base %q in run.get, want %q", r.who, got.Run.BaseBranch, wantBase)
		}
		raw, perr = r.local.Call(ctx, protocol.MethodRunList, json.RawMessage(`{"ids":["`+string(named)+`"]}`))
		if perr != nil {
			t.Fatalf("%s: run.list: %v", r.who, perr)
		}
		var list protocol.RunListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Runs) != 1 || list.Runs[0].BaseBranch != wantBase {
			t.Errorf("%s reads %+v in run.list, want the subsession with the base %q", r.who, list.Runs, wantBase)
		}
	}
}
