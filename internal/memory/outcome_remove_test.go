package memory

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// A pinned note of a deleted session stays hidden from a member who is not
// a super admin, as on main: rm, pin, unpin and a replacement answer not
// found, though its knowledge copy lies within their reach. A session
// outcome no note made is still theirs to remove.
func TestHiddenNoteStaysNotFoundBesideSessionOutcomes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ws := string(f.ws.ID)
	scoped, err := New(Config{Store: f.db, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.GrantWorkspace(ctx, f.ws.ID, f.dana.ID, ""); err != nil {
		t.Fatal(err)
	}
	gone := f.run(f.dana, "claude", "deleted later")
	added, err := f.agentAdd(gone, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "Hidden heron note"})
	if err != nil {
		t.Fatal(err)
	}
	note := added.Item.ID
	if _, err = scoped.Pin(ctx, f.dana.ID, protocol.MemoryPinParams{WorkspaceID: ws, ID: note}); err != nil {
		t.Fatal(err)
	}
	if err = f.db.DeleteRun(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		what string
		call func() error
	}{
		{"pin", func() error {
			_, callErr := scoped.Pin(ctx, f.dana.ID, protocol.MemoryPinParams{WorkspaceID: ws, ID: note, Scope: protocol.MemoryScopeMember})
			return callErr
		}},
		{"unpin", func() error {
			_, callErr := scoped.Unpin(ctx, f.dana.ID, protocol.MemoryUnpinParams{WorkspaceID: ws, ID: note})
			return callErr
		}},
		{"add --supersedes", func() error {
			_, callErr := scoped.Add(ctx, f.dana.ID, protocol.MemoryAddParams{WorkspaceID: ws, Kind: protocol.MemoryKindGotcha,
				Text: "Replacing the hidden note", Supersedes: note})
			return callErr
		}},
		{"rm", func() error {
			_, callErr := scoped.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, ID: note})
			return callErr
		}},
	} {
		if callErr := tc.call(); callErr == nil || !strings.Contains(callErr.Error(), "not found") {
			t.Errorf("memory %s of a deleted session's pinned note = %v; want not found", tc.what, callErr)
		}
	}
	if kept, _, getErr := f.db.GetMemory(ctx, f.ws.ID, note, nil); getErr != nil || kept.PinnedAt == nil {
		t.Errorf("the hidden note after those calls = %+v, %v; want it left pinned", kept, getErr)
	}

	if err = f.db.SetWorkspaceKnowledge(ctx, f.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	f.report(t, f.run(f.dana, "claude", "reports"), "Heron outcome", "o1")
	found, err := scoped.KnowledgeSearch(ctx, f.dana.ID, protocol.KnowledgeSearchParams{WorkspaceID: ws, Words: "heron", Sessions: true})
	if err != nil || len(found.Items) != 1 {
		t.Fatalf("session outcomes = %+v, %v; want one", found.Items, err)
	}
	outcome := found.Items[0].ID
	if res, rmErr := scoped.Remove(ctx, f.dana.ID, protocol.MemoryRmParams{WorkspaceID: ws, ID: outcome}); rmErr != nil || !slices.Equal(res.IDs, []string{outcome}) {
		t.Errorf("memory rm %s = %+v, %v; want it removed", outcome, res, rmErr)
	}
}
