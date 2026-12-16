package carry_test

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
