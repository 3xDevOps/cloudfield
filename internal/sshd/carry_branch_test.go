package sshd

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// TestASubsessionsBranchesReadByTheRuleOfWhoNamedThem: while carrying is on,
// another member's Assistant reads, of a carried session's subsessions, in
// run.children only a branch a person typed at launch, and in run.get a
// base taken from the parent's branch only as it reads that branch.
func TestASubsessionsBranchesReadByTheRuleOfWhoNamedThem(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	root := c.run
	const parentBranch = "cloudfield/quokka-parent"
	if err := c.db.SetRunBranch(ctx, root.ID, parentBranch, domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	c.db.SetCarryLaunch(func(context.Context, *sql.Tx, *domain.Run) (string, int, bool, error) { return "", 0, false, nil })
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
			BaseSource: domain.BaseFromRun, BaseCommit: "aaaa", LastCommit: "bbbb", LastCommitAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		listed = append(listed, protocol.Child{RunID: string(r.RunID), ParentRunID: string(root.ID), Branch: branch})
		return r.RunID
	}
	typed := sub("typed", "cloudfield/typed-at-launch", domain.BranchLaunch)
	named := sub("named", "cloudfield/quokka-named", domain.BranchByAgent)
	hidden := sub("hidden", "cloudfield/quokka-hidden", domain.BranchByAgent)
	if err := c.db.RecordWorkingBranch(ctx, hidden, "", "quokka-switched"); err != nil {
		t.Fatal(err)
	}
	if err := c.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: named, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7",
		State: "open", Title: "a subsession's pull request", HeadBranch: "cloudfield/quokka-named", BaseBranch: parentBranch, ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	c.srv.cfg.Services.Children = listedChildren{children: listed}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	namedRun, err := c.db.GetRun(ctx, named)
	if err != nil {
		t.Fatal(err)
	}
	opened := protocol.RunPullRequest{BaseBranch: parentBranch, HeadBranch: "cloudfield/quokka-named"}
	readPR(ctx, c.svc.Reads(carry.Viewer{Member: bob.ID}), namedRun, "", &opened)
	if opened.BaseBranch != "" || opened.HeadBranch != "" {
		t.Errorf("Bob's Assistant reads a subsession's pull request in run.pr.* as base %q, head %q; want neither", opened.BaseBranch, opened.HeadBranch)
	}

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
		if branches[typed] != "cloudfield/typed-at-launch" || branches[named] != wantNamed || branches[hidden] != strings.Replace(wantNamed, "named", "hidden", 1) {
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
		if len(got.PullRequests) != 1 || got.PullRequests[0].BaseBranch != wantBase {
			t.Errorf("%s reads the pull requests %+v in run.get, want one with the base %q", r.who, got.PullRequests, wantBase)
		}
		raw, perr = r.local.Call(ctx, protocol.MethodRunCloseCheck, json.RawMessage(`{"run_ids":["`+string(typed)+`","`+string(hidden)+`"]}`))
		if perr != nil {
			t.Fatalf("%s: run.close_check: %v", r.who, perr)
		}
		var check protocol.RunCloseCheckResult
		if err := json.Unmarshal(raw, &check); err != nil {
			t.Fatal(err)
		}
		hiddenWork := "Commits on its branch are not merged into its base branch"
		if r.person {
			hiddenWork = "Merge not confirmed for work on quokka-switched. Cloudfield backup: cloudfield/quokka-hidden"
		}
		for i, want := range []string{"Commits on cloudfield/typed-at-launch are not merged into " + cmp.Or(wantBase, "its base branch"), hiddenWork} {
			if len(check.Runs) != 2 || !slices.ContainsFunc(check.Runs[i].Warnings, func(w protocol.CloseWarning) bool {
				return w.Detail == want+". The branch stays; merge it or open a pull request"
			}) {
				t.Errorf("%s reads the close check %+v, want the warning %q", r.who, check.Runs, want)
			}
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

type countedGets struct {
	store.Store
	store.IdentityStore
	of   domain.RunID
	gets *atomic.Int32
}

func (s countedGets) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if id == s.of {
		s.gets.Add(1)
	}
	return s.Store.GetRun(ctx, id)
}

// TestRunChildrenReadsNoSubsessionWhileNothingIsHidden: run.children reads
// no healthy subsession's session for a person, or for an agent while no
// session is carried.
func TestRunChildrenReadsNoSubsessionWhileNothingIsHidden(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	r, _, err := c.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: c.run.ID, RootRunID: c.run.ID, TreeKey: string(c.run.ID),
		WorkspaceID: c.ws.ID, OwnerID: c.member.ID, AccountID: c.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "kid",
		Task: "kid", IdempotencyKey: "kid", RequestHash: "kid"})
	if err != nil {
		t.Fatal(err)
	}
	if err = c.db.CreateRunWithID(ctx, &domain.Run{ID: r.RunID, WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "kid", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/kid", BranchSource: domain.BranchByAgent}); err != nil {
		t.Fatal(err)
	}
	c.srv.cfg.Services.Children = listedChildren{children: []protocol.Child{{RunID: string(r.RunID), ParentRunID: string(c.run.ID), Branch: "cloudfield/kid"}}}
	gets := &atomic.Int32{}
	c.srv.cfg.Store = countedGets{Store: c.store, IdentityStore: c.db, of: r.RunID, gets: gets}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	for who, local := range map[string]*Local{"Bob": c.srv.Local(bob.ID), "Bob's Assistant": c.srv.AssistantLocal(bob.ID)} {
		if _, perr := local.Call(ctx, protocol.MethodRunChildren, json.RawMessage(`{"run_id":"`+string(c.run.ID)+`"}`)); perr != nil {
			t.Fatalf("%s: run.children: %v", who, perr)
		}
		if n := gets.Swap(0); n != 0 {
			t.Errorf("%s's run.children read the subsession %d times while nothing is carried", who, n)
		}
	}
}
