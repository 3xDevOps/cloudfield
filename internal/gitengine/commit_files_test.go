package gitengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestTreeAtAndReadAtReadOnlyThatCommit(t *testing.T) {
	e := newUnitEngine(t)
	ctx := context.Background()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	gitFileTest(t, source, "init", "-q", "-b", "main")
	commit := func(files map[string]string) string {
		t.Helper()
		writeFiles(t, source, files)
		gitFileTest(t, source, "add", "-A")
		gitFileTest(t, source, "-c", "user.name=Files Test", "-c", "user.email=files@example.test", "commit", "-q", "-m", "change")
		cmd := exec.Command("git", "rev-parse", "HEAD")
		cmd.Dir = source
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, rerr := cmd.Output()
		if rerr != nil {
			t.Fatal(rerr)
		}
		return strings.TrimSpace(string(out))
	}
	first := commit(map[string]string{"README.md": "first\n", "src/a.go": "package a\n"})
	second := commit(map[string]string{"README.md": "second\n", "src/b.go": "package b\n"})
	gitFileTest(t, source, "push", "-q", repo, "main")

	read, err := e.ReadAt(ctx, "ws1", first, "README.md", 0)
	if err != nil || string(read.Content) != "first\n" || read.Revision != first {
		t.Fatalf("ReadAt first = %+v, %v; want first", read, err)
	}
	read, err = e.ReadAt(ctx, "ws1", second, "README.md", 3)
	if err != nil || string(read.Content) != "sec" || !read.Truncated || read.Size != 7 {
		t.Fatalf("ReadAt second up to 3 bytes = %+v, %v; want sec, truncated, size 7", read, err)
	}
	if _, err = e.ReadAt(ctx, "ws1", first, "src", 0); err == nil {
		t.Fatal("ReadAt read a directory")
	}

	names := func(entries []TreeEntry) []string {
		out := make([]string, len(entries))
		for i, entry := range entries {
			out[i] = entry.Name + ":" + entry.Kind
		}
		slices.Sort(out)
		return out
	}
	tree, err := e.TreeAt(ctx, "ws1", first, "src")
	if err != nil || !slices.Equal(names(tree), []string{"a.go:file"}) {
		t.Fatalf("TreeAt first src = %v, %v; want only a.go", names(tree), err)
	}
	tree, err = e.TreeAt(ctx, "ws1", second, "")
	if err != nil || !slices.Equal(names(tree), []string{"README.md:file", "src:dir"}) {
		t.Fatalf("TreeAt second root = %v, %v", names(tree), err)
	}

	for _, rev := range []string{"main", first[:12], "HEAD", strings.Repeat("g", 40)} {
		if _, err := e.ReadAt(ctx, "ws1", rev, "README.md", 0); err == nil {
			t.Errorf("ReadAt %q read a revision that is not a full commit id", rev)
		}
		if _, err := e.TreeAt(ctx, "ws1", rev, ""); err == nil {
			t.Errorf("TreeAt %q listed a revision that is not a full commit id", rev)
		}
	}
	for _, name := range []string{"../README.md", "/etc/passwd", ".git/config", "src/../README.md"} {
		if _, err := e.ReadAt(ctx, "ws1", first, name, 0); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("ReadAt %q = %v, want ErrInvalidPath", name, err)
		}
		if _, err := e.TreeAt(ctx, "ws1", first, name); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("TreeAt %q = %v, want ErrInvalidPath", name, err)
		}
	}
	if _, err := e.ReadAt(ctx, "ws2", first, "README.md", 0); err == nil {
		t.Fatal("ReadAt read a workspace that has no repository")
	}
}
