package gitengine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// submoduleSession is a session of ws1 whose workspace has the submodule
// lib, and its engine, workspace repository and checkout.
func submoduleSession(t *testing.T) (e *Engine, repo, checkout string) {
	t.Helper()
	e, repo = carryEngine(t)
	lib := t.TempDir()
	runCheckoutGit(t, lib, "init", "--quiet")
	commitRandom(t, lib, "lib.txt", 64)
	seed := t.TempDir()
	runCheckoutGit(t, seed, "clone", "--quiet", "-b", "main", repo, ".")
	agentGit(t, seed, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", lib, "lib")
	agentGit(t, seed, "commit", "--quiet", "-m", "add lib")
	agentGit(t, seed, "push", "--quiet", "origin", "HEAD:main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "review", "")
	if err != nil {
		t.Fatal(err)
	}
	return e, repo, checkout
}

func updateSubmodules(t *testing.T, dir string) {
	t.Helper()
	agentGit(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
}

func addFile(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A linked worktree whose submodule is checked out can hold work in it that
// neither the worktree's commit nor its status shows, so it keeps the
// checkout. One whose submodule was never checked out holds its commit
// alone, which is saved.
func TestALinkedWorktreesSubmoduleKeepsTheCheckout(t *testing.T) {
	inside := func(checkout string) string { return filepath.Join(checkout, "wt") }
	for _, tc := range []struct {
		name  string
		at    func(checkout string) string
		leave func(t *testing.T, wt string)
		goes  bool
	}{
		{"uncommitted edits", inside, func(t *testing.T, wt string) {
			updateSubmodules(t, wt)
			addFile(t, filepath.Join(wt, "lib"), "lib.txt")
		}, false},
		{"a stash", inside, func(t *testing.T, wt string) {
			updateSubmodules(t, wt)
			addFile(t, filepath.Join(wt, "lib"), "lib.txt")
			agentGit(t, filepath.Join(wt, "lib"), "stash")
		}, false},
		{"a side branch", inside, func(t *testing.T, wt string) {
			updateSubmodules(t, wt)
			lib := filepath.Join(wt, "lib")
			agentGit(t, lib, "switch", "--quiet", "-c", "side")
			commitRandom(t, lib, "side.txt", 64)
			agentGit(t, lib, "switch", "--quiet", "--detach", "side~1")
		}, false},
		{"a side branch outside the checkout", func(string) string { return filepath.Join(t.TempDir(), "wt") }, func(t *testing.T, wt string) {
			updateSubmodules(t, wt)
			lib := filepath.Join(wt, "lib")
			agentGit(t, lib, "switch", "--quiet", "-c", "side")
			commitRandom(t, lib, "side.txt", 64)
			agentGit(t, lib, "switch", "--quiet", "--detach", "side~1")
		}, false},
		{"what is staged", inside, func(t *testing.T, wt string) {
			addFile(t, wt, "staged.txt")
			agentGit(t, wt, "add", "staged.txt")
			if err := os.Remove(filepath.Join(wt, "staged.txt")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"never checked out", inside, func(*testing.T, string) {}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, checkout := submoduleSession(t)
			wt := tc.at(checkout)
			agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
			reviewed := commitRandom(t, wt, "theirs", 64)
			tc.leave(t, wt)
			err := endCheckout(t, e, t.Context())
			if tc.goes {
				saved, savedErr := e.SavedBranches(t.Context(), "ws1", "run1")
				if err != nil || savedErr != nil || !slices.Contains(saved, SavedBranch{"worktree/wt", reviewed}) {
					t.Fatalf("the end = %v, saved %+v, %v; want the checkout gone and its commit saved", err, saved, savedErr)
				}
				return
			}
			if !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), `linked worktree "wt" at `+reviewed) {
				t.Fatalf("the end = %v, want the checkout kept for the worktree", err)
			}
		})
	}
}
