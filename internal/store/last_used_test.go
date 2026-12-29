package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v165 adds runs.last_used_at, empty on every session of an existing
// database, so the server can tell the open ones it must fill at its first
// start. SetRunsLastUsed writes a batch in one transaction and skips a
// session that is gone.
func TestLastUsedMigrationFromV164(t *testing.T) {
	t.Parallel()
	const previous = 164
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r-open', 'w1', 'm1', 'm1', 'a', 'claude', 'tui', 'running', 'b-open', 'w', 1),
			       ('r-ended', 'w1', 'm1', 'm1', 'b', 'claude', 'tui', 'merged', 'b-ended', 'w', 1);`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	lastUsed := func(id domain.RunID) *time.Time {
		t.Helper()
		r, getErr := db.GetRun(ctx, id)
		if getErr != nil {
			t.Fatalf("GetRun %s: %v", id, getErr)
		}
		return r.LastUsedAt
	}
	for _, id := range []domain.RunID{"r-open", "r-ended"} {
		if at := lastUsed(id); at != nil {
			t.Fatalf("session %s from before the column was last used at %s; want no time", id, at)
		}
	}

	used := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err = db.SetRunsLastUsed(ctx, map[domain.RunID]time.Time{"r-open": used, "r-missing": used}); err != nil {
		t.Fatalf("SetRunsLastUsed with a session that is gone: %v", err)
	}
	if at := lastUsed("r-open"); at == nil || !at.Equal(used) {
		t.Fatalf("r-open was last used at %v; want %s", at, used)
	}
	if at := lastUsed("r-ended"); at != nil {
		t.Fatalf("r-ended was last used at %s; want no time, as nothing wrote it", at)
	}
	if err = db.SetRunsLastUsed(ctx, map[domain.RunID]time.Time{"r-open": used.Add(time.Hour), "r-ended": {}}); err == nil {
		t.Fatal("SetRunsLastUsed with a time it cannot store = nil; want an error")
	}
	if at := lastUsed("r-open"); at == nil || !at.Equal(used) {
		t.Fatalf("after a refused batch r-open was last used at %v; want %s, as before", at, used)
	}
	if err = db.SetRunsLastUsed(ctx, nil); err != nil {
		t.Fatalf("SetRunsLastUsed with nothing to write: %v", err)
	}
}
