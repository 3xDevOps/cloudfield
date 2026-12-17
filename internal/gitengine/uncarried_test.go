package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// endCheckout ends run as the end job does: the final commit, the publish
// and the check for work a commit cannot carry, whose errors keep the
// checkout through its records, then the removal, which it returns.
func endCheckout(t *testing.T, e *Engine, ctx context.Context, run domain.RunID) error {
	t.Helper()
	_, _ = e.CommitAll(ctx, run, "wip: a task", domain.GitIdentity{Name: "Member", Email: "member@example.com"}, nil)
	_, _ = e.PublishRunBranch(context.WithoutCancel(ctx), run)
	_ = e.CheckUncarried(context.WithoutCancel(ctx), run)
	return e.RemoveRunCheckout(context.WithoutCancel(ctx), run)
}

func TestACheckoutIsDeletedOnlyWhenRuleFivePasses(t *testing.T) {
	agent := strings.Fields(testAuthor)
	write := func(t *testing.T, dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// upstream makes a repository of two commits, packed as a fetch packs
	// them, and, when inner is set, a third that adds inner as submodule
	// inner at the first of its commits.
	upstream := func(t *testing.T, inner string) string {
		t.Helper()
		dir := t.TempDir()
		runCheckoutGit(t, dir, "init", "-q")
		for _, content := range []string{"one\n", "two\n"} {
			write(t, dir, "a.txt", content)
			runCheckoutGit(t, dir, "add", "a.txt")
			runCheckoutGit(t, dir, append(agent, "commit", "-q", "-m", content)...)
		}
		if inner != "" {
			runCheckoutGit(t, dir, append(agent, "-c", "protocol.file.allow=always", "submodule", "add", "-q", inner, "inner")...)
			runCheckoutGit(t, filepath.Join(dir, "inner"), "checkout", "-q", "HEAD~1")
			runCheckoutGit(t, dir, "add", "inner")
			runCheckoutGit(t, dir, append(agent, "commit", "-q", "-m", "add inner")...)
		}
		runCheckoutGit(t, dir, "repack", "-adq")
		return dir
	}
	// onMain puts on the workspace's main the repository up as submodule
	// lib, at its commit at.
	onMain := func(t *testing.T, repo, up, at string) {
		t.Helper()
		seed := t.TempDir()
		runCheckoutGit(t, seed, "clone", "-q", "-b", "main", repo, ".")
		runCheckoutGit(t, seed, append(agent, "-c", "protocol.file.allow=always", "submodule", "add", "-q", up, "lib")...)
		runCheckoutGit(t, filepath.Join(seed, "lib"), "checkout", "-q", at)
		runCheckoutGit(t, seed, "add", "lib")
		runCheckoutGit(t, seed, append(agent, "commit", "-q", "-m", "add lib")...)
		runCheckoutGit(t, seed, "push", "-q", "origin", "HEAD:main")
	}
	submoduleOnMain := func(t *testing.T, repo string) { onMain(t, repo, upstream(t, ""), "HEAD~1") }
	nestedSubmoduleOnMain := func(t *testing.T, repo string) { onMain(t, repo, upstream(t, upstream(t, "")), "HEAD") }
	// setUp runs what a workspace's setup script runs for submodules.
	setUp := func(t *testing.T, checkout string) {
		t.Helper()
		runCheckoutGit(t, checkout, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init", "--recursive")
	}
	for _, tc := range []struct {
		name string
		// seed, when set, adds to the workspace's main before the
		// checkout is made.
		seed func(t *testing.T, repo string)
		// work leaves the checkout as the session left it, and returns a
		// context the final commit runs under.
		work func(t *testing.T, checkout, repo string) context.Context
		// kept is what the removal's error names, "" when the checkout goes.
		kept string
		// rename, when set, renames the session's branch to cloudfield/<rename>
		// before the work, in the checkout too unless oldNameInCheckout, as a
		// server that stopped in the rename leaves it.
		rename            string
		oldNameInCheckout bool
	}{
		{
			name: "clean and published",
			work: func(t *testing.T, checkout, _ string) context.Context {
				write(t, checkout, "work.txt", "work\n")
				return t.Context()
			},
		},
		{
			name: "a leftover index lock",
			work: func(t *testing.T, checkout, _ string) context.Context {
				write(t, checkout, "work.txt", "work\n")
				write(t, filepath.Join(checkout, ".git"), "index.lock", "")
				return t.Context()
			},
			kept: "lock checkout index",
		},
		{
			name: "a commit cut short",
			work: func(t *testing.T, checkout, _ string) context.Context {
				write(t, checkout, "work.txt", "work\n")
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				return ctx
			},
			kept: "the server's commit of its changes failed",
		},
		{
			name: "an unpublished HEAD",
			work: func(t *testing.T, checkout, repo string) context.Context {
				runCheckoutGit(t, repo, "config", boundKey, "20000")
				commitRandom(t, checkout, "big.bin", 100_000)
				return t.Context()
			},
			kept: "which holds work its branch lacks",
		},
		{
			name:   "a renamed branch that holds the work",
			rename: "login-redirect",
			work: func(t *testing.T, checkout, _ string) context.Context {
				write(t, checkout, "work.txt", "work\n")
				return t.Context()
			},
		},
		{
			name:              "a renamed branch the checkout still calls by its old name",
			rename:            "login-redirect",
			oldNameInCheckout: true,
			work: func(t *testing.T, checkout, _ string) context.Context {
				write(t, checkout, "work.txt", "work\n")
				return t.Context()
			},
		},
		{
			name:   "a renamed branch that lacks the work",
			rename: "login-redirect",
			work: func(t *testing.T, checkout, repo string) context.Context {
				runCheckoutGit(t, repo, "config", boundKey, "20000")
				commitRandom(t, checkout, "big.bin", 100_000)
				return t.Context()
			},
			kept: "which holds work its branch lacks",
		},
		{
			name: "a stash",
			work: func(t *testing.T, checkout, _ string) context.Context {
				write(t, checkout, "file.txt", "parked\n")
				runCheckoutGit(t, checkout, append(agent, "stash", "-q")...)
				return t.Context()
			},
			kept: `a stash ("stash@{0}")`,
		},
		{
			name: "another local branch",
			work: func(t *testing.T, checkout, _ string) context.Context {
				branch := runCheckoutGit(t, checkout, "rev-parse", "--abbrev-ref", "HEAD")
				runCheckoutGit(t, checkout, "checkout", "-q", "-b", "side")
				commitRandom(t, checkout, "side.bin", 100)
				runCheckoutGit(t, checkout, "checkout", "-q", branch)
				return t.Context()
			},
			kept: `local branch "side"`,
		},
		{
			name: "a linked worktree",
			work: func(t *testing.T, checkout, _ string) context.Context {
				runCheckoutGit(t, checkout, "worktree", "add", "-q", "--detach", "wt")
				write(t, filepath.Join(checkout, "wt"), "draft.txt", "not committed\n")
				return t.Context()
			},
			kept: `linked worktree "wt" has uncommitted files`,
		},
		{
			name: "a linked worktree named like the server's prefix",
			work: func(t *testing.T, checkout, _ string) context.Context {
				runCheckoutGit(t, checkout, "worktree", "add", "-q", "--detach", "gitengine: draft")
				write(t, filepath.Join(checkout, "gitengine: draft"), "draft.txt", "not committed\n")
				return t.Context()
			},
			kept: `linked worktree "gitengine: draft" has uncommitted files`,
		},
		{
			name: "a rebase in progress",
			work: func(t *testing.T, checkout, _ string) context.Context {
				branch := runCheckoutGit(t, checkout, "rev-parse", "--abbrev-ref", "HEAD")
				runCheckoutGit(t, checkout, "checkout", "-q", "-b", "upstream")
				write(t, checkout, "file.txt", "theirs\n")
				runCheckoutGit(t, checkout, append(agent, "commit", "-q", "-am", "theirs")...)
				runCheckoutGit(t, checkout, "checkout", "-q", branch)
				write(t, checkout, "file.txt", "ours\n")
				runCheckoutGit(t, checkout, append(agent, "commit", "-q", "-am", "ours")...)
				cmd := exec.Command("git", append(agent, "rebase", "upstream")...)
				cmd.Dir = checkout
				cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
				if out, err := cmd.CombinedOutput(); err == nil {
					t.Fatalf("the rebase did not stop at its conflict:\n%s", out)
				}
				return t.Context()
			},
			kept: `"a rebase" is in progress`,
		},
		{
			name: "a nested repository with its own commit",
			work: func(t *testing.T, checkout, _ string) context.Context {
				lib := filepath.Join(checkout, "vendor", "lib")
				if err := os.MkdirAll(lib, 0o755); err != nil {
					t.Fatal(err)
				}
				runCheckoutGit(t, lib, "init", "-q")
				write(t, lib, "a.txt", "patched\n")
				runCheckoutGit(t, lib, "add", "a.txt")
				runCheckoutGit(t, lib, append(agent, "commit", "-q", "-m", "patch")...)
				return t.Context()
			},
			kept: `nested repository "vendor/lib"`,
		},
		{
			name: "a submodule with uncommitted edits",
			work: func(t *testing.T, checkout, _ string) context.Context {
				upstream := t.TempDir()
				runCheckoutGit(t, upstream, "init", "-q")
				write(t, upstream, "a.txt", "upstream\n")
				runCheckoutGit(t, upstream, "add", "a.txt")
				runCheckoutGit(t, upstream, append(agent, "commit", "-q", "-m", "upstream")...)
				runCheckoutGit(t, checkout, append(agent, "-c", "protocol.file.allow=always", "submodule", "add", "-q", upstream, "lib")...)
				runCheckoutGit(t, checkout, append(agent, "commit", "-q", "-m", "add lib")...)
				write(t, filepath.Join(checkout, "lib"), "a.txt", "edited\n")
				return t.Context()
			},
			kept: `nested repository "lib"`,
		},
		{
			name: "a submodule never checked out",
			work: func(t *testing.T, checkout, _ string) context.Context {
				upstream := t.TempDir()
				runCheckoutGit(t, upstream, "init", "-q")
				write(t, upstream, "a.txt", "upstream\n")
				runCheckoutGit(t, upstream, "add", "a.txt")
				runCheckoutGit(t, upstream, append(agent, "commit", "-q", "-m", "upstream")...)
				runCheckoutGit(t, checkout, append(agent, "-c", "protocol.file.allow=always", "submodule", "add", "-q", upstream, "lib")...)
				runCheckoutGit(t, checkout, "submodule", "deinit", "-q", "-f", "lib")
				write(t, checkout, "work.txt", "work\n")
				return t.Context()
			},
		},
		{
			name: "a submodule checked out by a setup step, untouched",
			seed: submoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				write(t, checkout, "work.txt", "work\n")
				return t.Context()
			},
		},
		{
			name: "a submodule with a commit of its own",
			seed: submoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				lib := filepath.Join(checkout, "lib")
				write(t, lib, "a.txt", "mine\n")
				runCheckoutGit(t, lib, append(agent, "commit", "-q", "-am", "mine")...)
				return t.Context()
			},
			kept: `nested repository "lib" holds commits that are not on its remote`,
		},
		{
			name: "a submodule with a staged change",
			seed: submoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				lib := filepath.Join(checkout, "lib")
				write(t, lib, "a.txt", "staged\n")
				runCheckoutGit(t, lib, "add", "a.txt")
				return t.Context()
			},
			kept: `nested repository "lib" holds uncommitted changes`,
		},
		{
			name: "a submodule with an untracked file",
			seed: submoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				write(t, filepath.Join(checkout, "lib"), "new.txt", "new\n")
				return t.Context()
			},
			kept: `nested repository "lib" holds uncommitted changes`,
		},
		{
			name: "a submodule of a submodule, both untouched",
			seed: nestedSubmoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				write(t, checkout, "work.txt", "work\n")
				return t.Context()
			},
		},
		{
			name: "a submodule of a submodule with uncommitted edits",
			seed: nestedSubmoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				write(t, filepath.Join(checkout, "lib", "inner"), "a.txt", "edited\n")
				return t.Context()
			},
			kept: `nested repository "lib/inner" holds uncommitted changes`,
		},
		{
			// Deleted: a session forging this ref could as well delete the commit.
			name: "a submodule commit a hand-written remote-tracking ref names",
			seed: submoduleOnMain,
			work: func(t *testing.T, checkout, _ string) context.Context {
				setUp(t, checkout)
				lib := filepath.Join(checkout, "lib")
				write(t, lib, "a.txt", "mine\n")
				runCheckoutGit(t, lib, append(agent, "commit", "-q", "-am", "mine")...)
				runCheckoutGit(t, lib, "update-ref", "refs/remotes/origin/mine", "HEAD")
				return t.Context()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, repo := boundEngine(t)
			if tc.seed != nil {
				tc.seed(t, repo)
			}
			checkout, branch, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.rename != "" {
				var inCheckout func(old, renamed string) error
				if !tc.oldNameInCheckout {
					inCheckout = func(old, renamed string) error {
						runCheckoutGit(t, checkout, "branch", "-m", old, renamed)
						return nil
					}
				}
				if branch, err = e.RenameRunBranch(t.Context(), "run1", domain.DefaultBranchPrefix, tc.rename, false, inCheckout); err != nil {
					t.Fatal(err)
				}
			}
			ctx := tc.work(t, checkout, repo)
			err = endCheckout(t, e, ctx, "run1")
			_, statErr := os.Stat(checkout)
			if tc.kept == "" {
				if err != nil || !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("removal = %v with the checkout's stat %v; want it gone", err, statErr)
				}
				if msg := runCheckoutGit(t, repo, "log", "-1", "--format=%s", branch); msg != "wip: a task" {
					t.Fatalf("%s ends at %q, want the final commit", branch, msg)
				}
				return
			}
			if !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), tc.kept) || statErr != nil {
				t.Fatalf("removal = %v with the checkout's stat %v; want it kept, naming %q", err, statErr, tc.kept)
			}
			if f := FinalFailures(err); len(f) != 1 || f[0].Outcome != domain.PublishCheckoutKept || f[0].Branch != branch ||
				f[0].Failure == "" || strings.HasPrefix(f[0].Failure, "gitengine: ") || strings.Contains(f[0].Failure, ": gitengine: ") ||
				strings.Contains(f[0].Failure, "keep the checkout of session") || tc.kept != ErrCheckoutKept.Error() && !strings.Contains(f[0].Failure, tc.kept) {
				t.Fatalf("kept checkouts = %+v, want run1's on %s, with why in a person's words", f, branch)
			}
			if err = e.DiscardRunCheckout(t.Context(), "run1"); err != nil {
				t.Fatal(err)
			}
			if _, statErr = os.Stat(checkout); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("the discarded checkout is still there: %v", statErr)
			}
		})
	}
}

func TestMissingSessionBranchKeepsTheLocalBranchReason(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "removed", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "switch", "-c", "side")
	tip := commitRandom(t, checkout, "draft", 20)
	runCheckoutGit(t, checkout, "switch", branch)
	runCheckoutGit(t, repo, "update-ref", "-d", "refs/heads/"+branch)
	if err = e.CheckUncarried(ctx, "run1"); err != nil {
		t.Fatalf("a missing publish log stopped checkout cleanup: %v", err)
	}
	err = e.RemoveRunCheckout(ctx, "run1")
	if !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), `local branch "side" at `+tip) {
		t.Fatalf("checkout removal = %v, want the local branch and its commit", err)
	}
}

func TestCheckoutAfterSwitchingBranches(t *testing.T) {
	for _, tc := range []struct {
		name string
		kept string
	}{
		{"squash followed by another change to the same file", ""},
		{"session named after first publish", ""},
		{"replacement conceals an unmerged file", "local branch"},
		{"not merged", "local branch"},
		{"empty change", "local branch"},
		{"never published by this session", "local branch"},
		{"another local commit", "local branch"},
		{"stash too", "a stash"},
		{"base rewritten after close check", "local branch"},
		{"cannot save original", "save the session's earlier commits"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			e, _, repo := boundEngine(t)
			checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "preview", "")
			if err != nil {
				t.Fatal(err)
			}
			git := func(args ...string) string {
				t.Helper()
				return runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), args...)...)
			}
			base := git("rev-parse", "HEAD")
			if tc.name == "empty change" {
				git("commit", "--allow-empty", "-m", "checkpoint")
			} else {
				commitRandom(t, checkout, "preview", 20)
				commitRandom(t, checkout, "fix", 20)
			}
			old := git("rev-parse", "HEAD")
			if tc.name == "never published by this session" {
				// The objects are even in the workspace, but not from this session.
				git("push", repo, "HEAD:refs/heads/temp")
				runCheckoutGit(t, repo, "update-ref", "-d", "refs/heads/temp")
			} else if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
				t.Fatal(err)
			}
			if tc.name == "session named after first publish" {
				branch, err = e.RenameRunBranch(ctx, "run1", domain.DefaultBranchPrefix, "new-name", false, func(old, renamed string) error {
					git("branch", "-m", old, renamed)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			git("switch", "-c", "port-controls", base)
			if tc.name != "not merged" && tc.name != "empty change" {
				git("merge", "--squash", branch)
				if tc.name == "replacement conceals an unmerged file" {
					git("rm", "-f", "fix")
				}
				git("commit", "-m", "squash preview")
				if tc.name == "replacement conceals an unmerged file" {
					git("push", repo, "HEAD:refs/replace/"+old)
				}
				commitRandom(t, checkout, "preview", 40)
				git("push", repo, "HEAD:main")
			}
			switch tc.name {
			case "another local commit":
				git("switch", branch)
				commitRandom(t, checkout, "draft", 20)
				git("switch", "port-controls")
			case "stash too":
				git("rm", "fix")
				git("stash")
			case "base rewritten after close check":
				if landed, checkErr := e.Landed(ctx, "ws1", "main", old); !landed || checkErr != nil {
					t.Fatalf("close check = %v, %v", landed, checkErr)
				}
				runCheckoutGit(t, repo, "update-ref", "refs/heads/main", base)
			case "cannot save original":
				runCheckoutGit(t, repo, "update-ref", "refs/aether/landed/run1", base)
			}
			latest := commitRandom(t, checkout, "ports", 20)
			err = endCheckout(t, e, ctx, "run1")
			if got := runCheckoutGit(t, repo, "rev-parse", branch); got != latest {
				t.Fatalf("workspace branch = %s, want second tip %s", got, latest)
			}
			_, statErr := os.Stat(checkout)
			if tc.kept != "" {
				if !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), tc.kept) || statErr != nil {
					t.Fatalf("removal = %v, stat = %v; want kept for %q", err, statErr, tc.kept)
				}
				if tc.name == "stash too" && strings.Contains(err.Error(), "local branch") {
					t.Fatalf("an already saved branch still asks for attention: %v", err)
				}
				return
			}
			if err != nil || !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("removal = %v, stat = %v; want checkout gone", err, statErr)
			}
			runCheckoutGit(t, repo, "reflog", "expire", "--expire=now", "--all")
			runCheckoutGit(t, repo, "gc", "--prune=now")
			if got := runCheckoutGit(t, repo, "log", "-2", "--format=%s", old); got != "fix\npreview" {
				t.Fatalf("original history after gc = %q", got)
			}
		})
	}
}

// A check that could not run keeps the checkout for the check's failure as
// a person reads it, without the server's steps before it.
func TestACheckThatDidNotRunKeepsItsFailureReadable(t *testing.T) {
	e := &Engine{cfg: Config{CheckoutsDir: t.TempDir()}}
	cut := fmt.Errorf("gitengine: %w: file .git/objects/3d/aa is cut short", ErrObjectsRefused)
	if err := e.recordUncarried("run1", nil, fmt.Errorf("gitengine: checkout reader of session run1: gitengine: read checkout objects/3d: %w", cut)); err != nil {
		t.Fatal(err)
	}
	want := "it holds work a commit cannot carry: the check for work a commit cannot carry did not run: the server refused an object of the checkout: file .git/objects/3d/aa is cut short"
	if got := ReasonText(e.keptMarks("run1")); got != want {
		t.Fatalf("the checkout is kept for %q, want %q", got, want)
	}
}

// A check git cannot finish, here over a FIFO named .gitignore that no one
// writes, ends at its deadline with its git, and keeps the checkout as a
// check that did not finish in time.
func TestACheckCutShortAtItsDeadlineKeepsTheCheckout(t *testing.T) {
	for _, tc := range []struct {
		name string
		// repo makes in checkout the folder whose files the check reads.
		repo func(t *testing.T, checkout string) string
	}{
		{
			name: "a linked worktree",
			repo: func(t *testing.T, checkout string) string {
				runCheckoutGit(t, checkout, "worktree", "add", "-q", "--detach", "wt")
				return filepath.Join(checkout, "wt")
			},
		},
		{
			name: "a nested repository",
			repo: func(t *testing.T, checkout string) string {
				lib := filepath.Join(checkout, "vendor", "lib")
				if err := os.MkdirAll(lib, 0o755); err != nil {
					t.Fatal(err)
				}
				runCheckoutGit(t, lib, "init", "-q")
				runCheckoutGit(t, lib, append(strings.Fields(testAuthor), "commit", "-q", "--allow-empty", "-m", "patch")...)
				runCheckoutGit(t, checkout, "add", "vendor/lib")
				return lib
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _ := boundEngine(t)
			checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
			if err != nil {
				t.Fatal(err)
			}
			dir := tc.repo(t, checkout)
			if err = makeFIFO(filepath.Join(dir, ".gitignore")); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			start := time.Now()
			if err = e.CheckUncarried(ctx, "run1"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Minute {
				t.Fatalf("check = %v after %s, want it cut at its deadline", err, time.Since(start))
			}
			if left := processesNaming(t, dir); len(left) > 0 {
				t.Fatalf("git still runs over %s: %q", dir, left)
			}
			err = e.RemoveRunCheckout(context.WithoutCancel(t.Context()), "run1")
			if _, statErr := os.Stat(checkout); !errors.Is(err, ErrCheckoutKept) || statErr != nil ||
				!strings.Contains(err.Error(), "the check for work a commit cannot carry did not finish in time") {
				t.Fatalf("removal = %v with the checkout's stat %v; want it kept, the check not finished in time", err, statErr)
			}
		})
	}
}

// processesNaming lists the command lines that name dir.
func processesNaming(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, f := range files {
		if line, readErr := os.ReadFile(f); readErr == nil && strings.Contains(string(line), dir) {
			found = append(found, strings.ReplaceAll(string(line), "\x00", " "))
		}
	}
	return found
}

// A session that runs again starts with no reason to keep its checkout: the
// next end looks again.
func TestADiffWatchForgetsWhyTheCheckoutWasKept(t *testing.T) {
	e, _, _ := boundEngine(t)
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "checkout", "-q", "-b", "side")
	commitRandom(t, checkout, "side.bin", 100)
	runCheckoutGit(t, checkout, "checkout", "-q", "-")
	if err = e.CheckUncarried(t.Context(), "run1"); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(store, uncarriedFile)); err != nil {
		t.Fatalf("no record of the side branch: %v", err)
	}
	if err = e.StartDiffWatch(t.Context(), "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	e.StopDiffWatch("run1")
	if _, err = os.Stat(filepath.Join(store, uncarriedFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the record outlived the session's start: %v", err)
	}
}

// A guest older than the check keeps the checkout, says why, and tells the
// caller so it can boot the VM on the current guest.
func TestAGuestTooOldForTheCheckKeepsTheCheckout(t *testing.T) {
	r := newBaseReceiveServing(t, func(checkout string) guestpb.GitServer { return packingGuest{checkout: checkout} })
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	checkout, err := r.e.checkoutPath(baseRun)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = r.e.CheckUncarried(t.Context(), baseRun); !errors.Is(err, guest.ErrGuestCheckOutdated) {
		t.Fatalf("check through a guest without the call = %v, want %v", err, guest.ErrGuestCheckOutdated)
	}
	if kept := r.e.keptMarks(baseRun); kept == nil || !strings.Contains(kept.Error(), guest.ErrGuestCheckOutdated.Error()) {
		t.Fatalf("the reason to keep the checkout = %v, want the guest's age", kept)
	}
}
