package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A workspace from before the migration, and one made after it, name their
// sessions' branches under the default prefix until an admin sets one; a
// prefix set to "" stays "", apart from never set.
func TestBranchPrefixMigration(t *testing.T) {
	t.Parallel()
	const previous = 163
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
		VALUES ('w1', 'proj', 1, '{}', 'main', '', '')`); err != nil {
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
	ctx := t.Context()
	fresh := &domain.Workspace{Name: "fresh"}
	if err = db.CreateWorkspace(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	prefix := func(id domain.WorkspaceID) string {
		t.Helper()
		ws, getErr := db.GetWorkspace(ctx, id)
		if getErr != nil {
			t.Fatal(getErr)
		}
		return ws.BranchPrefix
	}
	for _, id := range []domain.WorkspaceID{"w1", fresh.ID} {
		if got := prefix(id); got != domain.DefaultBranchPrefix {
			t.Fatalf("prefix of %s never set = %q, want %q", id, got, domain.DefaultBranchPrefix)
		}
	}
	for _, set := range []string{"Team/", ""} {
		if err = db.SetWorkspaceBranchPrefix(ctx, "w1", set); err != nil {
			t.Fatal(err)
		}
		if got := prefix("w1"); got != set {
			t.Fatalf("prefix after setting %q = %q", set, got)
		}
	}
	var stored *string
	if err = db.db.QueryRow(`SELECT branch_prefix FROM workspaces WHERE id = ?`, fresh.ID).Scan(&stored); err != nil || stored != nil {
		t.Fatalf("a prefix never set is stored as %v, %v; want NULL", stored, err)
	}
	if prefix(fresh.ID) != domain.DefaultBranchPrefix {
		t.Fatal("setting one workspace's prefix changed another's")
	}
	if err = db.SetWorkspaceBranchPrefix(ctx, "no-such", "x/"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetWorkspaceBranchPrefix of a missing workspace = %v, want ErrNotFound", err)
	}
}
