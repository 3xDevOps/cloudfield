package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestAssistantSessionLifecycle(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID

	put := func(session, exec string) {
		t.Helper()
		if err := db.PutAssistantSession(ctx, &AssistantSession{MemberID: ada, Agent: "claude", HarnessSessionID: session, ExecIdentity: exec}); err != nil {
			t.Fatal(err)
		}
	}
	get := func() *AssistantSession {
		t.Helper()
		row, err := db.GetAssistantSession(ctx, ada)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	put("s1", "exec-1")
	if err := db.ClearAssistantExec(ctx, ada, 0, "exec-other"); err != nil || get().ExecIdentity != "exec-1" {
		t.Fatalf("clearing another adapter's identity: %v, %+v", err, get())
	}
	if err := db.ClearAssistantExec(ctx, ada, 1, "exec-1"); err != nil || get().ExecIdentity != "exec-1" {
		t.Fatalf("clearing in another generation: %v, %+v", err, get())
	}
	if err := db.ClearAssistantExec(ctx, ada, 0, "exec-1"); err != nil || get().ExecIdentity != "" || get().HarnessSessionID != "s1" {
		t.Fatalf("clearing the recorded adapter: %v, %+v", err, get())
	}

	if err := db.AddAssistantPromptKey(ctx, ada, 0, "k"); err != nil {
		t.Fatal(err)
	}
	generation, err := db.ResetAssistantSession(ctx, ada)
	if err != nil || generation != 1 {
		t.Fatalf("reset = %d, %v, want generation 1", generation, err)
	}
	if row := get(); row.Agent != "" || row.HarnessSessionID != "" || row.Generation != 1 {
		t.Fatalf("row after reset = %+v", row)
	}
	if seen, err := db.HasAssistantPromptKey(ctx, ada, 0, "k"); err != nil || seen {
		t.Fatalf("key survived the reset: %v, %v", seen, err)
	}
	for i := range MaxAssistantPromptKeys + 5 {
		if err := db.AddAssistantPromptKey(ctx, ada, 1, string(rune('a'+i%26))+string(rune('a'+i/26))); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_prompt_keys WHERE member_id = ?`, ada).Scan(&n); err != nil || n != MaxAssistantPromptKeys {
		t.Fatalf("%d keys kept, %v, want %d", n, err, MaxAssistantPromptKeys)
	}
}

func TestAssistantSettings(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID

	if got, err := db.AssistantSettings(ctx, ada); err != nil || got != (AssistantSettings{ShareView: true, PreferencesEnabled: true}) {
		t.Fatalf("settings before any were set = %+v, %v, want only view sharing on", got, err)
	}
	want := AssistantSettings{AutoApprove: true, Approvals: 2, Snoozes: 1, SnoozedUntil: time.Unix(1_800_000_000, 0).UTC(), ShareView: true, RuleStreakKey: `{"method":"env.save"}`, RuleStreak: 2, ApprovalChosen: true, Off: true}
	if err := db.PutAssistantSettings(ctx, ada, want); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ResetAssistantSession(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if got, err := db.AssistantSettings(ctx, ada); err != nil || got != want {
		t.Fatalf("settings after a new conversation = %+v, %v, want %+v", got, err, want)
	}
	if off, err := db.AssistantOffMembers(ctx); err != nil || len(off) != 1 || off[0] != ada {
		t.Fatalf("members with the assistant off = %v, %v, want Ada", off, err)
	}
	want = AssistantSettings{NoSuggest: true}
	if err := db.PutAssistantSettings(ctx, ada, want); err != nil {
		t.Fatal(err)
	}
	if off, err := db.AssistantOffMembers(ctx); err != nil || len(off) != 0 {
		t.Fatalf("members with the assistant off after turning it on = %v, %v, want none", off, err)
	}
	if got, err := db.AssistantSettings(ctx, ada); err != nil || got != want {
		t.Fatalf("settings after an update = %+v, %v, want %+v", got, err, want)
	}
	if err := db.PutAssistantSettings(ctx, "mem-missing", want); !errors.Is(err, ErrNotFound) {
		t.Fatalf("setting an unknown member's settings = %v, want ErrNotFound", err)
	}
}

func TestAssistantRules(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada, bob := mustCreateMember(t, db).ID, mustCreateMember(t, db).ID
	key := AssistantRuleKey{Method: "run.launch", WorkspaceID: "ws-1", Agent: "claude", Mode: "acp", Permission: "default", NoFallback: true}

	r, err := db.AddAssistantRule(ctx, ada, key, "Always approve launches", "Launch claude")
	if err != nil || r.ID == "" || r.Key != key || r.Uses != 0 || !r.LastUsedAt.IsZero() || r.CreatedAt.IsZero() {
		t.Fatalf("added rule = %+v, %v", r, err)
	}
	again, err := db.AddAssistantRule(ctx, ada, key, "other wording", "other card")
	if err != nil || again.ID != r.ID || again.Wording != r.Wording {
		t.Fatalf("adding the same key again = %+v, %v, want the existing rule", again, err)
	}
	other := key
	other.Mode = "tui"
	if _, err = db.AddAssistantRule(ctx, ada, other, "w", "s"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.AddAssistantRule(ctx, bob, key, "w", "s"); err != nil {
		t.Fatal(err)
	}
	if err = db.UseAssistantRule(ctx, ada, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = db.UseAssistantRule(ctx, bob, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member using the rule = %v, want ErrNotFound", err)
	}
	rules, err := db.AssistantRules(ctx, ada)
	if err != nil || len(rules) != 2 || rules[0].ID != r.ID || rules[0].Uses != 1 || rules[0].LastUsedAt.IsZero() {
		t.Fatalf("rules = %+v, %v, want two with the first used once", rules, err)
	}
	if err = db.DeleteAssistantRule(ctx, bob, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member revoking the rule = %v, want ErrNotFound", err)
	}
	if err = db.DeleteAssistantRule(ctx, ada, r.ID); err != nil {
		t.Fatal(err)
	}
	if rules, _ = db.AssistantRules(ctx, ada); len(rules) != 1 || rules[0].Key != other {
		t.Fatalf("rules after the revoke = %+v", rules)
	}
	if _, err = db.AddAssistantRule(ctx, "mem-missing", key, "w", "s"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a rule for an unknown member = %v, want ErrNotFound", err)
	}
}

// A member who turned auto-approval on or answered the suggestion to chose
// how the assistant acts, so the migration records the choice; the others
// are asked once.
func TestApprovalChosenMigrationKeepsEarlierChoices(t *testing.T) {
	t.Parallel()
	const previous = 102
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('on', 'A', ?, '#e6194b', 'admin', 1), ('snoozed', 'B', ?, '#e6194b', 'admin', 1),
			       ('never', 'C', ?, '#e6194b', 'admin', 1), ('untouched', 'D', ?, '#e6194b', 'admin', 1);
		INSERT INTO assistant_settings (member_id, auto_approve, suggest_snoozes, suggest_off, updated_at)
			VALUES ('on', 1, 0, 0, 1), ('snoozed', 0, 1, 0, 1), ('never', 0, 0, 1, 1), ('untouched', 0, 0, 0, 1);
	`, testKey(t, "a"), testKey(t, "b"), testKey(t, "c"), testKey(t, "d")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	for member, want := range map[string]bool{"on": true, "snoozed": true, "never": true, "untouched": false} {
		st, err := db.AssistantSettings(context.Background(), domain.MemberID(member))
		if err != nil || st.ApprovalChosen != want {
			t.Errorf("%s: approval chosen = %v, %v; want %v", member, st.ApprovalChosen, err, want)
		}
	}
}

// markLog records, for each update of a conversation's outside-read mark,
// the synchronous level of the connection that wrote it.
func markLog(t *testing.T, db *DB) func() []int64 {
	t.Helper()
	ctx := t.Context()
	if _, err := db.db.ExecContext(ctx, `CREATE TABLE mark_log (sync INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER mark_logged AFTER UPDATE OF outside_read ON assistant_sessions
		BEGIN INSERT INTO mark_log SELECT synchronous FROM pragma_synchronous; END`); err != nil {
		t.Fatal(err)
	}
	return func() []int64 {
		t.Helper()
		rows, err := db.db.QueryContext(ctx, `SELECT sync FROM mark_log`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close() //nolint:errcheck // read-only
		var got []int64
		for rows.Next() {
			var s int64
			if err = rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		return got
	}
}

// TestOutsideReadMarkIsWrittenThroughToDisk: the mark commits at
// synchronous FULL, and the connection goes back to the pool at NORMAL.
func TestOutsideReadMarkIsWrittenThroughToDisk(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	ada := mustCreateMember(t, db).ID
	if err := db.PutAssistantSession(ctx, &AssistantSession{MemberID: ada, Agent: "claude", HarnessSessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	logged := markLog(t, db)
	if err := db.MarkAssistantOutsideRead(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if got := logged(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("synchronous levels of the mark's writes = %v, want [2] (FULL)", got)
	}
	wantPoolNormal(t, db)
}

// wantPoolNormal fails t unless every pooled connection of db commits at
// synchronous NORMAL. It holds every idle connection at once, so each one
// used before is among them.
func wantPoolNormal(t *testing.T, db *DB) {
	t.Helper()
	ctx := t.Context()
	conns := make([]*sql.Conn, 16)
	for i := range conns {
		c, err := db.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close() //nolint:errcheck // returns it to the pool
		conns[i] = c
		var level int64
		if err = c.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&level); err != nil || level != 1 {
			t.Fatalf("pooled connection %d synchronous = %d, %v; want 1 (NORMAL)", i, level, err)
		}
	}
}

// cancelledInStatements is a context the driver's statements see as
// cancelled, while taking a connection from the pool sees it live: a
// cancellation that lands once the connection is taken. SQLite applies
// PRAGMA synchronous when it prepares the statement, before the driver
// checks the context.
type cancelledInStatements struct{ context.Context }

var closedDone = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func inStatement() bool {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	for {
		f, more := frames.Next()
		if strings.HasPrefix(f.Function, "modernc.org/sqlite.(*stmt).") {
			return true
		}
		if !more {
			return false
		}
	}
}

func (c cancelledInStatements) Done() <-chan struct{} {
	if inStatement() {
		return closedDone
	}
	return c.Context.Done()
}

func (c cancelledInStatements) Err() error {
	if inStatement() {
		return context.Canceled
	}
	return c.Context.Err()
}

// TestACancelledMarkLeavesThePoolAtNormal: a mark whose context is
// cancelled once its connection is taken returns the error and leaves no
// pooled connection at synchronous FULL.
func TestACancelledMarkLeavesThePoolAtNormal(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ada := mustCreateMember(t, db).ID
	if err := db.MarkAssistantOutsideRead(cancelledInStatements{t.Context()}, ada); !errors.Is(err, context.Canceled) {
		t.Fatalf("mark with its context cancelled = %v, want %v", err, context.Canceled)
	}
	wantPoolNormal(t, db)
}

// TestASecondOutsideReadMarkWritesNothing: marking a conversation already
// marked changes no row.
func TestASecondOutsideReadMarkWritesNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	ada := mustCreateMember(t, db).ID
	if err := db.PutAssistantSession(ctx, &AssistantSession{MemberID: ada, Agent: "claude", HarnessSessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	logged := markLog(t, db)
	for range 2 {
		if err := db.MarkAssistantOutsideRead(ctx, ada); err != nil {
			t.Fatal(err)
		}
	}
	if got := logged(); len(got) != 1 {
		t.Fatalf("updates of the mark after two marks = %d, want 1", len(got))
	}
	if row, err := db.GetAssistantSession(ctx, ada); err != nil || !row.OutsideRead {
		t.Fatalf("session after two marks = %+v, %v; want marked", row, err)
	}
}
