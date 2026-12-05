//go:build kvm

package gitview

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestKVMGitViewShowsOnlyItsPaths starts git in a view of one folder: git
// writes there, finds nothing beside it, and the host's mounts stay as
// they were.
func TestKVMGitViewShowsOnlyItsPaths(t *testing.T) {
	before, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	g, err := New("git", root, View{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shown, hidden := filepath.Join(t.TempDir(), "shown"), filepath.Join(t.TempDir(), "hidden")
	if err = os.Mkdir(shown, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, initErr := exec.Command("git", "init", "-q", "--bare", hidden).CombinedOutput(); initErr != nil {
		t.Fatalf("git init: %v: %s", initErr, out)
	}
	view := View{Binds: []Bind{{Target: shown, Source: shown, Write: true}}}
	env := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	inView := func(args ...string) ([]byte, error) {
		cmd := g.Command(t.Context(), view, args...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}
	if out, runErr := inView("init", "-q", "--bare", filepath.Join(shown, "repo")); runErr != nil {
		t.Fatalf("git init in the view: %v: %s", runErr, out)
	}
	if _, statErr := os.Stat(filepath.Join(shown, "repo", "HEAD")); statErr != nil {
		t.Fatalf("the view's write did not reach its folder: %v", statErr)
	}
	if out, runErr := inView("--git-dir", hidden, "rev-parse", "--git-dir"); runErr == nil {
		t.Fatalf("git found a repository outside the view: %s", out)
	}
	if out, runErr := inView("--git-dir", filepath.Join(shown, "repo"), "rev-parse", "--git-dir"); runErr != nil {
		t.Fatalf("git did not find the repository in the view: %v: %s", runErr, out)
	}
	bad := View{Binds: []Bind{{Target: shown, Source: filepath.Join(filepath.Dir(shown), "link")}}}
	if err = os.Symlink(shown, bad.Binds[0].Source); err != nil {
		t.Fatal(err)
	}
	if out, runErr := g.Command(t.Context(), bad, "--version").CombinedOutput(); runErr == nil {
		t.Fatalf("a view bound a path through a link: %s", out)
	} else {
		t.Logf("%s", out)
	}
	after, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the host's mounts changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) > 0 {
		t.Fatalf("the view root changed: %v %v", entries, readErr)
	}
}

// TestKVMGitViewMakesItsOwnMountNamespace starts the helper as root without
// a new mount namespace from its parent: it makes its own, git runs, and
// the host's mounts stay as they were.
func TestKVMGitViewMakesItsOwnMountNamespace(t *testing.T) {
	before, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	g, err := New("git", root, View{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shown := t.TempDir()
	cmd := g.Command(t.Context(), View{Binds: []Bind{{Target: shown, Source: shown}}}, "--version")
	cmd.SysProcAttr = nil
	if out, runErr := cmd.CombinedOutput(); runErr != nil || !strings.HasPrefix(string(out), "git version ") {
		t.Fatalf("git in a view the helper made: %v: %s", runErr, out)
	}
	after, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the host's mounts changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) > 0 {
		t.Fatalf("the view root changed: %v %v", entries, readErr)
	}
}
