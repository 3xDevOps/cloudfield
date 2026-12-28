package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// A member whose role reaches every workspace loads their rules and
// entries scoped to any of them.
func TestRoleThatReachesEveryWorkspaceLoadsItsScopes(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	if _, err := f.db.SetMemberRole(ctx, f.a.m.id, domain.RoleSuperAdmin, ""); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "shop"}
	if err := f.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	r, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: f.a.m.id, Workspace: ws.ID, Words: "keep every summary under five lines",
		Source: "settings", SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindProcedure, Slug: "shop-deploy", Body: "deploy steps: tag, then promote",
		WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, WorkspaceID: ws.ID}); err != nil {
		t.Fatal(err)
	}
	conv, err := f.files(t).open(ctx, f.a.m.id, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	if !conv.loaded[r.ID] {
		t.Fatalf("loaded rules = %v; want %s", conv.loaded, r.ID)
	}
	if _, perr := f.a.read("procedures/shop-deploy.md"); perr != nil {
		t.Fatalf("read of an entry in a reached workspace = %v", perr)
	}
	if res := f.a.search("deploy"); len(res.Results) != 1 {
		t.Fatalf("search = %+v; want the entry", res.Results)
	}
}

// A read that finds nothing the member may read, by path or by id, leaves
// the private-read mark as it was.
func TestRefusedReadLeavesPrivateMark(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	put := func(slug string, scope domain.WorkspaceID) memstore.Entry {
		t.Helper()
		e, err := f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindPrivate, Slug: slug, Body: "the review talk with member-b",
			WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, WorkspaceID: scope})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	left, open := put("left-talk", "ws-left"), put("any-talk", "")
	for _, path := range []string{"private/left-talk.md", "private/" + left.ID, "lessons/" + open.ID} {
		if _, perr := f.a.read(path); perr == nil || perr.Code != protocol.CodeNotFound {
			t.Fatalf("read %s = %v; want not found", path, perr)
		}
		if marked, err := f.db.PrivateRead(ctx, f.a.m.id); err != nil || marked {
			t.Fatalf("private mark after the refused read of %s = %t, %v; want unmarked", path, marked, err)
		}
	}
	if _, perr := f.a.read("private/any-talk.md"); perr != nil {
		t.Fatal(perr)
	}
	if marked, err := f.db.PrivateRead(ctx, f.a.m.id); err != nil || !marked {
		t.Fatalf("private mark after a read = %t, %v; want marked", marked, err)
	}
}

// A write or retire refused because the conversation has not read the
// private entry at its path, reached or not, leaves the private-read mark
// as it was.
func TestRefusedWriteLeavesPrivateMark(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	for _, scope := range []domain.WorkspaceID{"ws-left", ""} {
		if _, err := f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindPrivate, Slug: "talk-" + strings.TrimPrefix(string(scope), "ws-") + "x", Body: "the review talk with member-b",
			WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, WorkspaceID: scope}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"private/talk-leftx.md", "private/talk-x.md"} {
		if _, perr := f.a.write(path, "private", "a new talk"); perr == nil {
			t.Fatalf("write %s succeeded; want it refused", path)
		}
		if _, perr := f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: path, Reason: "done"}); perr == nil {
			t.Fatalf("retire %s succeeded; want it refused", path)
		}
		if marked, err := f.db.PrivateRead(ctx, f.a.m.id); err != nil || marked {
			t.Fatalf("private mark after the refused change of %s = %t, %v; want unmarked", path, marked, err)
		}
	}
}
