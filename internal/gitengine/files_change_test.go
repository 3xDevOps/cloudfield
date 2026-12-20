package gitengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFilesRenameAndRemoveStayInTheCheckout(t *testing.T) {
	e := newUnitEngine(t)
	ctx := context.Background()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	gitFileTest(t, source, "init", "-q", "-b", "main")
	gitFileTest(t, source, "-c", "user.name=Files Test", "-c", "user.email=files@example.test", "commit", "-q", "--allow-empty", "-m", "seed")
	gitFileTest(t, source, "push", "-q", repo, "main")
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "change", "")
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	for name, content := range map[string]string{"src/a.txt": "a\n", "src/deep/b.txt": "b\n", "keep.txt": "keep\n", secret: "secret\n"} {
		if !filepath.IsAbs(name) {
			name = filepath.Join(checkout, name)
		}
		if err = os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Symlink(outside, filepath.Join(checkout, "link")); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		_, statErr := os.Lstat(filepath.Join(checkout, name))
		return statErr == nil
	}

	if err = e.FilesRename(ctx, "ws1", "run1", "src/a.txt", "docs/a.txt"); err != nil || !exists("docs/a.txt") || exists("src/a.txt") {
		t.Fatalf("rename a file into a new folder = %v", err)
	}
	if err = e.FilesRename(ctx, "ws1", "run1", "src/", "lib"); err != nil || !exists("lib/deep/b.txt") || exists("src") {
		t.Fatalf("rename a folder = %v", err)
	}
	if err = e.FilesRename(ctx, "ws1", "run1", "link", "moved-link"); err != nil {
		t.Fatalf("rename a link = %v", err)
	}
	if info, statErr := os.Lstat(filepath.Join(checkout, "moved-link")); statErr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("renamed link = %v, %v; want the link itself moved", info, statErr)
	}
	for _, c := range []struct {
		from, to string
		want     error
	}{
		{"keep.txt", "docs/a.txt", ErrPathExists},
		{"lib", "lib/deep/lib", ErrInvalidPath},
		{"missing.txt", "found.txt", ErrPathNotFound},
		{".git", "git", ErrInvalidPath},
		{"keep.txt", ".git/hooks/pre-commit", ErrInvalidPath},
		{"moved-link/secret.txt", "stolen.txt", ErrInvalidPath},
		{"keep.txt", "moved-link/keep.txt", ErrInvalidPath},
		{"keep.txt", strings.Repeat("n", 300), ErrInvalidPath},
	} {
		if err = e.FilesRename(ctx, "ws1", "run1", c.from, c.to); !errors.Is(err, c.want) {
			t.Errorf("rename %s to %s = %v, want %v", c.from, c.to, err, c.want)
		}
	}
	if !exists("keep.txt") || exists("stolen.txt") || exists("lib/deep/lib") {
		t.Fatal("a refused rename changed the checkout")
	}
	if _, statErr := os.Stat(filepath.Join(outside, "keep.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("a rename wrote through a link out of the checkout: %v", statErr)
	}

	for name, want := range map[string]error{".git/config": ErrInvalidPath, "moved-link/secret.txt": ErrInvalidPath, "missing.txt": ErrPathNotFound} {
		if err = e.FilesRemove(ctx, "ws1", "run1", name); !errors.Is(err, want) {
			t.Errorf("remove %s = %v, want %v", name, err, want)
		}
	}
	if err = e.FilesRemove(ctx, "ws1", "run1", "moved-link"); err != nil || exists("moved-link") {
		t.Fatalf("remove a link = %v", err)
	}
	// Another session's save holds the engine-wide write lock.
	e.fileWriteMu.Lock()
	removed := make(chan error, 1)
	go func() { removed <- e.FilesRemove(ctx, "ws1", "run1", "lib") }()
	select {
	case err = <-removed:
	case <-time.After(10 * time.Second):
		err = errors.New("the remove waited for another session's save")
	}
	e.fileWriteMu.Unlock()
	if err != nil || exists("lib") {
		t.Fatalf("remove a folder = %v", err)
	}
	if data, readErr := os.ReadFile(secret); readErr != nil || string(data) != "secret\n" {
		t.Fatalf("the link's target = %q, %v; want it untouched", data, readErr)
	}
	if !exists(".git") {
		t.Fatal("the checkout lost its .git")
	}
}

// TestPinnedRemoveAndRenameTakeOnlyThePinnedFile: a pinned removal or
// rename changes only a regular file whose content has the pinned
// SHA-256, and leaves anything else where it was.
func TestPinnedRemoveAndRenameTakeOnlyThePinnedFile(t *testing.T) {
	e := newUnitEngine(t)
	ctx := context.Background()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	gitFileTest(t, source, "init", "-q", "-b", "main")
	gitFileTest(t, source, "-c", "user.name=Files Test", "-c", "user.email=files@example.test", "commit", "-q", "--allow-empty", "-m", "seed")
	gitFileTest(t, source, "push", "-q", repo, "main")
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "change", "")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"a.txt": "a\n", "b.txt": "b\n", "dir/inside.txt": "a\n"} {
		if err = os.MkdirAll(filepath.Dir(filepath.Join(checkout, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(checkout, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Symlink("a.txt", filepath.Join(checkout, "link")); err != nil {
		t.Fatal(err)
	}
	pin := fileRevision([]byte("a\n"))
	for _, name := range []string{"b.txt", "dir", "link"} {
		if err = e.FilesRemovePinned(ctx, "ws1", "run1", name, pin); !errors.Is(err, ErrRevisionConflict) {
			t.Errorf("pinned remove of %s = %v, want a revision conflict", name, err)
		}
		if err = e.FilesRenamePinned(ctx, "ws1", "run1", name, "moved", pin); !errors.Is(err, ErrRevisionConflict) {
			t.Errorf("pinned rename of %s = %v, want a revision conflict", name, err)
		}
	}
	if err = e.FilesRemovePinned(ctx, "ws1", "run1", "missing.txt", pin); !errors.Is(err, ErrPathNotFound) {
		t.Errorf("pinned remove of a missing file = %v", err)
	}
	if err = e.FilesRenamePinned(ctx, "ws1", "run1", "a.txt", "c.txt", pin); err != nil {
		t.Fatalf("pinned rename = %v", err)
	}
	if err = e.FilesRemovePinned(ctx, "ws1", "run1", "c.txt", pin); err != nil {
		t.Fatalf("pinned remove = %v", err)
	}
	var left []string
	if err = filepath.WalkDir(checkout, func(name string, d os.DirEntry, walkErr error) error {
		if d != nil && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if rel, _ := filepath.Rel(checkout, name); rel != "." {
			left = append(left, rel)
		}
		return walkErr
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"b.txt", "dir", "dir/inside.txt", "link"}; !slices.Equal(left, want) {
		t.Fatalf("checkout holds %v, want %v", left, want)
	}
}
