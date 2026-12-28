package server

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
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
		{"neither", func(*testing.T, string) {}, "cloudfield.db"},
		{"cloudfield.db", func(t *testing.T, dir string) { file(t, filepath.Join(dir, "cloudfield.db")) }, "cloudfield.db"},
		{"cloudfield.db", func(t *testing.T, dir string) { file(t, filepath.Join(dir, "cloudfield.db")) }, "cloudfield.db"},
		{"moved", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "cloudfield.db"))
			link(t, "cloudfield.db", filepath.Join(dir, "cloudfield.db"))
		}, "cloudfield.db"},
		{"self-link at the new name", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "cloudfield.db"))
			link(t, "cloudfield.db", filepath.Join(dir, "cloudfield.db"))
		}, "cloudfield.db"},
		{"dangling new name", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "cloudfield.db"))
			link(t, "elsewhere.db", filepath.Join(dir, "cloudfield.db"))
		}, "cloudfield.db"},
		{"directory at the new name", func(t *testing.T, dir string) {
			file(t, filepath.Join(dir, "cloudfield.db"))
			if err := os.Mkdir(filepath.Join(dir, "cloudfield.db"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "cloudfield.db"},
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

// A process that opens the literal cloudfield.db link, writes and exits without
// closing or checkpointing leaves its log beside the real file, and the
// server opening cloudfield.db afterwards reads the row.
func TestStoreOpenedThroughTheOldNameWritesBesideTheRealFile(t *testing.T) {
	if dir := os.Getenv("STORE_PATH_TEST_CRASH_DIR"); dir != "" {
		db, err := store.Open(filepath.Join(dir, "cloudfield.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err = db.CreateWorkspace(t.Context(), &domain.Workspace{Name: "demo", BaseBranch: domain.DefaultBaseBranch}); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "cloudfield.db")
	db, err := storetest.Open(real)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("cloudfield.db", filepath.Join(dir, "cloudfield.db")); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "STORE_PATH_TEST_CRASH_DIR="+dir)
	if out, cerr := cmd.CombinedOutput(); cerr != nil {
		t.Fatalf("%v\n%s", cerr, out)
	}
	if info, serr := os.Stat(real + "-wal"); serr != nil || info.Size() == 0 {
		t.Fatalf("cloudfield.db-wal: %v, want the uncheckpointed write", serr)
	}
	if _, err = os.Lstat(filepath.Join(dir, "cloudfield.db-wal")); !os.IsNotExist(err) {
		t.Fatalf("cloudfield.db-wal: %v, want none", err)
	}
	if got := StorePath(dir); got != real {
		t.Fatalf("StorePath = %s, want %s", got, real)
	}
	db, err = store.Open(real)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ws, err := db.ListWorkspaces(t.Context())
	if err != nil || len(ws) != 1 || ws[0].Name != "demo" {
		t.Fatalf("cloudfield.db lists %v, %v; want the workspace written through cloudfield.db", ws, err)
	}
}

// A cloudfield.db link the server may not follow is the path it opens, so
// the open fails with the reason rather than making an empty cloudfield.db.
func TestStorePathNamesALinkItCannotFollow(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root follows every link")
	}
	dir := t.TempDir()
	volume := filepath.Join(dir, "volume")
	if err := os.Mkdir(volume, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volume, "cloudfield.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(data, "cloudfield.db")
	if err := os.Symlink(filepath.Join(volume, "cloudfield.db"), link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(volume, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(volume, 0o700) })
	if got := StorePath(data); got != link {
		t.Fatalf("StorePath = %s, want %s", got, link)
	}
}

func TestStartThatCannotRunGitInAViewLeavesNoDatabase(t *testing.T) {
	data := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	_, err := New(t.Context(), Config{DataDir: data, Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36", GitView: true})
	if _, ok := errors.AsType[*gitengine.ViewError](err); !ok || !strings.Contains(err.Error(), "cloudfield-server config set git-view false") {
		t.Fatalf("New = %v, want the git view's error", err)
	}
	for _, name := range []string{databaseName, oldDatabaseName} {
		if _, statErr := os.Lstat(filepath.Join(data, name)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("%s after the refused start: %v, want none", name, statErr)
		}
	}
}
