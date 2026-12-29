package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func memoryMembers(t *testing.T, db *DB) (a, b domain.MemberID) {
	t.Helper()
	return mustCreateMember(t, db).ID, mustCreateTeammate(t, db).ID
}

func personWrite(kind memstore.Kind, slug, body string) memstore.Write {
	return memstore.Write{Kind: kind, Slug: slug, Body: body, WrittenBy: memstore.ByPerson,
		SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson}
}

func mustPut(t *testing.T, db *DB, member domain.MemberID, w memstore.Write) memstore.Entry {
	t.Helper()
	e, err := db.PutMemoryEntry(context.Background(), member, w)
	if err != nil {
		t.Fatalf("PutMemoryEntry %s: %v", memstore.Path(w.Kind, w.Slug), err)
	}
	return e
}

func isNotFound(err error) bool {
	var nf *memstore.NotFoundError
	return errors.Is(err, ErrNotFound) && errors.As(err, &nf)
}

func TestMemoryIsolationAcrossMembers(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, b, ""); err != nil {
		t.Fatal(err)
	}
	bw := personWrite(memstore.KindLesson, "flaky-ci", "retry the release job once")
	bw.WorkspaceID = ws
	be := mustPut(t, db, b, bw)
	bp := mustPut(t, db, b, personWrite(memstore.KindPrivate, "health", "release job notes private"))
	if _, err := db.SetMemoryShare(ctx, b, be.ID, memstore.ShareShareable, be.Version, "dev-b"); err != nil {
		t.Fatalf("b shares their own entry: %v", err)
	}
	be.Version++

	for _, id := range []string{be.ID, bp.ID} {
		if _, err := db.GetMemoryEntry(ctx, a, id, memstore.AudiencePage); !isNotFound(err) {
			t.Errorf("a reads b's %s: %v", id, err)
		}
		if _, err := db.MemoryVersions(ctx, a, id); !isNotFound(err) {
			t.Errorf("a reads the history of b's %s: %v", id, err)
		}
		if _, _, err := db.EditMemoryEntry(ctx, a, id, 1, memstore.Edit{Body: ptr("changed")}); !isNotFound(err) {
			t.Errorf("a edits b's %s: %v", id, err)
		}
		if _, err := db.SetMemoryShare(ctx, a, id, memstore.ShareMine, 2, "dev-a"); !isNotFound(err) {
			t.Errorf("a unshares b's %s: %v", id, err)
		}
		if _, err := db.KeepQuarantined(ctx, a, id, 1, "dev-a"); !isNotFound(err) {
			t.Errorf("a keeps b's %s: %v", id, err)
		}
		if _, err := db.RetireMemoryEntry(ctx, a, id, memstore.Retire{By: memstore.ByAssistant, Reason: "old"}); !isNotFound(err) {
			t.Errorf("a retires b's %s: %v", id, err)
		}
		if _, err := db.ReviewMemoryEntry(ctx, a, id, "retire", 1, "dev-a"); !isNotFound(err) {
			t.Errorf("a reviews b's %s: %v", id, err)
		}
		if _, err := db.UndoMemoryWrite(ctx, a, id, 1, "dev-a"); !isNotFound(err) {
			t.Errorf("a undoes b's %s: %v", id, err)
		}
		if _, _, err := db.ForgetMemoryEntry(ctx, a, id, 1, memstore.PurgeForget, "dev-a", func([]memstore.PurgedEntry) error { return nil }); !isNotFound(err) {
			t.Errorf("a forgets b's %s: %v", id, err)
		}
	}
	if _, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindLesson, "flaky-ci", memstore.AudiencePage); !isNotFound(err) {
		t.Errorf("a reads b's path: %v", err)
	}
	if err := db.TouchMemoryEntries(ctx, a, []string{be.ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if list, page, err := db.ListMemoryEntries(ctx, a, memstore.List{Audience: memstore.AudiencePage}); err != nil || len(list) != 0 || page.Total != 0 {
		t.Errorf("a lists %d entries (total %d): %v", len(list), page.Total, err)
	}
	if found, err := db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "release job", Audience: memstore.AudiencePage}); err != nil || len(found) != 0 {
		t.Errorf("a's search found %d entries: %v", len(found), err)
	}
	if c, err := db.MemoryFolderCounts(ctx, a); err != nil || c.All != 0 || c.Active != 0 || c.ActiveBytes != 0 {
		t.Errorf("a's counts = %+v, %v", c, err)
	}
	if w, err := db.AssistantWritesSince(ctx, a, time.Time{}); err != nil || len(w) != 0 {
		t.Errorf("a's assistant writes = %v, %v", w, err)
	}
	if ch, err := db.MemoryChangesSince(ctx, a, time.Time{}); err != nil || len(ch) != 0 {
		t.Errorf("a's changes = %+v, %v", ch, err)
	}
	// A slug b holds does not refuse a.
	aw := personWrite(memstore.KindLesson, "flaky-ci", "a's own words")
	if _, err := db.PutMemoryEntry(ctx, a, aw); err != nil {
		t.Errorf("a writes the path b holds: %v", err)
	}
	got, err := db.GetMemoryEntry(ctx, b, be.ID, memstore.AudiencePage)
	if err != nil || got.Body != "retry the release job once" || got.UseCount != 0 || got.Share != memstore.ShareShareable {
		t.Fatalf("b's entry after a's calls = %+v, %v; want it untouched", got, err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestMemorySearchFiltersMemberFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	search := func(db *DB, a domain.MemberID) []string {
		found, err := db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "deploy preview", Audience: memstore.AudiencePage})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, e := range found {
			ids = append(ids, e.Slug)
		}
		return ids
	}
	seed := func(db *DB, a domain.MemberID) {
		mustPut(t, db, a, personWrite(memstore.KindProcedure, "deploy", "deploy the preview after CI passes"))
		mustPut(t, db, a, personWrite(memstore.KindProcedure, "preview-deploys", "preview builds run on every branch"))
		mustPut(t, db, a, personWrite(memstore.KindLesson, "cache", "the preview cache expires daily"))
	}
	alone := openTestDB(t)
	aAlone, _ := memoryMembers(t, alone)
	seed(alone, aAlone)
	want := search(alone, aAlone)
	if len(want) != 3 {
		t.Fatalf("a alone finds %v, want three entries", want)
	}

	crowded := openTestDB(t)
	a, b := memoryMembers(t, crowded)
	seed(crowded, a)
	for i := range 40 {
		mustPut(t, crowded, b, personWrite(memstore.KindLesson, fmt.Sprintf("preview-%d", i), "preview preview preview deploy"))
		mustPut(t, crowded, b, personWrite(memstore.KindPrivate, fmt.Sprintf("deploy-%d", i), "deploy deploy cache"))
	}
	if got := search(crowded, a); !reflect.DeepEqual(got, want) {
		t.Fatalf("with b's rows a finds %v, want %v as when alone", got, want)
	}
}

func TestMemoryStateOnWrite(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	for _, level := range []memstore.Level{memstore.LevelTeam, memstore.LevelOutside} {
		w := memstore.Write{Kind: memstore.KindLesson, Slug: "from-" + string(level), Body: "prefer rebasing",
			WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, SourceRef: "msg-1", Trust: level}
		e := mustPut(t, db, a, w)
		if e.State != memstore.StateQuarantined || e.Confirmed {
			t.Fatalf("a write at %s = %s confirmed %t, want quarantined, unconfirmed", level, e.State, e.Confirmed)
		}
		if _, err := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudienceWake); !isNotFound(err) {
			t.Fatalf("a wake reads a quarantined entry: %v", err)
		}
		kept, err := db.KeepQuarantined(ctx, a, e.ID, e.Version, "dev-a")
		if err != nil || kept.State != memstore.StateActive || kept.Trust != level || kept.KeptAt.IsZero() {
			t.Fatalf("Keep = %+v, %v; want active, trust kept, kept_at set", kept, err)
		}
	}
	own := mustPut(t, db, a, memstore.Write{Kind: memstore.KindLesson, Slug: "own", Body: "x",
		WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelOwn})
	if own.State != memstore.StateActive {
		t.Fatalf("an own write = %s, want active", own.State)
	}
}

func TestMemoryLimits(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := memoryMembers(t, db)
	bulk := func(member domain.MemberID, prefix, state, trust string, n, size int) {
		t.Helper()
		now := time.Now().UnixMilli()
		for i := range n {
			if _, err := db.db.ExecContext(ctx, `INSERT INTO assistant_memory (id, member_id, kind, slug, share, state, written_by,
				source_kind, trust, confirmed, version, body, created_at, updated_at)
				VALUES (?, ?, 'lesson', ?, 'mine', ?, 'person', 'settings', ?, 1, 1, ?, ?, ?)`,
				fmt.Sprintf("mem-%s%d", prefix, i), member, fmt.Sprintf("%s-%d", prefix, i), state, trust,
				strings.Repeat("x", size), now, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	bulk(b, "b", "active", "person", 1000, 1)
	bulk(a, "a", "active", "person", 999, 1)
	mustPut(t, db, a, personWrite(memstore.KindLesson, "last", "fits"))
	var le *memstore.LimitError
	if _, err := db.PutMemoryEntry(ctx, a, personWrite(memstore.KindLesson, "over", "one too many")); !errors.As(err, &le) || le.Limit != memstore.LimitActive || le.Count != 1000 {
		t.Fatalf("the 1,001st active entry: %v", err)
	}

	big := openTestDB(t)
	a2, _ := memoryMembers(t, big)
	db = big
	bulk(a2, "big", "active", "person", 256, 8192)
	if _, err := db.PutMemoryEntry(ctx, a2, personWrite(memstore.KindLesson, "byte", "x")); !errors.As(err, &le) || le.Limit != memstore.LimitBytes || le.Count != memstore.MaxActiveBytes+1 {
		t.Fatalf("2 MiB plus one byte: %v", err)
	}
	bulk(a2, "q", "quarantined", "outside", 50, 1)
	w := memstore.Write{Kind: memstore.KindLesson, Slug: "q-51", Body: "x", WrittenBy: memstore.ByAssistant,
		SourceKind: memstore.SourceMessage, Trust: memstore.LevelOutside}
	if _, err := db.PutMemoryEntry(ctx, a2, w); !errors.As(err, &le) || le.Limit != memstore.LimitQuarantined || le.Count != 50 {
		t.Fatalf("the 51st quarantined entry: %v", err)
	}
	if !strings.Contains(le.Error(), "50 entries already wait") {
		t.Fatalf("quarantine limit text = %q", le.Error())
	}
}

func TestMemoryReviewKeepOrRetire(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindContext, "shop", "the shop ships on Fridays"))
	kept, err := db.ReviewMemoryEntry(ctx, a, e.ID, "keep", e.Version, "dev-a")
	if err != nil || kept.State != memstore.StateActive || kept.LastUsedAt.IsZero() || kept.Version != e.Version {
		t.Fatalf("keep = %+v, %v", kept, err)
	}
	var stale *memstore.StaleError
	if _, err = db.ReviewMemoryEntry(ctx, a, e.ID, "retire", e.Version+1, "dev-a"); !errors.As(err, &stale) {
		t.Fatalf("retire at a stale version: %v", err)
	}
	if _, err = db.ReviewMemoryEntry(ctx, a, e.ID, "drop", e.Version, "dev-a"); !errors.Is(err, memstore.ErrReviewAction) {
		t.Fatalf("an unknown action: %v", err)
	}
	retired, err := db.ReviewMemoryEntry(ctx, a, e.ID, "retire", e.Version, "dev-a")
	if err != nil || retired.State != memstore.StateRetired || retired.Version != e.Version+1 {
		t.Fatalf("retire = %+v, %v", retired, err)
	}
	if found, _ := db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "fridays", Audience: memstore.AudiencePage}); len(found) != 1 {
		t.Fatalf("a retired entry is no longer searchable: %v", found)
	}
}

func TestPathReuseCannotShareOrUndo(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindProcedure, "release", "tag, then promote")
	w.WorkspaceID = ws
	first := mustPut(t, db, a, w)
	if _, err := db.ReviewMemoryEntry(ctx, a, first.ID, "retire", first.Version, "dev-2"); err != nil {
		t.Fatal(err)
	}
	second := mustPut(t, db, a, w)
	var stale *memstore.StaleError
	if _, err := db.SetMemoryShare(ctx, a, first.ID, memstore.ShareShareable, first.Version, "dev-1"); !errors.As(err, &stale) {
		t.Fatalf("share with the old id and version: %v", err)
	}
	var undo *memstore.UndoError
	if _, err := db.UndoMemoryWrite(ctx, a, first.ID, first.Version, "dev-1"); !errors.As(err, &undo) || !errors.Is(err, ErrConflict) {
		t.Fatalf("undo with the old id and version: %v", err)
	}
	if got, _ := db.GetMemoryEntry(ctx, a, second.ID, memstore.AudiencePage); got.Share != memstore.ShareMine || got.Version != 1 {
		t.Fatalf("the new entry at the path changed: %+v", got)
	}
	q := memstore.Write{Kind: memstore.KindProcedure, Slug: "release", Body: "release from main", WrittenBy: memstore.ByAssistant,
		SourceKind: memstore.SourceMessage, Trust: memstore.LevelTeam}
	quarantined := mustPut(t, db, a, q)
	if _, err := db.KeepQuarantined(ctx, a, second.ID, second.Version, "dev-1"); !errors.Is(err, memstore.ErrNotQuarantined) {
		t.Fatalf("Keep by the active entry's id: %v", err)
	}
	if _, _, err := db.EditMemoryEntry(ctx, a, quarantined.ID, quarantined.Version, memstore.Edit{Body: ptr("x")}); !errors.Is(err, memstore.ErrEditQuarantined) {
		t.Fatalf("Edit by the quarantined entry's id: %v", err)
	}
	kept, err := db.KeepQuarantined(ctx, a, quarantined.ID, quarantined.Version, "dev-1")
	if err != nil || kept.Supersedes != second.ID {
		t.Fatalf("Keep = %+v, %v; want it to supersede the active entry", kept, err)
	}
	if old, _ := db.GetMemoryEntry(ctx, a, second.ID, memstore.AudiencePage); old.State != memstore.StateSuperseded || old.SupersededBy != kept.ID {
		t.Fatalf("the active entry after Keep = %+v", old)
	}
}

func TestMemoryVersionRowsCarryRestrictions(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	until := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	w := memstore.Write{Kind: memstore.KindContext, Slug: "freeze", Body: "the release freeze holds", WrittenBy: memstore.ByAssistant,
		SourceKind: memstore.SourceMessage, SourceRef: "msg-1", Trust: memstore.LevelOwn, WorkspaceID: ws, UntilAt: until,
		Reason: "said in chat", ReasonBy: memstore.ByAssistant}
	first := mustPut(t, db, a, w)
	edited, _, err := db.EditMemoryEntry(ctx, a, first.ID, first.Version, memstore.Edit{Body: ptr("freeze lifted"), ClearUntil: true,
		WorkspaceID: ptr(domain.WorkspaceID("")), Device: "dev-a"})
	if err != nil {
		t.Fatal(err)
	}
	_ = edited
	versions, err := db.MemoryVersions(ctx, a, first.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	v1 := versions[1]
	if v1.WorkspaceID != ws || !v1.UntilAt.Equal(until) || v1.WrittenBy != memstore.ByAssistant || v1.Trust != memstore.LevelOwn ||
		v1.SourceKind != memstore.SourceMessage || v1.SourceRef != "msg-1" || v1.Share != memstore.ShareMine || v1.ChangedBy != memstore.ByAssistant {
		t.Fatalf("version 1 = %+v; want its whole header", v1)
	}
	if v2 := versions[0]; v2.ChangedBy != memstore.ByPerson || v2.Device != "dev-a" || v2.WorkspaceID != "" || !v2.UntilAt.IsZero() {
		t.Fatalf("version 2 = %+v", v2)
	}
	restored, err := db.UndoMemoryWrite(ctx, a, first.ID, 2, "dev-a")
	if err != nil {
		t.Fatal(err)
	}
	if restored.Body != w.Body || restored.WrittenBy != memstore.ByAssistant || restored.Trust != memstore.LevelOwn || restored.Confirmed ||
		restored.WorkspaceID != ws || !restored.UntilAt.Equal(until) || restored.Version != 3 {
		t.Fatalf("Undo restored %+v; want version 1's header whole", restored)
	}
	versions, _ = db.MemoryVersions(ctx, a, first.ID)
	if versions[0].ChangedBy != memstore.ByPerson || versions[0].WrittenBy != memstore.ByAssistant || versions[0].Change != memstore.ChangeRestore {
		t.Fatalf("the undo's version row = %+v; want the person only as who changed it", versions[0])
	}
}

func TestLeaveOffRejoin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, on := range []bool{false, true} {
		db := openTestDB(t)
		db.SetAssistantMemory(on)
		a, _ := memoryMembers(t, db)
		ws := mustCreateWorkspace(t, db).ID
		other := mustCreateWorkspace(t, db).ID
		for _, w := range []domain.WorkspaceID{ws, other} {
			if err := db.GrantWorkspace(ctx, w, a, ""); err != nil {
				t.Fatal(err)
			}
		}
		share := func(slug string, in domain.WorkspaceID) memstore.Entry {
			w := personWrite(memstore.KindLesson, slug, "notes "+slug)
			w.WorkspaceID = in
			e := mustPut(t, db, a, w)
			e, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "dev-a")
			if err != nil {
				t.Fatal(err)
			}
			return e
		}
		here, there := share("here", ws), share("there", other)
		pw := personWrite(memstore.KindPrivate, "mine", "private here")
		pw.WorkspaceID = ws
		private := mustPut(t, db, a, pw)
		if got, _ := db.SharedMemoryEntries(ctx, a, ws, memstore.SharedQuery{}); len(got) != 1 {
			t.Fatalf("on=%t: shared before leaving = %d", on, len(got))
		}
		if err := db.RevokeWorkspaceGrant(ctx, ws, a, ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.GetMemoryEntry(ctx, a, here.ID, memstore.AudiencePage); got.Share != memstore.ShareMine {
			t.Fatalf("on=%t: the left workspace's entry share = %s", on, got.Share)
		}
		if got, _ := db.GetMemoryEntry(ctx, a, there.ID, memstore.AudiencePage); got.Share != memstore.ShareShareable {
			t.Fatalf("on=%t: another workspace's entry share = %s", on, got.Share)
		}
		if got, _ := db.GetMemoryEntry(ctx, a, private.ID, memstore.AudiencePage); got.Share != memstore.SharePrivate {
			t.Fatalf("on=%t: the private entry share = %s", on, got.Share)
		}
		cur, _ := db.GetMemoryEntry(ctx, a, here.ID, memstore.AudiencePage)
		if _, err := db.SetMemoryShare(ctx, a, here.ID, memstore.ShareShareable, cur.Version, "dev-a"); err == nil {
			t.Fatalf("on=%t: shareable for a workspace a no longer reaches", on)
		}
		if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.SharedMemoryEntries(ctx, a, ws, memstore.SharedQuery{}); len(got) != 0 {
			t.Fatalf("on=%t: rejoining shared %d entries again", on, len(got))
		}
	}
}

func TestMemorySharedFilter(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	put := func(slug string, in domain.WorkspaceID, share bool) memstore.Entry {
		w := personWrite(memstore.KindLesson, slug, slug)
		w.WorkspaceID = in
		e := mustPut(t, db, a, w)
		if share {
			var err error
			if e, err = db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "d"); err != nil {
				t.Fatal(err)
			}
		}
		return e
	}
	shared := put("shared", ws, true)
	put("mine", ws, false)
	put("all", "", false)
	retired := put("retired", ws, true)
	if _, err := db.ReviewMemoryEntry(ctx, a, retired.ID, "retire", retired.Version, "d"); err != nil {
		t.Fatal(err)
	}
	got, err := db.SharedMemoryEntries(ctx, a, ws, memstore.SharedQuery{})
	if err != nil || len(got) != 1 || got[0].ID != shared.ID {
		t.Fatalf("shared = %+v, %v; want only %s", got, err, shared.ID)
	}
	for _, w := range []memstore.Write{
		{Kind: memstore.KindLesson, Slug: "touched", Body: "x", WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelOwn, WorkspaceID: ws, TouchedPrivate: true},
		{Kind: memstore.KindLesson, Slug: "person-only", Body: "x", WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceQuestion, Trust: memstore.LevelPerson, WorkspaceID: ws, PersonOnly: true},
	} {
		e := mustPut(t, db, a, w)
		if _, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "d"); err == nil {
			t.Fatalf("%s was made shareable", e.Slug)
		}
	}
}

func TestMemoryMergeMembers(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	aID, bID := memoryMembers(t, db)
	mustPut(t, db, aID, personWrite(memstore.KindLesson, "flaky-ci", "a's words"))
	be := mustPut(t, db, bID, personWrite(memstore.KindLesson, "flaky-ci", "b's words"))
	bq := mustPut(t, db, bID, memstore.Write{Kind: memstore.KindLesson, Slug: "flaky-ci", Body: "b's quarantined",
		WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelOutside})
	mustPut(t, db, aID, memstore.Write{Kind: memstore.KindLesson, Slug: "flaky-ci", Body: "a's quarantined",
		WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelOutside})
	a, _ := db.GetMember(ctx, aID)
	b, _ := db.GetMember(ctx, bID)
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = mergeRows(ctx, tx, *a, *b, a.Role, false, time.Now()); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{be.ID, bq.ID} {
		got, err := db.GetMemoryEntry(ctx, aID, id, memstore.AudiencePage)
		if err != nil || got.Slug != "flaky-ci-"+id[len(id)-6:] {
			t.Fatalf("b's %s after the merge = %+v, %v; want a's, renamed", id, got, err)
		}
		if v, err := db.MemoryVersions(ctx, aID, id); err != nil || len(v) != 1 {
			t.Fatalf("b's versions after the merge = %d, %v", len(v), err)
		}
	}
}

func TestMemoryDeleteMemberPurgesAll(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "the words to purge"))
	var tombstoned []string
	if err := db.DeleteMemberWithPreferences(ctx, a, "", func(ids []string) error { tombstoned = ids; return nil }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(tombstoned, ","), e.ID) || !strings.Contains(strings.Join(tombstoned, ","), p.ID) {
		t.Fatalf("tombstoned %v; want %s and %s", tombstoned, e.ID, p.ID)
	}
	for _, q := range []string{
		`SELECT count(*) FROM assistant_memory`, `SELECT count(*) FROM assistant_memory_versions`,
		`SELECT count(*) FROM assistant_memory_purges`, `SELECT count(*) FROM assistant_memory_fts WHERE assistant_memory_fts MATCH 'purge'`,
	} {
		var n int
		if err := db.db.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s = %d, %v", q, n, err)
		}
	}
}

// The Assistant's writes in the window are listed oldest first, so R-19
// can name when the oldest counted one leaves it; a person's do not count.
func TestAssistantWritesSinceListsOldestFirst(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	for _, slug := range []string{"first", "second"} {
		mustPut(t, db, a, memstore.Write{Kind: memstore.KindLesson, Slug: slug, Body: "x", WrittenBy: memstore.ByAssistant,
			ChangedBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelOwn})
		time.Sleep(2 * time.Millisecond)
	}
	mustPut(t, db, a, memstore.Write{Kind: memstore.KindLesson, Slug: "by-person", Body: "x", WrittenBy: memstore.ByPerson,
		ChangedBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson})
	w, err := db.AssistantWritesSince(ctx, a, time.Now().Add(-time.Hour))
	if err != nil || len(w) != 2 || !w[0].Before(w[1]) {
		t.Fatalf("writes = %v, %v; want two, oldest first", w, err)
	}
}
