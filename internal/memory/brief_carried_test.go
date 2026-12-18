package memory

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TestBriefNamesACarriedBranchOnlyToThoseWhoReadIt: a session outside a
// carried session's tree reads its branch in the brief only when a person
// typed it at launch; a person reads every branch.
func TestBriefNamesACarriedBranchOnlyToThoseWhoReadIt(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.svc.SetCarriedReads(carry.NewService(f.db, &carrytest.Marks{}, nil))
	named := f.run(f.dana, "claude", "Fix the lease")
	typed := f.run(f.dana, "claude", "Fix the queue")
	reader := f.run(f.dana, "claude", "Read the brief")
	for r, source := range map[*domain.Run]domain.BranchSource{named: domain.BranchByAgent, typed: domain.BranchLaunch} {
		if err := f.db.SetRunBranch(ctx, r.ID, "cloudfield/ibex-"+string(source), source); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.AdoptCarriedTrees(ctx, f.dana.ID, []domain.RunID{r.ID}, "dev-test", time.Now()); err != nil {
			t.Fatal(err)
		}
		f.finish(r, time.Hour)
	}
	text, err := f.svc.Brief(ctx, f.ws.ID, f.dana.ID, f.dana.ID, reader.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "ibex-agent") || !strings.Contains(text, "`cloudfield/ibex-launch`") {
		t.Errorf("a session outside the carried trees reads the brief:\n%s\nwant only the branch typed at launch", text)
	}
	described, err := f.svc.DescribeBrief(ctx, f.ws.ID, f.dana.ID, carry.Person(f.dana.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(described.Text, "`cloudfield/ibex-agent`") || !strings.Contains(described.Text, "`cloudfield/ibex-launch`") {
		t.Errorf("a person reads the brief:\n%s\nwant both branches", described.Text)
	}
}
