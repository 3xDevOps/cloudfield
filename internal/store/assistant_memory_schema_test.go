package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func assistantMemoryMigration(t *testing.T) int {
	t.Helper()
	for i, m := range migrations {
		if strings.Contains(m, "CREATE TABLE assistant_memory (") {
			return i + 1
		}
	}
	t.Fatal("no migration creates assistant_memory")
	return 0
}

func TestMemoryMigrationLeavesPreferences(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, assistantMemoryMigration(t)-1)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('member-a', 'Member A', ?, '#e6194b', 'admin', 1);
		INSERT INTO member_preferences (id, member_id, workspace_id, text, enabled, source, source_ref, created_at, updated_at)
			VALUES ('pref-0000000001', 'member-a', NULL, 'Prefer table output', 1, 'settings', '', 1, 2),
			       ('pref-0000000002', 'member-a', 'ws-shop', 'Ask before migrations', 0, 'assistant', 'msg-1', 3, 4);
	`, testKey(t, "member-a")); err != nil {
		_ = raw.Close()
		t.Fatalf("seed preferences: %v", err)
	}
	before := dumpPreferences(t, raw.QueryContext)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if after := dumpPreferences(t, db.db.QueryContext); after != before {
		t.Fatalf("member_preferences after the migration:\n%s\nwant\n%s", after, before)
	}
	for _, table := range []string{"assistant_memory", "assistant_memory_versions", "assistant_memory_fts", "assistant_memory_purges"} {
		var n int
		if err := db.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s holds %d rows (%v), want none", table, n, err)
		}
	}
}

func dumpPreferences[R interface {
	Next() bool
	Scan(...any) error
	Close() error
}](t *testing.T, query func(ctx context.Context, q string, args ...any) (R, error)) string {
	t.Helper()
	rows, err := query(context.Background(), `SELECT id, member_id, COALESCE(workspace_id, '-'), text, enabled, source, source_ref, created_at, updated_at FROM member_preferences ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var b strings.Builder
	for rows.Next() {
		var id, member, ws, text, source, ref string
		var enabled bool
		var created, updated int64
		if err := rows.Scan(&id, &member, &ws, &text, &enabled, &source, &ref, &created, &updated); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s|%s|%s|%s|%t|%s|%s|%d|%d\n", id, member, ws, text, enabled, source, ref, created, updated)
	}
	return b.String()
}
