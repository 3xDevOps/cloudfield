package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// snapshotDB copies db to a new file, as a backup taken now.
func snapshotDB(t *testing.T, db *DB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.db")
	if _, err := db.db.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func openDBAt(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("Close: %v", cerr)
		}
	})
	return db
}

// wordsLeft counts rows of M's tables and search index that hold word.
func wordsLeft(t *testing.T, db *DB, word string) int {
	t.Helper()
	var n int
	if err := db.db.QueryRow(`SELECT (SELECT count(*) FROM assistant_memory_fts WHERE assistant_memory_fts MATCH ?1)
		+ (SELECT count(*) FROM assistant_memory WHERE body LIKE '%' || ?1 || '%')
		+ (SELECT count(*) FROM assistant_memory_versions WHERE body LIKE '%' || ?1 || '%')`, word).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func forgetIDs(t *testing.T, db *DB, member domain.MemberID, e memstore.Entry) []string {
	t.Helper()
	var ids []string
	if _, _, err := db.ForgetMemoryEntry(context.Background(), member, e.ID, e.Version, memstore.PurgeForget, "dev-a", func(purged []memstore.PurgedEntry) error {
		for _, p := range purged {
			ids = append(ids, p.EntryID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	return ids
}

func putRuleEntry(t *testing.T, db *DB, member domain.MemberID, ruleID, supersedes, words string) memstore.Entry {
	t.Helper()
	ctx := context.Background()
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	e, err := putRuleEntryTx(ctx, tx, member, ruleID, supersedes, personWrite(memstore.KindRule, "ask-before-migrations", words))
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestMemoryUndoRefusedAfter24Hours(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	if _, _, err := db.EditMemoryEntry(ctx, a, e.ID, 1, memstore.Edit{Body: ptr("retry twice")}); err != nil {
		t.Fatal(err)
	}
	var undo *memstore.UndoError
	if _, err := db.UndoMemoryWrite(ctx, a, e.ID, 1, "dev-a"); !errors.As(err, &undo) || !errors.Is(err, ErrConflict) {
		t.Fatalf("undo of a change made before a later one: %v", err)
	}
	old := time.Now().Add(-memstore.UndoWindow - time.Minute).UnixMilli()
	if _, err := db.db.Exec(`UPDATE assistant_memory_versions SET created_at = ? WHERE entry_id = ? AND version = 2`, old, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UndoMemoryWrite(ctx, a, e.ID, 2, "dev-a"); !errors.As(err, &undo) || undo.Path != "lessons/flaky-ci.md" {
		t.Fatalf("undo after 24 hours: %v", err)
	}
	if got, _ := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); got.Version != 2 || got.Body != "retry twice" {
		t.Fatalf("a refused undo changed the entry: %+v", got)
	}
}

func TestMemoryUndoNeverPurges(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	created := mustPut(t, db, a, personWrite(memstore.KindLesson, "created", "a created lesson"))
	edited := mustPut(t, db, a, personWrite(memstore.KindLesson, "edited", "an edited lesson"))
	if _, _, err := db.EditMemoryEntry(ctx, a, edited.ID, 1, memstore.Edit{Body: ptr("an edited lesson, twice")}); err != nil {
		t.Fatal(err)
	}
	retired := mustPut(t, db, a, personWrite(memstore.KindLesson, "retired", "a retired lesson"))
	if _, err := db.ReviewMemoryEntry(ctx, a, retired.ID, "retire", 1, "dev-a"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id      string
		version int
		state   memstore.State
	}{{created.ID, 1, memstore.StateRetired}, {edited.ID, 2, memstore.StateActive}, {retired.ID, 2, memstore.StateActive}} {
		got, err := db.UndoMemoryWrite(ctx, a, c.id, c.version, "dev-a")
		if err != nil || got.State != c.state {
			t.Fatalf("undo %s = %+v, %v", c.id, got, err)
		}
		v, err := db.MemoryVersions(ctx, a, c.id)
		if err != nil || len(v) != c.version+1 {
			t.Fatalf("undo %s left %d versions, %v; want every version kept", c.id, len(v), err)
		}
		var n int
		if err = db.db.QueryRow(`SELECT count(*) FROM assistant_memory_fts f JOIN assistant_memory m ON m.rowid = f.rowid WHERE m.id = ?`, c.id).Scan(&n); err != nil || n != 1 {
			t.Fatalf("undo %s left %d search rows, %v", c.id, n, err)
		}
	}
	var purges int
	if err := db.db.QueryRow(`SELECT count(*) FROM assistant_memory_purges`).Scan(&purges); err != nil || purges != 0 {
		t.Fatalf("undo wrote %d purge rows, %v", purges, err)
	}
}

func TestMemorySupersedeServerOnly(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	w := memstore.Write{Kind: memstore.KindLesson, Slug: "flaky-ci", Body: "retry twice", WrittenBy: memstore.ByAssistant,
		SourceKind: memstore.SourceMessage, Trust: memstore.LevelOwn, ExpectedVersion: 1}
	got := mustPut(t, db, a, w)
	if got.ID != e.ID || got.Version != 2 || got.Supersedes != "" || got.SupersededBy != "" {
		t.Fatalf("a tool write to an existing path = %+v; want a new version of the same entry", got)
	}
}

// TestMemoryForgetWholeChainEveryKind holds that a Forget from any entry
// of a chain, for every kind, removes every entry of it with their
// versions and search rows.
func TestMemoryForgetWholeChainEveryKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, kind := range []memstore.Kind{memstore.KindLesson, memstore.KindProcedure, memstore.KindContext,
		memstore.KindPromise, memstore.KindPrivate, memstore.KindDecision} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			db := openTestDB(t)
			a, b := memoryMembers(t, db)
			write := func(body string) memstore.Write {
				w := personWrite(kind, "chain", body)
				if kind == memstore.KindDecision {
					w.WrittenBy, w.Trust, w.SourceKind = memstore.ByServer, memstore.LevelServer, memstore.SourceSession
				}
				return w
			}
			first := mustPut(t, db, a, write("alphaword first"))
			if _, err := db.PutMemoryEntry(ctx, a, func() memstore.Write { w := write("alphaword first, again"); w.ExpectedVersion = 1; return w }()); err != nil {
				t.Fatal(err)
			}
			_, second, err := db.SupersedeMemoryEntry(ctx, a, first.ID, write("betaword second"))
			if err != nil {
				t.Fatal(err)
			}
			_, third, err := db.SupersedeMemoryEntry(ctx, a, second.ID, write("gammaword third"))
			if err != nil {
				t.Fatal(err)
			}
			other := mustPut(t, db, b, write("alphaword of b"))
			first, _ = db.GetMemoryEntry(ctx, a, first.ID, memstore.AudiencePage)
			ids := forgetIDs(t, db, a, first)
			want := []string{first.ID, second.ID, third.ID}
			slices.Sort(want)
			if !slices.Equal(ids, want) {
				t.Fatalf("tombstoned %v; want the whole chain %v", ids, want)
			}
			for _, word := range []string{"betaword", "gammaword"} {
				if n := wordsLeft(t, db, word); n != 0 {
					t.Fatalf("%q is left in %d rows", word, n)
				}
			}
			if n := wordsLeft(t, db, "alphaword"); n != 3 {
				t.Fatalf("alphaword rows = %d; want only b's entry, its version and its search row", n)
			}
			if _, err = db.GetMemoryEntry(ctx, b, other.ID, memstore.AudiencePage); err != nil {
				t.Fatalf("b's entry: %v", err)
			}
		})
	}
}

func TestMemoryForgetReplayAfterRestore(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry the deltaword job once"))
	backup := snapshotDB(t, db)
	ids := forgetIDs(t, db, a, e)
	restored := openDBAt(t, backup)
	if n := wordsLeft(t, restored, "deltaword"); n == 0 {
		t.Fatal("the backup holds no copy to replay over")
	}
	if _, err := restored.ApplyPreferenceTombstones(ctx, ids, nil); err != nil {
		t.Fatal(err)
	}
	if n := wordsLeft(t, restored, "deltaword"); n != 0 {
		t.Fatalf("after replay %d rows hold the words", n)
	}
	var why string
	if err := restored.db.QueryRow(`SELECT why FROM assistant_memory_purges WHERE entry_id = ?`, e.ID).Scan(&why); err != nil || why != memstore.PurgeReplay {
		t.Fatalf("replay purge row = %q, %v", why, err)
	}
}

// TestForgetEditedRuleRestore holds the memory half of a Forget of a rule
// edited twice: every entry of its chain is purged and tombstoned, the
// purge hooks see every rule id of the chain in the Forget and in the
// replay, and a restored earlier copy brings no words back.
func TestForgetEditedRuleRestore(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	first := putRuleEntry(t, db, a, "rul-1", "", "ask me before epsilonword migrations")
	second := putRuleEntry(t, db, a, "rul-2", first.ID, "ask me before zetaword migrations")
	putRuleEntry(t, db, a, "rul-3", second.ID, "ask me before etaword migrations")
	third := putRuleEntry(t, db, a, "rul-3", "", "ask me before etaword schema migrations")
	if third.Version != 2 || third.Supersedes != second.ID {
		t.Fatalf("the edited rule's entry = %+v", third)
	}
	if old, _ := db.GetMemoryEntry(ctx, a, first.ID, memstore.AudiencePage); old.State != memstore.StateSuperseded || old.SupersededBy != second.ID {
		t.Fatalf("the first wording = %+v; want superseded by the second", old)
	}
	backup := snapshotDB(t, db)
	held := func(db *DB) *[]string {
		var rules []string
		db.RegisterMemoryPurgeHook(func(_ context.Context, _ *sql.Tx, _ domain.MemberID, purged []memstore.PurgedEntry) error {
			for _, p := range purged {
				rules = append(rules, p.RuleID)
			}
			slices.Sort(rules)
			return nil
		})
		return &rules
	}
	seen := held(db)
	ids := forgetIDs(t, db, a, third)
	if len(ids) != 3 || !slices.Equal(*seen, []string{"rul-1", "rul-2", "rul-3"}) {
		t.Fatalf("tombstoned %v, hooks saw rules %v; want the whole chain", ids, *seen)
	}
	restored := openDBAt(t, backup)
	replayed := held(restored)
	if _, err := restored.ApplyPreferenceTombstones(ctx, ids, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*replayed, []string{"rul-1", "rul-2", "rul-3"}) {
		t.Fatalf("the replay's hooks saw rules %v", *replayed)
	}
	for _, d := range []*DB{db, restored} {
		for _, word := range []string{"epsilonword", "zetaword", "etaword"} {
			if n := wordsLeft(t, d, word); n != 0 {
				t.Fatalf("%q is left in %d rows", word, n)
			}
		}
	}
}

func TestMemoryPurgeHookFailureForgetsNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := putRuleEntry(t, db, a, "rul-1", "", "ask me before migrations")
	refused := errors.New("the restriction could not be kept")
	db.RegisterMemoryPurgeHook(func(context.Context, *sql.Tx, domain.MemberID, []memstore.PurgedEntry) error { return refused })
	committed := false
	if _, _, err := db.ForgetMemoryEntry(ctx, a, e.ID, e.Version, memstore.PurgeForget, "dev-a", func([]memstore.PurgedEntry) error {
		committed = true
		return nil
	}); !errors.Is(err, refused) || committed {
		t.Fatalf("forget with a failing hook = %v, tombstoned %t", err, committed)
	}
	if got, err := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); err != nil || got.Body != e.Body {
		t.Fatalf("a failed hook forgot the entry: %+v, %v", got, err)
	}
}

func TestMemoryForgetPreviewNamesKeptRestriction(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	first := putRuleEntry(t, db, a, "rul-1", "", "ask me before migrations")
	cur := putRuleEntry(t, db, a, "rul-2", first.ID, "ask me before schema migrations")
	lesson := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	var asked []string
	db.RegisterMemoryHoldCheck(func(_ context.Context, _ *sql.Tx, _ domain.MemberID, ruleIDs []string) (bool, error) {
		asked = append(asked, ruleIDs...)
		return slices.Contains(ruleIDs, "rul-2"), nil
	})
	p, err := db.MemoryForgetPreview(ctx, a, cur.ID, cur.Version)
	if err != nil || !p.KeepsRestriction || p.EarlierWordings != 1 {
		t.Fatalf("preview of the rule = %+v, %v", p, err)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"rul-1", "rul-2"}) {
		t.Fatalf("the check saw rules %v; want the chain's", asked)
	}
	if p, err = db.MemoryForgetPreview(ctx, a, lesson.ID, lesson.Version); err != nil || p.KeepsRestriction {
		t.Fatalf("preview of a lesson = %+v, %v", p, err)
	}
}
