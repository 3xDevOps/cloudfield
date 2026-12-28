package carry_test

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAnOutsideAgentReadsOnlyABranchTypedAtLaunch: an agent outside a
// carried session's tree reads its branch, on the run, each repo, a
// subsession and the server's own run, only when a person typed it at
// launch; people and the owner's own agents read every branch.
func TestAnOutsideAgentReadsOnlyABranchTypedAtLaunch(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	const branch = "cloudfield/ibex-login"
	for _, source := range []domain.BranchSource{domain.BranchByAgent, domain.BranchFallback, "", domain.BranchLaunch} {
		for _, c := range []struct {
			who   string
			reads *carry.Reads
			shown bool
		}{
			{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), source == domain.BranchLaunch},
			{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), true},
			{"another member", f.svc.Reads(carry.Person(f.other.ID)), true},
		} {
			want, wantHidden := branch, false
			if !c.shown {
				want, wantHidden = "", true
			}
			wire := protocol.Run{ID: string(root.ID), Branch: branch, BranchSource: string(source),
				Repos: []protocol.RunRepo{{Branch: branch, Primary: true}, {Branch: branch}}}
			c.reads.WireRun(ctx, &wire)
			if wire.Branch != want || wire.BranchRedacted != wantHidden || wire.Repos[0].Branch != want || wire.Repos[1].Branch != want {
				t.Errorf("%s reads a %q branch on the run as %q (redacted %v), repos %q and %q; want %q",
					c.who, source, wire.Branch, wire.BranchRedacted, wire.Repos[0].Branch, wire.Repos[1].Branch, want)
			}
			read := *root
			read.Branch, read.BranchSource = branch, source
			read.Extras = []domain.RunRepo{{Branch: branch}}
			extras := read.Extras
			c.reads.DomainRun(ctx, &read)
			if read.Branch != want || read.Extras[0].Branch != want {
				t.Errorf("%s reads a %q branch of the server's run as %q, its extra repo's as %q; want %q",
					c.who, source, read.Branch, read.Extras[0].Branch, want)
			}
			if extras[0].Branch != branch {
				t.Errorf("reading a %q branch for %s changed the run's own extra repo to %q", source, c.who, extras[0].Branch)
			}
			child := protocol.Child{RunID: string(root.ID), Branch: branch}
			c.reads.WireChild(ctx, &child, &read)
			if child.Branch != want || child.BranchRedacted != wantHidden {
				t.Errorf("%s reads a %q branch of a subsession as %q (redacted %v), want %q", c.who, source, child.Branch, child.BranchRedacted, want)
			}
		}
	}
}

// TestAnOutsideAgentReadsAnInheritedBaseAsItsParentsBranch: a
// subsession's base taken from its carried parent's branch reads, for an
// agent outside the tree, as that branch does: only when a person typed
// it at launch. A base from the workspace stays, and a subsession with no
// run reads its branch as one its agent named.
func TestAnOutsideAgentReadsAnInheritedBaseAsItsParentsBranch(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	const branch = "cloudfield/ibex-login"
	outside := func() *carry.Reads { return f.svc.Reads(carry.Viewer{Member: f.other.ID}) }
	for _, source := range []domain.BranchSource{domain.BranchByAgent, domain.BranchFallback, "", domain.BranchLaunch} {
		if err := f.db.SetRunBranch(ctx, root.ID, branch, source); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			who   string
			reads *carry.Reads
			shown bool
		}{
			{"another member's Assistant", outside(), source == domain.BranchLaunch},
			{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), true},
			{"another member", f.svc.Reads(carry.Person(f.other.ID)), true},
		} {
			want := ""
			if c.shown {
				want = branch
			}
			wire := protocol.Run{ID: "run-child", ParentRunID: string(root.ID), BaseBranch: branch, BaseSource: domain.BaseFromRun,
				Repos: []protocol.RunRepo{{BaseBranch: branch, Primary: true}, {BaseBranch: "main"}}}
			c.reads.WireRun(ctx, &wire)
			if wire.BaseBranch != want || wire.Repos[0].BaseBranch != want || wire.Repos[1].BaseBranch != "main" {
				t.Errorf("%s reads a base from a %q parent branch as %q, repos %+v; want %q and main", c.who, source, wire.BaseBranch, wire.Repos, want)
			}
			read := domain.Run{ID: "run-child", ParentRunID: root.ID, BaseBranch: branch, BaseSource: domain.BaseFromRun}
			c.reads.DomainRun(ctx, &read)
			if read.BaseBranch != want {
				t.Errorf("%s reads a base from a %q parent branch of the server's run as %q, want %q", c.who, source, read.BaseBranch, want)
			}
		}
	}
	renamed := protocol.Run{ID: "run-child", ParentRunID: string(root.ID), BaseBranch: "cloudfield/ibex-draft", BaseSource: domain.BaseFromRun}
	outside().WireRun(ctx, &renamed)
	if renamed.BaseBranch != "" {
		t.Errorf("an outside agent reads a base its parent's typed branch no longer names as %q", renamed.BaseBranch)
	}
	workspace := protocol.Run{ID: "run-child", ParentRunID: string(root.ID), BaseBranch: "main", BaseSource: "workspace"}
	outside().WireRun(ctx, &workspace)
	if workspace.BaseBranch != "main" {
		t.Errorf("an outside agent reads a base from the workspace as %q", workspace.BaseBranch)
	}
	// Once its parent is deleted, a base reads hidden even when a person
	// typed the parent's branch.
	if err := f.db.SetRunBranch(ctx, root.ID, branch, domain.BranchLaunch); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: root.ID, RootRunID: root.ID, TreeKey: string(root.ID),
		WorkspaceID: f.ws.ID, OwnerID: f.owner.ID, AccountID: f.owner.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "kid",
		Task: "kid", BaseBranch: branch, IdempotencyKey: "kid", RequestHash: "kid"}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.DeleteRun(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	orphaned := protocol.Run{ID: "run-child", ParentRunID: string(root.ID), BaseBranch: branch, BaseSource: domain.BaseFromRun}
	outside().WireRun(ctx, &orphaned)
	if orphaned.BaseBranch != "" {
		t.Errorf("an outside agent reads the base %q of a subsession whose carried parent is deleted", orphaned.BaseBranch)
	}
	child := protocol.Child{RunID: string(root.ID), Branch: branch}
	outside().WireChild(ctx, &child, nil)
	if child.Branch != "" || !child.BranchRedacted {
		t.Errorf("an outside agent reads the branch of a subsession with no run as %q (redacted %v)", child.Branch, child.BranchRedacted)
	}
}
