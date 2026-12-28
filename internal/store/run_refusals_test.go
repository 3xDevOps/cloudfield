package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestRunRefusalsBelongToOneConversation(t *testing.T) {
	db := openTestDB(t)
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning).ID
	want := func(conversation string, turns int, since time.Time) {
		t.Helper()
		if n, at, err := db.RunRefusals(t.Context(), run, conversation); err != nil || n != turns || !at.Equal(since) {
			t.Fatalf("refused turns of %q = %d since %v, %v; want %d since %v", conversation, n, at, err, turns, since)
		}
	}
	want("", 0, time.Time{})
	if err := db.SetRunRefusals(t.Context(), run, "one", 2, time.Time{}); err != nil {
		t.Fatal(err)
	}
	want("one", 2, time.Time{})
	since := time.Now().UTC()
	if err := db.SetRunRefusals(t.Context(), run, "one", 3, since); err != nil {
		t.Fatal(err)
	}
	want("one", 3, since)
	want("two", 0, time.Time{})
	if err := db.SetRunRefusals(t.Context(), run, "one", 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	want("one", 0, time.Time{})
	if err := db.SetRunRefusals(t.Context(), domain.RunID("run-none"), "one", 1, time.Time{}); err == nil {
		t.Fatal("a session that does not exist took refused turns")
	}
}

// v220 adds the refused turns: a session from before it has none.
func TestRunRefusalsMigrationFromV219(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 219)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at, harness_session_id)
			VALUES ('r1', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'merged', 'cloudfield/a', 'w', 1, 'one');`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if turns, since, err := db.RunRefusals(t.Context(), "r1", "one"); err != nil || turns != 0 || !since.IsZero() {
		t.Fatalf("refused turns of an earlier session = %d since %v, %v, want none", turns, since, err)
	}
}
