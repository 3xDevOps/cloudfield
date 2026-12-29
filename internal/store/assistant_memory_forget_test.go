package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func noPurgeCommit([]memstore.PurgedEntry) error { return nil }

func TestMemoryVersionPerChange(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindLesson, "flaky-ci", "retry once")
	w.WorkspaceID = ws
	e := mustPut(t, db, a, w)
	steps := []struct {
		change string
		do     func(v int) error
	}{
		{memstore.ChangeEdit, func(v int) error {
			_, _, err := db.EditMemoryEntry(ctx, a, e.ID, v, memstore.Edit{Body: ptr("retry twice")})
			return err
		}},
		{memstore.ChangeShare, func(v int) error {
			_, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, v, "d")
			return err
		}},
		{memstore.ChangeUnshare, func(v int) error {
			_, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareMine, v, "d")
			return err
		}},
		{memstore.ChangeRetire, func(v int) error {
			_, err := db.ReviewMemoryEntry(ctx, a, e.ID, "retire", v, "d")
			return err
		}},
		{memstore.ChangeRestore, func(v int) error {
			_, err := db.UndoMemoryWrite(ctx, a, e.ID, v, "d")
			return err
		}},
	}
	for i, s := range steps {
		if err := s.do(i + 1); err != nil {
			t.Fatalf("%s: %v", s.change, err)
		}
		v, err := db.MemoryVersions(ctx, a, e.ID)
		if err != nil || len(v) != i+2 || v[0].Change != s.change || v[0].Version != i+2 {
			t.Fatalf("after %s versions = %+v, %v", s.change, v, err)
		}
	}
}

func TestMemoryExpiryByDate(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	w := personWrite(memstore.KindContext, "freeze", "the release freeze holds")
	w.UntilAt = time.Now().Add(-time.Minute)
	e := mustPut(t, db, a, w)
	if got, _ := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); got.State != memstore.StateRetired {
		t.Fatalf("before the sweep the entry reads %s, want retired", got.State)
	}
	if list, _, _ := db.ListMemoryEntries(ctx, a, memstore.List{Audience: memstore.AudienceStanding}); len(list) != 0 {
		t.Fatalf("MEMORY.md's index holds an expired entry: %+v", list)
	}
	if n, err := db.ExpireMemory(ctx, time.Now()); err != nil || n != 1 {
		t.Fatalf("ExpireMemory = %d, %v", n, err)
	}
	v, _ := db.MemoryVersions(ctx, a, e.ID)
	if v[0].Change != memstore.ChangeExpire || v[0].State != memstore.StateRetired || v[0].ChangedBy != memstore.ByServer {
		t.Fatalf("the expiry version = %+v", v[0])
	}
	if n, _ := db.ExpireMemory(ctx, time.Now()); n != 0 {
		t.Fatalf("a second sweep retired %d", n)
	}
}

func TestMemoryExpiryByEvent(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	ended := mustCreateRun(t, db, ws, a, domain.RunCompleted)
	running := mustCreateRun(t, db, ws, a, domain.RunRunning)
	put := func(slug, event string) memstore.Entry {
		ev, err := memstore.ParseUntilEvent(event)
		if err != nil {
			t.Fatal(err)
		}
		w := personWrite(memstore.KindContext, slug, slug)
		w.UntilEvent = &ev
		return mustPut(t, db, a, w)
	}
	gone := put("ended", "session_ended:"+string(ended.ID))
	stays := put("running", "session_ended:"+string(running.ID))
	notMerged := put("not-merged", "session_merged:"+string(ended.ID))
	if n, err := db.ExpireMemory(ctx, time.Now()); err != nil || n != 1 {
		t.Fatalf("ExpireMemory = %d, %v", n, err)
	}
	for e, want := range map[string]memstore.State{gone.ID: memstore.StateRetired, stays.ID: memstore.StateActive, notMerged.ID: memstore.StateActive} {
		if got, _ := db.GetMemoryEntry(ctx, a, e, memstore.AudiencePage); got.State != want {
			t.Errorf("%s = %s, want %s", e, got.State, want)
		}
	}
	if _, err := memstore.ParseUntilEvent("pr_merged:1"); !errors.Is(err, memstore.ErrUntilEvent) {
		t.Fatalf("an unknown event: %v", err)
	}
}

func TestMemoryVersionRetention(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "old", "one"))
	if _, _, err := db.EditMemoryEntry(ctx, a, e.ID, 1, memstore.Edit{Body: ptr("two")}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(-2, 0, 0).UnixMilli()
	if _, err := db.db.Exec(`UPDATE assistant_memory_versions SET created_at = ?`, old); err != nil {
		t.Fatal(err)
	}
	if n, err := db.PruneMemoryVersions(ctx, time.Now()); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v; want the one old non-current version", n, err)
	}
	if v, _ := db.MemoryVersions(ctx, a, e.ID); len(v) != 1 || v[0].Version != 2 {
		t.Fatalf("versions kept = %+v; want the current one", v)
	}
}

func TestMemoryForgetPurgesAll(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	first := mustPut(t, db, a, personWrite(memstore.KindProcedure, "release", "tag, then promote"))
	_, second, err := db.SupersedeMemoryEntry(ctx, a, first.ID, personWrite(memstore.KindProcedure, "release", "tag, wait for CI, promote"))
	if err != nil {
		t.Fatal(err)
	}
	var hooked []string
	db.RegisterMemoryPurgeHook(func(_ context.Context, _ *sql.Tx, _ domain.MemberID, purged []memstore.PurgedEntry) error {
		for _, p := range purged {
			hooked = append(hooked, p.EntryID)
		}
		return nil
	})
	purged, _, err := db.ForgetMemoryEntry(ctx, a, second.ID, second.Version, memstore.PurgeForget, "dev-a", noPurgeCommit)
	if err != nil || len(purged) != 2 || len(hooked) != 2 {
		t.Fatalf("purged %+v (hooks saw %v), %v; want the whole lineage", purged, hooked, err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM assistant_memory`, `SELECT count(*) FROM assistant_memory_versions`,
		`SELECT count(*) FROM assistant_memory_fts WHERE assistant_memory_fts MATCH 'promote'`,
	} {
		var n int
		if err = db.db.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s = %d, %v", q, n, err)
		}
	}
	var withText int
	if err = db.db.QueryRow(`SELECT count(*) FROM assistant_memory_purges WHERE kind = 'procedure' AND why = 'forget' AND device = 'dev-a'`).Scan(&withText); err != nil || withText != 2 {
		t.Fatalf("purge rows = %d, %v", withText, err)
	}
}

func TestMemoryForgetTombstoneFirst(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	failed := errors.New("tombstone sync failed")
	if _, _, err := db.ForgetMemoryEntry(ctx, a, e.ID, e.Version, memstore.PurgeForget, "d", func([]memstore.PurgedEntry) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("forget with a failed tombstone: %v", err)
	}
	if got, err := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); err != nil || got.Body != e.Body {
		t.Fatalf("a failed tombstone forgot the entry: %+v, %v", got, err)
	}
}

func TestMemoryForgetStale(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	var stale *memstore.StaleError
	if _, _, err := db.ForgetMemoryEntry(ctx, a, e.ID, e.Version+1, memstore.PurgeForget, "d", noPurgeCommit); !errors.As(err, &stale) {
		t.Fatalf("a stale forget: %v", err)
	}
	if _, err := db.MemoryForgetPreview(ctx, a, e.ID, e.Version+1); !errors.As(err, &stale) {
		t.Fatalf("a stale preview: %v", err)
	}
	if _, err := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); err != nil {
		t.Fatalf("a stale forget forgot: %v", err)
	}
}

func TestMemoryForgetIsolation(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := memoryMembers(t, db)
	be := mustPut(t, db, b, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	w := personWrite(memstore.KindLesson, "soon", "b's dated entry")
	w.UntilAt = time.Now().Add(time.Hour)
	bd := mustPut(t, db, b, w)
	if _, err := db.MemoryForgetPreview(ctx, a, be.ID, be.Version); !isNotFound(err) {
		t.Fatalf("a previews b's forget: %v", err)
	}
	if _, _, err := db.ForgetMemoryEntry(ctx, a, be.ID, be.Version, memstore.PurgeForget, "d", noPurgeCommit); !isNotFound(err) {
		t.Fatalf("a forgets b's entry: %v", err)
	}
	ae := mustPut(t, db, a, personWrite(memstore.KindLesson, "mine", "a's"))
	if _, _, err := db.ForgetMemoryEntry(ctx, a, ae.ID, ae.Version, memstore.PurgeForget, "d", noPurgeCommit); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.ExpireMemory(ctx, time.Now()); n != 0 {
		t.Fatalf("a's sweep retired %d of b's", n)
	}
	for _, id := range []string{be.ID, bd.ID} {
		if got, err := db.GetMemoryEntry(ctx, b, id, memstore.AudiencePage); err != nil || got.State != memstore.StateActive {
			t.Fatalf("b's %s = %+v, %v", id, got, err)
		}
	}
	var n int
	if err := db.db.QueryRow(`SELECT count(*) FROM assistant_memory_purges WHERE member_id = ?`, b).Scan(&n); err != nil || n != 0 {
		t.Fatalf("b has %d purge rows", n)
	}
}
