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

// moveLib commits in the submodule lib of dir alone, and stages the move.
func moveLib(t *testing.T, dir string) {
	t.Helper()
	commitRandom(t, filepath.Join(dir, "lib"), "local.txt", 64)
	runCheckoutGit(t, dir, "add", "lib")
}

// A linked worktree whose submodule is checked out can hold work in it that
// neither the worktree's commit nor its status shows, so it keeps the
// checkout. One whose submodule was never checked out holds its commit
// alone, which is saved.
func TestALinkedWorktreesSubmoduleKeepsTheCheckout(t *testing.T) {
	inside := func(checkout string) string { return filepath.Join(checkout, "wt") }
	outside := func(string) string { return filepath.Join(t.TempDir(), "wt") }
	record := func(wt, name string) string {
		return filepath.Join(runCheckoutGit(t, wt, "rev-parse", "--absolute-git-dir"), name)
	}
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
		{"a side branch outside the checkout", outside, func(t *testing.T, wt string) {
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
		{"what is staged outside the checkout", outside, func(t *testing.T, wt string) {
			addFile(t, wt, "staged.txt")
			agentGit(t, wt, "add", "staged.txt")
		}, false},
		{"an ignored file", inside, func(t *testing.T, wt string) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(wt), ".git", "info", "exclude"), []byte("*.log\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			addFile(t, wt, "notes.log")
		}, false},
		{"a ref of its own", inside, func(t *testing.T, wt string) {
			made := runCheckoutGit(t, wt, append(strings.Fields(testAuthor), "commit-tree", "-p", "HEAD", "-m", "only here", "HEAD^{tree}")...)
			agentGit(t, wt, "update-ref", "refs/worktree/kept", made)
		}, false},
		{"a bisect in progress", inside, func(t *testing.T, wt string) {
			agentGit(t, wt, "bisect", "start")
		}, false},
		{"a commit it was reset from", inside, func(t *testing.T, wt string) {
			commitRandom(t, wt, "dropped", 64)
			agentGit(t, wt, "reset", "--quiet", "--hard", "HEAD~1")
		}, false},
		{"a file git keeps for an unknown reason", inside, func(t *testing.T, wt string) {
			addFile(t, filepath.Dir(record(wt, "x")), "UNKNOWN_STATE")
		}, false},
		{"never checked out outside the checkout", outside, func(*testing.T, string) {}, true},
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

// A keep refuses what would leave a nested repository's own commits or
// files behind, naming it: it makes no branch and the checkout stays.
func TestKeepWorkRefusesANestedRepositorysWork(t *testing.T) {
	outside := func(t *testing.T, checkout string) string {
		wt := filepath.Join(t.TempDir(), "wt")
		agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
		updateSubmodules(t, wt)
		return wt
	}
	inside := func(t *testing.T, checkout string) string {
		wt := filepath.Join(checkout, "wt")
		agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
		updateSubmodules(t, wt)
		return wt
	}
	for _, tc := range []struct {
		name  string
		leave func(t *testing.T, checkout string)
		want  string
	}{
		{"a worktree's commit moves it", func(t *testing.T, checkout string) {
			wt := outside(t, checkout)
			moveLib(t, wt)
			agentGit(t, wt, "commit", "--quiet", "-m", "move lib")
		}, `linked worktree "wt"`},
		{"an earlier commit of a dirty worktree moves it", func(t *testing.T, checkout string) {
			wt := inside(t, checkout)
			moveLib(t, wt)
			agentGit(t, wt, "commit", "--quiet", "-m", "move lib")
			commitRandom(t, wt, "later", 64)
			addFile(t, wt, "uncommitted.txt")
		}, `linked worktree "wt"`},
		{"files in a dirty worktree's", func(t *testing.T, checkout string) {
			wt := inside(t, checkout)
			addFile(t, filepath.Join(wt, "lib"), "lib.txt")
			addFile(t, wt, "uncommitted.txt")
		}, `linked worktree "wt"`},
		{"a side branch in a clean worktree's, beside a stash", func(t *testing.T, checkout string) {
			lib := filepath.Join(inside(t, checkout), "lib")
			agentGit(t, lib, "switch", "--quiet", "-c", "side")
			commitRandom(t, lib, "side.txt", 64)
			agentGit(t, lib, "switch", "--quiet", "--detach", "side~1")
			addFile(t, checkout, "parked.txt")
			agentGit(t, checkout, "stash", "--include-untracked")
		}, `linked worktree "wt"`},
		{"a stash moves it", func(t *testing.T, checkout string) {
			updateSubmodules(t, checkout)
			moveLib(t, checkout)
			// Git stashes no gitlink alone.
			addFile(t, checkout, "parked.txt")
			agentGit(t, checkout, "add", "parked.txt")
			agentGit(t, checkout, "stash")
			updateSubmodules(t, checkout)
		}, `"stash@{0}"`},
		{"a local branch moves it, beside a stash", func(t *testing.T, checkout string) {
			updateSubmodules(t, checkout)
			branch := runCheckoutGit(t, checkout, "symbolic-ref", "--short", "HEAD")
			agentGit(t, checkout, "switch", "--quiet", "-c", "side")
			moveLib(t, checkout)
			agentGit(t, checkout, "commit", "--quiet", "-m", "move lib")
			agentGit(t, checkout, "switch", "--quiet", branch)
			updateSubmodules(t, checkout)
			addFile(t, checkout, "parked.txt")
			agentGit(t, checkout, "stash", "--include-untracked")
		}, `local branch "side"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, repo, checkout := submoduleSession(t)
			tc.leave(t, checkout)
			if err := endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
				t.Fatalf("the end = %v, want the checkout kept", err)
			}
			for what, err := range map[string]error{"KeepRefusal": e.KeepRefusal("run1"), "KeepWork": func() error { _, err := e.KeepWork(t.Context(), "run1"); return err }()} {
				if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `"lib"`) {
					t.Errorf("%s = %v, want it refused with %s and \"lib\"", what, err, tc.want)
				}
			}
			if made := keptNames(t, repo); len(made) != 0 {
				t.Errorf("a refused keep made %q", made)
			}
			if err := e.RemoveRunCheckout(t.Context(), "run1"); !errors.Is(err, ErrCheckoutKept) {
				t.Errorf("removal after a refused keep = %v, want the checkout kept", err)
			}
		})
	}
}

// A HEAD its moved branch cannot take is refused too when its commits move
// a nested repository.
func TestKeepWorkRefusesADivergedHeadThatMovesANestedRepository(t *testing.T) {
	e, repo, checkout := submoduleSession(t)
	branch := runCheckoutGit(t, checkout, "symbolic-ref", "--short", "HEAD")
	updateSubmodules(t, checkout)
	moveLib(t, checkout)
	agentGit(t, checkout, "commit", "--quiet", "-m", "move lib")
	agentGit(t, checkout, "revert", "--no-edit", "HEAD")
	updateSubmodules(t, checkout)
	clone := t.TempDir()
	runCheckoutGit(t, clone, "clone", "--quiet", "-b", "main", repo, ".")
	commitRandom(t, clone, "member", 64)
	runCheckoutGit(t, clone, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+branch)
	if err := endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("the end = %v, want the checkout kept", err)
	}
	if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), "HEAD") || !strings.Contains(err.Error(), `"lib"`) {
		t.Fatalf("KeepWork = %v, want it refused with the HEAD and lib named", err)
	}
	if made := keptNames(t, repo); len(made) != 0 {
		t.Fatalf("a refused keep made %q", made)
	}
}
