package assistant

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Search and read return only entries for every workspace or one the
// member reaches now; a scope the member does not reach is refused.
func TestRecallKeepsToWorkspacesTheMemberReaches(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	ws := &domain.Workspace{Name: "shop"}
	if err := f.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(ctx, ws.ID, f.a.m.id, ""); err != nil {
		t.Fatal(err)
	}
	put := func(slug string, scope domain.WorkspaceID) {
		t.Helper()
		if _, err := f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindProcedure, Slug: slug, Body: "deploy steps: tag, then promote",
			WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, WorkspaceID: scope}); err != nil {
			t.Fatal(err)
		}
	}
	put("shop-deploy", ws.ID)
	put("left-deploy", "ws-left")
	put("any-deploy", "")

	got := map[string]bool{}
	for _, r := range f.a.search("deploy").Results {
		got[r.Path] = true
	}
	if !got["procedures/shop-deploy.md"] || !got["procedures/any-deploy.md"] || got["procedures/left-deploy.md"] {
		t.Fatalf("search = %v; want the reached and unscoped entries only", got)
	}
	if _, perr := f.a.read("procedures/left-deploy.md"); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("read of an entry in a workspace left = %v; want not found", perr)
	}
	if _, perr := f.a.read("procedures/shop-deploy.md"); perr != nil {
		t.Fatalf("read of a reached entry = %v", perr)
	}
	raw, _ := json.Marshal(protocol.AssistantMyMemorySearchParams{Query: "deploy", Scope: "ws-left"})
	if _, perr := f.a.c.Call(ctx, protocol.MethodAssistantMyMemorySearch, raw); perr == nil || perr.Message != "scope `ws-left` is not a workspace you belong to" {
		t.Fatalf("search in a scope not reached = %v; want S-2", perr)
	}
}
