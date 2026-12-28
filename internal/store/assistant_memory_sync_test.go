package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func memoryRowCount(t *testing.T, db *DB) int {
	t.Helper()
	var n int
	if err := db.db.QueryRow(`SELECT (SELECT count(*) FROM assistant_memory) + (SELECT count(*) FROM assistant_memory_versions)
		+ (SELECT count(*) FROM assistant_memory_purges)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func listPrefs(t *testing.T, db *DB, member domain.MemberID) []Preference {
	t.Helper()
	list, err := db.ListPreferences(context.Background(), member)
	if err != nil {
		t.Fatal(err)
	}
	for i := range list {
		list[i].UpdatedAt, list[i].LastUsedAt = list[i].UpdatedAt.Truncate(0), list[i].LastUsedAt.Truncate(0)
	}
	return list
}

func setText(text string) func(*Preference) error {
	return func(p *Preference) error { p.Text = text; return nil }
}

func TestMemorySwitchOffKeepsPreferences(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	q := addPreference(t, db, a, "Ask before migrations")
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, setText("Prefer short tables"), noCommit); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeletePreference(ctx, a, q.ID, func(Preference) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if n := memoryRowCount(t, db); n != 0 {
		t.Fatalf("with the switch off M's tables hold %d rows", n)
	}
	if got := listPrefs(t, db, a); len(got) != 1 || got[0].Text != "Prefer short tables" {
		t.Fatalf("preferences = %+v", got)
	}
}

func TestPreferencesSyncIsIdempotent(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage)
	if err != nil || e.Kind != memstore.KindRule || e.Slug != "preference-"+p.ID[len("pref-"):] || e.Body != p.Text ||
		e.WrittenBy != memstore.ByPerson || e.Trust != memstore.LevelPerson || !e.SaidAt.Equal(p.CreatedAt) || !e.EraseOnEdit || e.PrefOrigin != p.ID {
		t.Fatalf("synced entry = %+v, %v", e, err)
	}
	before := memoryRowCount(t, db)
	if err = db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if after := memoryRowCount(t, db); after != before {
		t.Fatalf("a second sync changed M's rows: %d to %d", before, after)
	}
}

func TestPreferencesSyncLeavesMemoryOwnRows(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	own := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetMemoryEntry(ctx, a, own.ID, memstore.AudiencePage)
	if err != nil || !reflect.DeepEqual(got, own) {
		t.Fatalf("M's own entry after the sync = %+v, %v; want %+v", got, err, own)
	}
}

func TestPreferencesEditWhileOffSyncsOnceAtSwitchOn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	if err := db.SetMemoryHistory(ctx, a); err != nil {
		t.Fatal(err)
	}
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	db.SetAssistantMemory(false)
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, setText("Prefer short tables"), noCommit); err != nil {
		t.Fatal(err)
	}
	if e, _ := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage); e.Body != "Prefer table output" {
		t.Fatalf("an edit while off wrote a versioned entry: %q", e.Body)
	}
	db.SetAssistantMemory(true)
	for range 2 {
		if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
			t.Fatal(err)
		}
	}
	v, err := db.MemoryVersions(ctx, a, p.ID)
	if err != nil || len(v) != 2 || v[0].Body != "Prefer short tables" {
		t.Fatalf("versions = %+v, %v; want the edit once", v, err)
	}
}

func TestMemoryEraseOnEditUntilHistoryOn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, setText("Prefer short tables"), noCommit); err != nil {
		t.Fatal(err)
	}
	v, _ := db.MemoryVersions(ctx, a, p.ID)
	if len(v) != 1 || v[0].Body != "Prefer short tables" {
		t.Fatalf("an erase_on_edit entry kept %+v", v)
	}
	var old int
	if err := db.db.QueryRow(`SELECT count(*) FROM assistant_memory_fts WHERE assistant_memory_fts MATCH 'output'`).Scan(&old); err != nil || old != 0 {
		t.Fatalf("the old words are still searchable: %d, %v", old, err)
	}
	if err := db.SetMemoryHistory(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, setText("Prefer wide tables"), noCommit); err != nil {
		t.Fatal(err)
	}
	if v, _ = db.MemoryVersions(ctx, a, p.ID); len(v) != 2 {
		t.Fatalf("with history on the entry kept %d versions, want 2", len(v))
	}
}

func TestPreferencesOffAfterOnShowSameRows(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	q := addPreference(t, db, a, "Ask before migrations")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, setText("Prefer short tables"), noCommit); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpdatePreference(ctx, a, q.ID, func(p *Preference) error { p.Enabled = false; return nil }, noCommit); err != nil {
		t.Fatal(err)
	}
	r := addPreference(t, db, a, "Use metric units")
	if e, err := db.GetMemoryEntry(ctx, a, r.ID, memstore.AudiencePage); err != nil || e.Body != r.Text {
		t.Fatalf("a preference added while on = %+v, %v", e, err)
	}
	if e, _ := db.GetMemoryEntry(ctx, a, q.ID, memstore.AudiencePage); e.State != memstore.StateRetired {
		t.Fatalf("a preference turned off while on = %s", e.State)
	}
	seen := listPrefs(t, db, a)
	db.SetAssistantMemory(false)
	if got := listPrefs(t, db, a); !reflect.DeepEqual(got, seen) || len(got) != 3 {
		t.Fatalf("off after on shows %+v, want %+v", got, seen)
	}
}

func TestPreferencesForgetWhileOnRemovesOldRow(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	var tombstoned []string
	if _, _, err := db.ForgetMemoryEntry(ctx, a, p.ID, 1, memstore.PurgeForget, "dev-a", func(purged []memstore.PurgedEntry) error {
		for _, e := range purged {
			tombstoned = append(tombstoned, e.EntryID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetPreference(ctx, a, p.ID); err == nil {
		t.Fatal("the member_preferences row survived Forget")
	}
	if !reflect.DeepEqual(tombstoned, []string{p.ID}) {
		t.Fatalf("tombstoned %v", tombstoned)
	}
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage); !isNotFound(err) {
		t.Fatalf("the sync brought a forgotten entry back: %v", err)
	}
}

func TestPreferenceForgetWhileOffPurgesMemoryCopy(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	p := addPreference(t, db, a, "Prefer table output")
	q := addPreference(t, db, a, "Ask before migrations")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	db.SetAssistantMemory(false)
	if _, err := db.DeletePreference(ctx, a, p.ID, func(Preference) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpdatePreference(ctx, a, q.ID, setText("Ask before schema changes"), noCommit); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"output", "migrations"} {
		var n int
		if err := db.db.QueryRow(`SELECT (SELECT count(*) FROM assistant_memory_fts WHERE assistant_memory_fts MATCH ?)
			+ (SELECT count(*) FROM assistant_memory WHERE body LIKE '%' || ? || '%')
			+ (SELECT count(*) FROM assistant_memory_versions WHERE body LIKE '%' || ? || '%')`, word, word, word).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%q is still in M's tables: %d, %v", word, n, err)
		}
	}
}

func TestSyncOrphanAssistantPreference(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	if _, err := db.db.Exec(`INSERT INTO member_preferences (id, member_id, workspace_id, text, enabled, source, source_ref, created_at, updated_at)
		VALUES ('pref-0000000001', ?1, 'ws-gone', 'Ask before migrations', 1, 'assistant', 'msg-7', 1, 1)`, a); err != nil {
		t.Fatal(err)
	}
	db.SetAssistantMemory(true)
	if err := db.SyncPreferencesIntoMemory(ctx, a); err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, a, "pref-0000000001", memstore.AudiencePage)
	if err != nil || e.SourceKind != memstore.SourceMessage || e.SourceRef != "msg-7" || e.WorkspaceID != "ws-gone" {
		t.Fatalf("synced = %+v, %v; want source message:msg-7 and the gone workspace kept", e, err)
	}
	if _, err = db.db.Exec(`INSERT INTO member_preferences (id, member_id, text, enabled, source, source_ref, created_at, updated_at)
		VALUES ('pref-0000000002', ?1, 'Prefer tables', 1, 'connector', '', 1, 1)`, a); err != nil {
		t.Fatal(err)
	}
	before := memoryRowCount(t, db)
	if err = db.SyncPreferencesIntoMemory(ctx, a); err == nil {
		t.Fatal("an unknown source synced")
	}
	if after := memoryRowCount(t, db); after != before {
		t.Fatalf("a failed sync wrote rows: %d to %d", before, after)
	}
}

func TestMemoryReplayAtStartPurgesEntries(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	if _, err := db.ApplyPreferenceTombstones(ctx, []string{e.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); !isNotFound(err) {
		t.Fatalf("a replayed tombstone left the entry: %v", err)
	}
}

func TestMemoryWakeWrites(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	wake := func(kind memstore.Kind, level memstore.Level) memstore.Write {
		return memstore.Write{Kind: kind, Slug: "from-wake", Body: "x", WrittenBy: memstore.ByAssistant,
			SourceKind: memstore.SourceWake, SourceRef: "wake-1", Trust: level}
	}
	for _, level := range []memstore.Level{memstore.LevelTeam, memstore.LevelOutside} {
		e, err := db.PutMemoryEntry(ctx, a, wake(memstore.KindLesson, level))
		if err != nil || e.State != memstore.StateQuarantined || e.Source() != "wake:wake-1" {
			t.Fatalf("a wake write at %s = %+v, %v; want quarantined with source wake", level, e, err)
		}
		if _, _, err = db.ForgetMemoryEntry(ctx, a, e.ID, e.Version, memstore.PurgeDrop, "d", func([]memstore.PurgedEntry) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.PutMemoryEntry(ctx, a, wake(memstore.KindPrivate, memstore.LevelOwn)); err == nil || err.Error() != "private notes are never read or written in a wake turn" {
		t.Fatalf("a wake write to private/: %v", err)
	}
}

func TestPreferenceScopeAndSuccessorRestart(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.SetMemoryHistory(ctx, a); err != nil {
		t.Fatal(err)
	}
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	db.SetAssistantMemory(false)
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, func(p *Preference) error { p.WorkspaceID = string(ws); return nil }, noCommit); err != nil {
		t.Fatal(err)
	}
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if e, _ := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage); e.WorkspaceID != ws {
		t.Fatalf("the scope set while off = %q, want %s", e.WorkspaceID, ws)
	}
	db.SetAssistantMemory(false)
	if _, _, err := db.UpdatePreference(ctx, a, p.ID, func(p *Preference) error { p.WorkspaceID = ""; return nil }, noCommit); err != nil {
		t.Fatal(err)
	}
	db.SetAssistantMemory(true)
	for range 2 {
		if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e, _ := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage); e.WorkspaceID != "" || e.Version != 3 {
		t.Fatalf("the scope cleared while off = %+v", e)
	}
}

func TestPreferenceSuccessorStaysCurrent(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	if err := db.SetMemoryHistory(ctx, a); err != nil {
		t.Fatal(err)
	}
	p := addPreference(t, db, a, "Prefer table output")
	db.SetAssistantMemory(true)
	if err := db.SyncAllPreferencesIntoMemory(ctx); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindRule, "prefer-tables", "Prefer short tables")
	_, next, err := db.SupersedeMemoryEntry(ctx, a, p.ID, w)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.UpdatePreference(ctx, a, p.ID, setText("Prefer short tables"), noCommit); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = db.SyncAllPreferencesIntoMemory(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if old, _ := db.GetMemoryEntry(ctx, a, p.ID, memstore.AudiencePage); old.State != memstore.StateSuperseded {
		t.Fatalf("the sync reactivated the predecessor: %s", old.State)
	}
	if cur, _ := db.GetMemoryEntry(ctx, a, next.ID, memstore.AudiencePage); cur.State != memstore.StateActive || cur.Version != 1 || cur.PrefOrigin != p.ID {
		t.Fatalf("the successor after the sync = %+v", cur)
	}
}

func TestMemoryHistorySetsKeepsHistory(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := memoryMembers(t, db)
	for _, m := range []domain.MemberID{a, b} {
		if _, err := db.AddMemberRule(ctx, judged(m, "prefer table output in every answer")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.db.Exec(`UPDATE member_rules SET keeps_history = 0`); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMemoryHistory(ctx, a); err != nil {
		t.Fatal(err)
	}
	keeps := func(m domain.MemberID) (n, all int) {
		t.Helper()
		if err := db.db.QueryRow(`SELECT coalesce(sum(keeps_history), 0), count(*) FROM member_rules WHERE member_id = ?`, m).Scan(&n, &all); err != nil {
			t.Fatal(err)
		}
		return n, all
	}
	if n, all := keeps(a); all == 0 || n != all {
		t.Fatalf("member a: %d of %d rules keep history, want all", n, all)
	}
	if n, all := keeps(b); all == 0 || n != 0 {
		t.Fatalf("member b: %d of %d rules keep history, want none", n, all)
	}
	for m, want := range map[domain.MemberID]bool{a: true, b: false} {
		st, err := db.AssistantSettings(ctx, m)
		if err != nil || st.MemoryHistory != want {
			t.Fatalf("settings of %s: memory history %t, %v; want %t", m, st.MemoryHistory, err, want)
		}
	}
}
