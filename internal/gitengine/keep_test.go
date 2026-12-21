package gitengine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// keptSession is a session of ws1, ended with its files committed and
// published, whose checkout still holds what leave put in it.
func keptSession(t *testing.T, leave func(e *Engine, repo, checkout, branch string)) (*Engine, string, string) {
	t.Helper()
	e, repo := carryEngine(t)
	checkout, branch, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	leave(e, repo, checkout, branch)
	if err = endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("the end of the session = %v, want its checkout kept", err)
	}
	return e, repo, checkout
}

func agentGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return runCheckoutGit(t, dir, append(strings.Fields(testAuthor), args...)...)
}

// keptNames are the branches below KeptBranchRoot in repo and their commits.
func keptNames(t *testing.T, repo string) []string {
	t.Helper()
	out := runCheckoutGit(t, repo, "for-each-ref", "--format=%(refname:lstrip=5) %(objectname)", "refs/heads/"+KeptBranchRoot)
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// A keep puts a linked worktree's uncommitted files on a branch, as the
// last commit of its work, and the checkout then goes by the usual rule. A
// server whose git runs in no view cannot read those files safely: it makes
// no branch and keeps the checkout.
func TestKeepWorkOfALinkedWorktreeInTheCheckout(t *testing.T) {
	var reviewed string
	e, repo, checkout := keptSession(t, func(_ *Engine, _, checkout, _ string) {
		agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", "wt")
		reviewed = commitRandom(t, filepath.Join(checkout, "wt"), "reviewed", 64)
		if err := os.WriteFile(filepath.Join(checkout, "wt", "notes.txt"), []byte("found it\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	made, err := e.KeepWork(t.Context(), "run1")
	if e.view == nil {
		if err == nil || !strings.Contains(err.Error(), "requires git-view") || len(keptNames(t, repo)) != 0 {
			t.Fatalf("KeepWork with no view = %+v, %v; want it refused with no branch made", made, err)
		}
		if err = e.RemoveRunCheckout(t.Context(), "run1"); !errors.Is(err, ErrCheckoutKept) {
			t.Fatalf("removal after a refused keep = %v, want the checkout kept", err)
		}
		return
	}
	if err != nil || len(made) != 1 || made[0].Branch != "cloudfield/kept/run1/worktree/wt" || made[0].Holds != `linked worktree "wt", with its uncommitted files as the last commit` {
		t.Fatalf("KeepWork = %+v, %v", made, err)
	}
	if got := runCheckoutGit(t, repo, "show", made[0].Branch+":notes.txt"); got != "found it" {
		t.Fatalf("the branch holds notes.txt = %q", got)
	}
	if got := runCheckoutGit(t, repo, "rev-parse", made[0].Branch+"^"); got != reviewed {
		t.Fatalf("the files' commit is on %s, want the worktree's %s", got, reviewed)
	}
	if err = e.RemoveRunCheckout(t.Context(), "run1"); err != nil {
		t.Fatalf("removal once the work is on a branch: %v", err)
	}
	if _, err = os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the checkout's stat = %v, want it gone", err)
	}
}

// A nested repository among a linked worktree's uncommitted files is one
// commit id in a commit of them, so a keep refuses it.
func TestKeepWorkRefusesANestedRepositoryInALinkedWorktree(t *testing.T) {
	e, repo, _ := keptSession(t, func(_ *Engine, _, checkout, _ string) {
		agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", "wt")
		nested := filepath.Join(checkout, "wt", "nested")
		agentGit(t, checkout, "init", "--quiet", nested)
		agentGit(t, nested, "commit", "--quiet", "--allow-empty", "-m", "only here")
	})
	if e.view == nil {
		t.Skip("files of a linked worktree are read only in a view (TestKVMGitEngineInAView)")
	}
	if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), "nested repository") || len(keptNames(t, repo)) != 0 {
		t.Fatalf("KeepWork = %v, want the nested repository named and no branch made", err)
	}
}

// A HEAD its branch cannot take, since a member moved the branch, goes on
// a branch of its own, and so does a local branch; the member's branch and
// a tag of the workspace stay as they are. The keep leaves nothing that a
// later checkout of the session restores.
func TestKeepWorkOfADivergedHeadAndALocalBranch(t *testing.T) {
	var head, side, moved, branch string
	e, repo, checkout := keptSession(t, func(_ *Engine, repo, checkout, b string) {
		branch = b
		agentGit(t, checkout, "switch", "--quiet", "-c", "side")
		side = commitRandom(t, checkout, "side", 64)
		agentGit(t, checkout, "switch", "--quiet", branch)
		head = commitRandom(t, checkout, "work", 64)
		clone := t.TempDir()
		runCheckoutGit(t, clone, "clone", "--quiet", repo, ".")
		moved = commitRandom(t, clone, "member", 64)
		runCheckoutGit(t, clone, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+branch)
	})
	made, err := e.KeepWork(t.Context(), "run1")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keptNames(t, repo), []string{"branch/side " + side, "head " + head}; !slices.Equal(got, want) {
		t.Fatalf("branches = %q (%+v), want %q", got, made, want)
	}
	if err = e.RemoveRunCheckout(t.Context(), "run1"); err != nil {
		t.Fatalf("removal once the work is on branches: %v", err)
	}
	if _, err = os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the checkout's stat = %v, want it gone", err)
	}
	if got := runCheckoutGit(t, repo, "rev-parse", branch); got != moved {
		t.Fatalf("the member's branch is at %s, want %s", got, moved)
	}
	if refs := runCheckoutGit(t, savedRepo(repo, "run1"), "for-each-ref", carryPins); refs != "" {
		t.Fatalf("the private archive still pins the copy: %s", refs)
	}
	if _, _, digest, err := e.latestCarry(t.Context(), "run1", repo); err != nil || digest != "" {
		t.Fatalf("the keep left a carry for the next checkout: %q, %v", digest, err)
	}
}

// A keep writes over no branch: one of its names at another commit refuses
// it, the checkout stays, and a second try after the branch went takes the
// branches the first made as made.
func TestKeepWorkWritesOverNoBranch(t *testing.T) {
	e, repo, _ := keptSession(t, func(_ *Engine, _, checkout, _ string) {
		for _, name := range []string{"older", "newer"} {
			if err := os.WriteFile(filepath.Join(checkout, "work"), []byte(name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			agentGit(t, checkout, "stash", "push", "--quiet", "--include-untracked", "-m", name)
		}
	})
	taken := KeptBranchRoot + "run1/stash/1"
	runCheckoutGit(t, repo, "branch", taken, "main")
	if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), taken) {
		t.Fatalf("KeepWork over a taken name = %v, want the name refused", err)
	}
	if got, main := runCheckoutGit(t, repo, "rev-parse", taken), runCheckoutGit(t, repo, "rev-parse", "main"); got != main {
		t.Fatalf("the taken branch moved to %s", got)
	}
	if err := e.RemoveRunCheckout(t.Context(), "run1"); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("removal after a refused keep = %v, want the checkout kept", err)
	}
	runCheckoutGit(t, repo, "branch", "-D", taken)
	made, err := e.KeepWork(t.Context(), "run1")
	if err != nil || len(made) != 2 || len(keptNames(t, repo)) != 2 {
		t.Fatalf("a second keep = %+v, %v; want both stashes on branches", made, err)
	}
	if err = e.RemoveRunCheckout(t.Context(), "run1"); err != nil {
		t.Fatal(err)
	}
}

// A final commit that failed left files in the checkout alone, which a keep
// does not commit.
func TestKeepWorkRefusesAFailedFinalCommit(t *testing.T) {
	e, _, checkout := keptSession(t, func(_ *Engine, _, checkout, _ string) {
		if err := os.WriteFile(filepath.Join(checkout, "work"), []byte("w\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(checkout, ".git", "index.lock"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), "commit of its changes failed") {
		t.Fatalf("KeepWork = %v, want the failed commit named", err)
	}
	if err := e.KeepRefusal(domain.RunID("run1")); err == nil || !strings.Contains(err.Error(), "commit of its changes failed") {
		t.Fatalf("KeepRefusal = %v, want the failed commit named", err)
	}
	if _, err := os.Stat(filepath.Join(checkout, "work")); err != nil {
		t.Fatal(err)
	}
}
