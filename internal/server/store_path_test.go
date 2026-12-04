package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestStorePathReadsEitherDatabaseName(t *testing.T) {
	file := func(t *testing.T, path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(t *testing.T, target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
	}{
		{"neither", func(*testing.T, string) {}, "aether.db"},
		{"aether.db", func(t *testing.T, dir string) { file(t, filepath.Join(dir, "aether.db")) }, "aether.db"},
		{"cloudfield.db", func(t *testing.T, dir string) { file(t, filepath.Join(dir, "cloudfield.db")) }, "cloudfield.db"},
		{"moved", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "cloudfield.db"))
			link(t, "cloudfield.db", filepath.Join(dir, "aether.db"))
		}, "cloudfield.db"},
		{"self-link at the new name", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "aether.db"))
			link(t, "cloudfield.db", filepath.Join(dir, "cloudfield.db"))
		}, "aether.db"},
		{"dangling new name", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "aether.db"))
			link(t, "elsewhere.db", filepath.Join(dir, "cloudfield.db"))
		}, "aether.db"},
		{"directory at the new name", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "aether.db"))
			if err := os.Mkdir(filepath.Join(dir, "cloudfield.db"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "aether.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			if got, want := StorePath(dir), filepath.Join(dir, tc.want); got != want {
				t.Fatalf("StorePath = %s, want %s", got, want)
			}
		})
	}
}

// A database opened through the aether.db link writes its log beside the
// real file, and the other name reads every row before a checkpoint.
func TestStoreOpenedThroughTheOldNameWritesBesideTheRealFile(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "cloudfield.db")
	db, err := store.Open(real)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("cloudfield.db", filepath.Join(dir, "aether.db")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(real + "-wal"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	db, err = store.Open(StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.CreateWorkspace(t.Context(), &domain.Workspace{Name: "demo", BaseBranch: domain.DefaultBaseBranch}); err != nil {
		t.Fatal(err)
	}
	if info, serr := os.Stat(real + "-wal"); serr != nil || info.Size() == 0 {
		t.Fatalf("cloudfield.db-wal: %v, want the uncheckpointed write", serr)
	}
	if _, err = os.Lstat(filepath.Join(dir, "aether.db-wal")); !os.IsNotExist(err) {
		t.Fatalf("aether.db-wal: %v, want none", err)
	}
	other, err := store.OpenReadOnly(real)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	ws, err := other.ListWorkspaces(t.Context())
	if err != nil || len(ws) != 1 || ws[0].Name != "demo" {
		t.Fatalf("cloudfield.db lists %v, %v; want the workspace written through aether.db", ws, err)
	}
}
