package memory

import (
	"context"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// With the knowledge switch on, memory rm ID and memory rm --run remove a
// session outcome no note made, as they remove an outcome note: a viewer
// is refused and the outcome stays, a collaborator removes it, and then
// neither session search nor knowledge show finds it.
func TestMemoryRmRemovesSessionOutcomes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ws := string(f.ws.ID)
	if err := f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	idRun, runRun := f.run(f.dana, "claude", "one"), f.run(f.dana, "claude", "two")
	byID, byRun := idRun.ID, runRun.ID
	f.report(t, idRun, "Puffin removed by id", "i1")
	f.report(t, runRun, "Puffin removed with its session", "r1")
	search := func() map[domain.RunID]string {
		t.Helper()
		found, err := f.svc.KnowledgeSearch(ctx, f.dana.ID, protocol.KnowledgeSearchParams{WorkspaceID: ws, Words: "puffin", Sessions: true})
		if err != nil {
			t.Fatal(err)
		}
		ids := map[domain.RunID]string{}
		for _, item := range found.Items {
			ids[domain.RunID(item.RunID)] = item.ID
		}
		return ids
	}
	outcomes := search()
	if len(outcomes) != 2 {
		t.Fatalf("session outcomes = %v; want one for each session", outcomes)
	}

	vic := f.member("Vic", domain.RoleViewer)
	if _, err := f.svc.Remove(ctx, vic.ID, protocol.MemoryRmParams{WorkspaceID: ws, ID: outcomes[byID]}); err == nil {
		t.Error("a viewer's memory rm of a session outcome succeeded; want refused")
	}
	if _, err := f.svc.Remove(ctx, vic.ID, protocol.MemoryRmParams{WorkspaceID: ws, RunID: string(byRun)}); err == nil {
		t.Error("a viewer's memory rm --run succeeded; want refused")
	}
	if got := search(); len(got) != 2 {
		t.Fatalf("session outcomes after the viewer's attempts = %v; want both", got)
	}

	if res, err := f.svc.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, ID: outcomes[byID]}); err != nil || !slices.Equal(res.IDs, []string{outcomes[byID]}) {
		t.Errorf("memory rm %s = %+v, %v; want it removed", outcomes[byID], res, err)
	}
	if res, err := f.svc.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, RunID: string(byRun)}); err != nil || !slices.Equal(res.IDs, []string{outcomes[byRun]}) {
		t.Errorf("memory rm --run %s = %+v, %v; want its session outcome removed", byRun, res, err)
	}
	if got := search(); len(got) != 0 {
		t.Errorf("session outcomes after removal = %v; want none", got)
	}
	for _, id := range outcomes {
		if _, err := f.svc.KnowledgeShow(ctx, f.dana.ID, protocol.KnowledgeShowParams{WorkspaceID: ws, ID: id}); err == nil {
			t.Errorf("knowledge show %s after removal succeeded; want not found", id)
		}
	}
}
