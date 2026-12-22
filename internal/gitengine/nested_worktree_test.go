package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

// A linked worktree at a commit no branch or tag of the workspace holds
// keeps the checkout, clean or not.
func TestALinkedWorktreesCommitKeepsTheCheckout(t *testing.T) {
	e, _, checkout := submoduleSession(t)
	wt := filepath.Join(checkout, "wt")
	agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
	reviewed := commitRandom(t, wt, "theirs", 64)
	if err := endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), `linked worktree "wt" at `+reviewed) {
		t.Fatalf("the end = %v, want the checkout kept for the worktree", err)
	}
	if saved, err := e.SavedBranches(t.Context(), "ws1", "run1"); err != nil || len(saved) != 0 {
		t.Fatalf("saved = %+v, %v; want nothing", saved, err)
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
			if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `"lib"`) {
				t.Errorf("KeepWork = %v, want it refused with %s and \"lib\"", err, tc.want)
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

// A keep refuses a linked worktree that holds what neither its commit nor
// its files show, naming it: a ref of its own, a commit it was reset from,
// a bisect, or files where a submodule belongs. Two worktrees with one name
// are told apart.
func TestKeepWorkRefusesALinkedWorktreesOwnState(t *testing.T) {
	record := func(t *testing.T, wt, name string) string {
		return filepath.Join(runCheckoutGit(t, wt, "rev-parse", "--absolute-git-dir"), name)
	}
	for _, tc := range []struct {
		name   string
		inside bool
		leave  func(t *testing.T, wt string)
		want   string
	}{
		{"a ref of its own", false, func(t *testing.T, wt string) {
			made := runCheckoutGit(t, wt, append(strings.Fields(testAuthor), "commit-tree", "-p", "HEAD", "-m", "only here", "HEAD^{tree}")...)
			agentGit(t, wt, "update-ref", "refs/worktree/kept", made)
		}, `"refs/worktree/kept"`},
		{"a commit it was reset from", false, func(t *testing.T, wt string) {
			commitRandom(t, wt, "dropped", 64)
			agentGit(t, wt, "reset", "--quiet", "--hard", "HEAD~1")
		}, `"ORIG_HEAD"`},
		{"a bisect", false, func(t *testing.T, wt string) { agentGit(t, wt, "bisect", "start") }, `"BISECT_`},
		{"a file git keeps for an unknown reason", false, func(t *testing.T, wt string) {
			addFile(t, filepath.Dir(record(t, wt, "x")), "UNKNOWN_STATE")
		}, `"UNKNOWN_STATE"`},
		{"files where a submodule belongs", true, func(t *testing.T, wt string) {
			if err := os.MkdirAll(filepath.Join(wt, "lib"), 0o755); err != nil {
				t.Fatal(err)
			}
			addFile(t, filepath.Join(wt, "lib"), "new.go")
		}, `"lib"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, repo, checkout := submoduleSession(t)
			wt, twin := filepath.Join(t.TempDir(), "wt"), filepath.Join(t.TempDir(), "wt")
			if tc.inside {
				wt = filepath.Join(checkout, "wt")
			}
			for _, dir := range []string{twin, wt} {
				agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", dir)
				commitRandom(t, dir, "theirs", 64)
			}
			tc.leave(t, wt)
			if err := endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
				t.Fatalf("the end = %v, want the checkout kept", err)
			}
			if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "linked worktree") {
				t.Errorf("KeepWork = %v, want it refused with %s named", err, tc.want)
			}
			if made := keptNames(t, repo); len(made) != 0 {
				t.Errorf("a refused keep made %q", made)
			}
		})
	}
	t.Run("nothing but its commit", func(t *testing.T) {
		e, repo, checkout := submoduleSession(t)
		wt := filepath.Join(t.TempDir(), "wt")
		agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
		commitRandom(t, wt, "theirs", 64)
		if err := endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
			t.Fatalf("the end = %v, want the checkout kept", err)
		}
		if _, err := e.KeepWork(t.Context(), "run1"); err != nil || len(keptNames(t, repo)) != 1 {
			t.Fatalf("KeepWork = %v with branches %q, want the worktree's", err, keptNames(t, repo))
		}
	})
}

// Why a keep is refused stays short however much there is to name, and
// names the first of it: it goes into a message and a command's answer.
func TestWhyAKeepIsRefusedIsBounded(t *testing.T) {
	e, _, checkout := submoduleSession(t)
	wt := filepath.Join(checkout, "wt")
	agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
	long := strings.Repeat("é", 100)
	for i := range 3000 {
		dir := filepath.Join(wt, fmt.Sprintf("n%04d-%s", i, long), long, long)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	addFile(t, checkout, "parked.txt")
	agentGit(t, checkout, "stash", "--include-untracked", "--", "parked.txt")
	if err := endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("the end = %v, want the checkout kept", err)
	}
	_, err := e.KeepWork(t.Context(), "run1")
	if err == nil {
		t.Fatal("KeepWork = nil, want a refusal")
	}
	if text := err.Error(); len(text) > 3<<10 || !utf8.ValidString(text) || !strings.Contains(text, `nested repository "n`) || !strings.Contains(text, " more") {
		t.Errorf("the refusal is %d bytes: %.300s", len(text), text)
	}
}

// The search for what a keep would lose leaves a check most of the time it
// has left, and one cut short refuses a keep.
func TestTheSearchOfACheckLeavesItTime(t *testing.T) {
	e, _, _ := submoduleSession(t)
	slow := filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = slow
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if found := e.listUnkept(ctx, "run1", []UncarriedWork{{Kind: uncarriedStash, Name: "stash@{0}", Commit: strings.Repeat("ab", 20)}}); len(found) == 0 || ctx.Err() != nil {
		t.Fatalf("a search whose git hangs = %+v with the check's time at %v, want a refusal and time left", found, ctx.Err())
	}
}

// countedEngine is boundEngine whose every git is logged, and what reads
// the log.
func countedEngine(t *testing.T) (*Engine, func() string) {
	t.Helper()
	calls := filepath.Join(t.TempDir(), "calls")
	script := filepath.Join(t.TempDir(), "git")
	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(script, []byte("#!/bin/sh\necho \"$*\" >> "+calls+"\nexec "+installed+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, _ := boundEngineWith(t, script)
	return e, func() string {
		t.Helper()
		ran, readErr := os.ReadFile(calls)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(ran)
	}
}

// The end of a session runs the git its check needs and none for a keep,
// which only a parent asks for.
func TestTheEndOfASessionDoesNotSearchForAKeep(t *testing.T) {
	e, ran := countedEngine(t)
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "review", "")
	if err != nil {
		t.Fatal(err)
	}
	addFile(t, checkout, "parked.txt")
	agentGit(t, checkout, "stash", "--include-untracked")
	if kept := endCheckout(t, e, t.Context()); !errors.Is(kept, ErrCheckoutKept) || !strings.Contains(kept.Error(), "a stash") {
		t.Fatalf("the end = %v, want the checkout kept for its stash", kept)
	}
	if strings.Contains(ran(), "--ignore-submodules=none") {
		t.Error("the end read what commits move of nested repositories, which only a keep needs")
	}
}

// What a parent is told of a checkout on the server costs no git, however
// often the message is tried: it offers a keep, which looks and refuses.
func TestTellingAParentOfACheckoutRunsNoGit(t *testing.T) {
	e, ran := countedEngine(t)
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "review", "")
	if err != nil {
		t.Fatal(err)
	}
	agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", "wt")
	commitRandom(t, filepath.Join(checkout, "wt"), "theirs", 64)
	agentGit(t, checkout, "init", "--quiet", filepath.Join(checkout, "wt", "nested"))
	if err = endCheckout(t, e, t.Context()); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("the end = %v, want the checkout kept", err)
	}
	before := ran()
	for range 5 {
		if err = e.KeepRefusal("run1"); err != nil {
			t.Errorf("KeepRefusal = %v, want a keep offered", err)
		}
	}
	if after := ran(); after != before {
		t.Errorf("telling the parent ran git:\n%s", strings.TrimPrefix(after, before))
	}
	if _, err = e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), `"nested"`) {
		t.Errorf("KeepWork = %v, want the nested repository named", err)
	}
}

// endsAfter is a context whose time is up once it was asked left times.
type endsAfter struct {
	context.Context
	left int
}

func (c *endsAfter) Err() error {
	if c.left--; c.left < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

// allocated is what fn allocates in all.
func allocated(fn func()) uint64 {
	var before, after goruntime.MemStats
	goruntime.ReadMemStats(&before)
	fn()
	goruntime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A folder of any size is read a part at a time: the search ends soon after
// its time does, and what it could not search refuses.
func TestALargeFolderIsSearchedInParts(t *testing.T) {
	checkout := t.TempDir()
	flat := filepath.Join(checkout, "wt", "flat")
	if err := os.MkdirAll(flat, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 50000 {
		f, err := os.Create(filepath.Join(flat, fmt.Sprintf("file-%06d", i)))
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	root, err := os.OpenRoot(checkout)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	var searchErr error
	used := allocated(func() {
		_, searchErr = nestedUnder(&endsAfter{t.Context(), 4}, checkoutTree{root: root, real: checkout}, "wt")
	})
	if !errors.Is(searchErr, context.DeadlineExceeded) {
		t.Errorf("the search = %v, want it cut at its deadline", searchErr)
	}
	if used > 2<<20 {
		t.Errorf("a search cut at its deadline allocated %d bytes, want it to stop within the folder", used)
	}
}

// A commit can list far more paths than it has objects. What a keep reads
// of one is bounded, and passing the bound refuses it.
func TestATreeOfManyPathsIsReadWithinABound(t *testing.T) {
	e, _, checkout := submoduleSession(t)
	run := func(input string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", checkout}, args...)...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	tree := run("x", "hash-object", "-w", "--stdin")
	kind := "100644 blob"
	// 40^3 files, each below four folders of 200 characters and more.
	for level := range 5 {
		var entries strings.Builder
		width := 1
		if level < 3 {
			width = 40
		}
		for i := range width {
			fmt.Fprintf(&entries, "%s %s\tn%02d%s\n", kind, tree, i, strings.Repeat("x", 240))
		}
		tree, kind = run(entries.String(), "mktree"), "040000 tree"
	}
	commit := runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit-tree", "-p", "HEAD", "-m", "wide", tree)...)
	agentGit(t, checkout, "worktree", "add", "--quiet", "--no-checkout", "--detach", filepath.Join(checkout, "wt"), commit)
	var err error
	used := allocated(func() { _, err = e.KeepWork(t.Context(), "run1") })
	if err == nil || !strings.Contains(err.Error(), `linked worktree "wt" could not be searched`) {
		t.Errorf("KeepWork = %.300v, want it refused as not searched", err)
	}
	if used > 40<<20 {
		t.Errorf("the keep allocated %d bytes to read the names of one commit", used)
	}
}

// What the search does not reach, here folders nested too deep, refuses a
// keep, which makes no branch.
func TestAKeepRefusesWhatItsSearchDoesNotReach(t *testing.T) {
	e, repo, checkout := submoduleSession(t)
	wt := filepath.Join(checkout, "wt")
	agentGit(t, checkout, "worktree", "add", "--quiet", "--detach", wt)
	commitRandom(t, wt, "theirs", 64)
	if err := os.MkdirAll(filepath.Join(wt, strings.Repeat("d/", maxSearchDepth+1)), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.KeepWork(t.Context(), "run1"); err == nil || !strings.Contains(err.Error(), `linked worktree "wt" could not be searched`) {
		t.Errorf("KeepWork = %v, want it refused as not searched", err)
	}
	if made := keptNames(t, repo); len(made) != 0 {
		t.Errorf("a refused keep made %q", made)
	}
}
