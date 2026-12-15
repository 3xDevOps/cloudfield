package watch

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestCarriedNoticeReadsAsTheLineToAnOutsideAgent: a notice about a run a
// carried session runs reaches another member's Assistant and a session
// outside its tree as the line, and its owner's Assistant as written.
func TestCarriedNoticeReadsAsTheLineToAnOutsideAgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.svc.carried = carry.NewService(h.db, &carrytest.Marks{}, nil)
	carried, outside := h.run(h.ada, "Fix the login redirect"), h.run(h.bob, "Another task")
	if _, err := h.db.AdoptCarriedTrees(h.ctx, h.ada.ID, []domain.RunID{carried.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	w := &store.Watch{TargetKind: protocol.WatchTargetRun, RunID: carried.ID}
	for _, c := range []struct {
		who    string
		reader carry.Viewer
		body   string
	}{
		{"the owner's Assistant", carry.Viewer{Member: h.ada.ID}, "Failed: quokka reason"},
		{"another member's Assistant", carry.Viewer{Member: h.bob.ID}, carry.HiddenLineNoName},
		{"a session outside the tree", carry.Viewer{Member: h.bob.ID, Run: outside.ID}, carry.HiddenLineNoName},
	} {
		if _, body := h.svc.carriedNotice(h.ctx, c.reader, w, "Fix the login redirect", "Failed: quokka reason"); body != c.body {
			t.Errorf("%s reads %q, want %q", c.who, body, c.body)
		}
	}
}
