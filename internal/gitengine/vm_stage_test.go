//go:build integration

package gitengine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A host's checkout from the base pack holds the base and its history, and
// none of the workspace's other branches.
func TestCheckoutFromTheBasePack(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	base := bareRevParse(t, e, "ws1", "refs/heads/main")

	src := t.TempDir()
	gitc(t, src, "clone", url("ws1"), "c")
	work := filepath.Join(src, "c")
	gitc(t, work, "checkout", "-b", "other")
	if err := os.WriteFile(filepath.Join(work, "secret.txt"), []byte("other branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, work, "add", "-A")
	gitc(t, work, "commit", "-m", "other")
	gitc(t, work, "push", url("ws1"), "other")
	other := bareRevParse(t, e, "ws1", "refs/heads/other")

	if err := e.BasePack(t.Context(), "ws1", "main", &bytes.Buffer{}); !errors.Is(err, ErrInvalidObjectID) {
		t.Fatalf("BasePack of a branch name = %v, want ErrInvalidObjectID", err)
	}
	var pack bytes.Buffer
	if err := e.BasePack(t.Context(), "ws1", base, &pack); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), PreparedDir)
	if err := FillCheckoutFromPack(t.Context(), "git", &pack, base, "main", dir, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || string(data) != "one\ntwo\n" {
		t.Fatalf("file.txt = %q, %v", data, err)
	}
	if head := gitc(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); strings.TrimSpace(head) != PreparedBranch {
		t.Errorf("HEAD = %q, want %s", head, PreparedBranch)
	}
	if got := gitc(t, dir, "rev-parse", "HEAD"); strings.TrimSpace(got) != base {
		t.Errorf("HEAD at %q, want the base %s", got, base)
	}
	if _, err := e.git(t.Context(), dir, "cat-file", "-e", other); err == nil {
		t.Errorf("the checkout holds %s, a commit of another branch", other)
	}
	if out := gitc(t, dir, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Errorf("the checkout is not clean:\n%s", out)
	}
	if got := gitc(t, dir, "rev-parse", "origin/main"); strings.TrimSpace(got) != base {
		t.Errorf("origin/main = %q, want the base %s", got, base)
	}
	if out, err := e.git(t.Context(), dir, "push", "origin", "HEAD"); err == nil {
		t.Errorf("a push to origin before the VM sets an upstream succeeded: %s", out)
	}
	gitc(t, dir, "remote", "set-url", "origin", "https://example.com/upstream.git")
}
