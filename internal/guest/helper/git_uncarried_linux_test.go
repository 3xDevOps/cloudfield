package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// TestAVMCheckoutIsDeletedOnlyWhenRuleFivePasses ends a VM session as the
// end job does, with the guest's Uncarried call as the check, and removes
// the checkout disk once the VM is gone.
func TestAVMCheckoutIsDeletedOnlyWhenRuleFivePasses(t *testing.T) {
	write := func(t *testing.T, dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// submodule adds to the fork point a submodule lib at the first of its
	// upstream's two commits, packed as a fetch packs them.
	submodule := func(t *testing.T, dir string) {
		t.Helper()
		upstream := t.TempDir()
		runGit(t, upstream, "init", "-q")
		for _, content := range []string{"one\n", "two\n"} {
			write(t, upstream, "a.txt", content)
			runGit(t, upstream, "add", "a.txt")
			runGit(t, upstream, "commit", "-q", "-m", content)
		}
		runGit(t, upstream, "repack", "-adq")
		runGit(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", upstream, "lib")
		runGit(t, filepath.Join(dir, "lib"), "checkout", "-q", "HEAD~1")
	}
	// setUp runs what a workspace's setup script runs for submodules.
	setUp := func(t *testing.T, p *gitPair) {
		t.Helper()
		runGit(t, p.checkout, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	}
	for _, tc := range []struct {
		name string
		// seed, when set, adds to the fork point.
		seed func(t *testing.T, dir string)
		work func(t *testing.T, p *gitPair)
		// kept is what the removal's error names, "" when the disk goes.
		kept string
	}{
		{
			name: "clean and published",
			work: func(t *testing.T, p *gitPair) { write(t, p.checkout, "work.txt", "work\n") },
		},
		{
			name: "a stash",
			work: func(t *testing.T, p *gitPair) {
				write(t, p.checkout, "README", "parked\n")
				runGit(t, p.checkout, "stash", "-q")
			},
			kept: `a stash ("stash@{0}")`,
		},
		{
			name: "the published branch after a squash and a switch",
			work: func(t *testing.T, p *gitPair) {
				runGit(t, p.repo, "config", "core.logAllRefUpdates", "true")
				commitRandomIn(t, p.checkout, "preview", 100)
				if _, err := p.host.PublishRunBranch(testContext(t), testRun); err != nil {
					t.Fatal(err)
				}
				runGit(t, p.checkout, "checkout", "-q", "-b", "ports", p.base)
				runGit(t, p.checkout, "merge", "--squash", p.branch)
				runGit(t, p.checkout, "commit", "-m", "squash preview")
				runGit(t, p.checkout, "push", p.repo, "HEAD:main")
				write(t, p.checkout, "ports", "new work\n")
			},
		},
		{
			name: "another local branch",
			work: func(t *testing.T, p *gitPair) {
				runGit(t, p.checkout, "checkout", "-q", "-b", "side")
				commitRandomIn(t, p.checkout, "side.bin", 100)
				runGit(t, p.checkout, "checkout", "-q", p.branch)
				write(t, p.checkout, "work.txt", "work\n")
			},
		},
		{
			name: "a linked worktree",
			work: func(t *testing.T, p *gitPair) {
				runGit(t, p.checkout, "worktree", "add", "-q", "--detach", "wt")
				write(t, filepath.Join(p.checkout, "wt"), "draft.txt", "not committed\n")
			},
			kept: `linked worktree "wt" has uncommitted files`,
		},
		{
			name: "a nested repository with its own commit",
			work: func(t *testing.T, p *gitPair) {
				lib := filepath.Join(p.checkout, "vendor", "lib")
				if err := os.MkdirAll(lib, 0o755); err != nil {
					t.Fatal(err)
				}
				runGit(t, lib, "init", "-q")
				write(t, lib, "a.txt", "patched\n")
				runGit(t, lib, "add", "a.txt")
				runGit(t, lib, "commit", "-q", "-m", "patch")
			},
			kept: `nested repository "vendor/lib"`,
		},
		{
			name: "a submodule checked out by a setup step, untouched",
			seed: submodule,
			work: func(t *testing.T, p *gitPair) {
				setUp(t, p)
				write(t, p.checkout, "work.txt", "work\n")
			},
		},
		{
			name: "a submodule with a commit of its own",
			seed: submodule,
			work: func(t *testing.T, p *gitPair) {
				setUp(t, p)
				write(t, filepath.Join(p.checkout, "lib"), "a.txt", "mine\n")
				runGit(t, filepath.Join(p.checkout, "lib"), "commit", "-q", "-am", "mine")
			},
			kept: `nested repository "lib" holds commits that are not on its remote`,
		},
		{
			name: "a submodule with uncommitted edits",
			seed: submodule,
			work: func(t *testing.T, p *gitPair) {
				setUp(t, p)
				write(t, filepath.Join(p.checkout, "lib"), "a.txt", "edited\n")
			},
			kept: `nested repository "lib" holds uncommitted changes`,
		},
		{
			name: "a submodule with a staged change",
			seed: submodule,
			work: func(t *testing.T, p *gitPair) {
				setUp(t, p)
				write(t, filepath.Join(p.checkout, "lib"), "a.txt", "staged\n")
				runGit(t, filepath.Join(p.checkout, "lib"), "add", "a.txt")
			},
			kept: `nested repository "lib" holds uncommitted changes`,
		},
		{
			// Deleted: a session forging this ref could as well delete the commit.
			name: "a submodule commit a hand-written remote-tracking ref names",
			seed: submodule,
			work: func(t *testing.T, p *gitPair) {
				setUp(t, p)
				lib := filepath.Join(p.checkout, "lib")
				write(t, lib, "a.txt", "mine\n")
				runGit(t, lib, "commit", "-q", "-am", "mine")
				runGit(t, lib, "update-ref", "refs/remotes/origin/mine", "HEAD")
			},
		},
		{
			name: "a VM that will not boot",
			work: func(t *testing.T, p *gitPair) { p.down.Store(true) },
			kept: "the check for work a commit cannot carry did not run",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seed func(string)
			if tc.seed != nil {
				seed = func(dir string) { tc.seed(t, dir) }
			}
			p := newGitPairOn(t, nil, seed)
			ctx := testContext(t)
			tc.work(t, p)
			_, _ = p.host.CommitAll(ctx, testRun, "wip: a task", removalAuthor, nil)
			_, _ = p.host.PublishRunBranch(ctx, testRun)
			_ = p.host.CheckUncarried(ctx, testRun)
			p.gone.Store(true)
			err := p.host.RemoveRunCheckout(context.WithoutCancel(ctx), testRun)
			_, statErr := os.Stat(p.hostDisk())
			if tc.kept == "" {
				if err != nil || !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("removal = %v with the disk's stat %v; want it gone", err, statErr)
				}
				if msg := runGitQuiet(p.repo, "log", "-1", "--format=%s", p.branch); msg != "wip: a task" {
					t.Fatalf("%s ends at %q, want the final commit", p.branch, msg)
				}
				return
			}
			if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), tc.kept) || statErr != nil {
				t.Fatalf("removal = %v with the disk's stat %v; want it kept, naming %q", err, statErr, tc.kept)
			}
		})
	}
}

func TestVMSavedBranchAfterDiskRemoval(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	runGit(t, p.checkout, "switch", "--orphan", "assets")
	tip := commitRandomIn(t, p.checkout, "preview.bin", 100000)
	runGit(t, p.checkout, "switch", p.branch)
	runGit(t, p.repo, "config", "receive.maxInputSize", "20000")
	if err := p.host.CheckUncarried(ctx, testRun); err == nil {
		t.Fatal("saved a VM branch over the workspace bound")
	}
	if got, err := p.host.SavedBranches(ctx, testWorkspace, testRun); err != nil || len(got) != 0 {
		t.Fatalf("failed save = %+v, %v", got, err)
	}
	runGit(t, p.repo, "config", "receive.maxInputSize", "1m")
	if _, err := p.host.CommitAll(ctx, testRun, "wip: a task", removalAuthor, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	got, err := p.host.SavedBranches(ctx, testWorkspace, testRun)
	if err != nil || len(got) != 1 || got[0].Branch != "assets" || got[0].Commit != tip {
		t.Fatalf("saved VM branches = %+v, %v", got, err)
	}
	if err = p.host.RestoreBranch(ctx, testWorkspace, testRun, got[0], "images"); err != nil {
		t.Fatal(err)
	}
	if size := runGit(t, p.repo, "cat-file", "-s", "images:preview.bin"); size != "100000" {
		t.Fatalf("recovered image size = %s", size)
	}
}

// uncarriedReturns is the git service, saying when its Uncarried returns.
type uncarriedReturns struct {
	*gitService
	returned chan struct{}
}

func (g uncarriedReturns) Uncarried(ctx context.Context, req *guestpb.UncarriedRequest) (*guestpb.UncarriedReply, error) {
	defer close(g.returned)
	return g.gitService.Uncarried(ctx, req)
}

// The guest's check ends with its call: cut at its deadline, here over a
// FIFO named .gitignore that no one writes, its git stops and its handler
// returns, and the checkout is kept as a check that did not finish in time.
func TestAGuestCheckEndsWithItsCall(t *testing.T) {
	returned := make(chan struct{})
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { return uncarriedReturns{real, returned} })
	runGit(t, p.checkout, "worktree", "add", "-q", "--detach", "wt")
	if err := syscall.Mkfifo(filepath.Join(p.checkout, "wt", ".gitignore"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.host.CheckUncarried(ctx, testRun); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("check = %v, want it cut at its deadline", err)
	}
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("the guest's check still runs half a minute after its call ended")
	}
	p.gone.Store(true)
	err := p.host.RemoveRunCheckout(context.WithoutCancel(testContext(t)), testRun)
	if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), "the check for work a commit cannot carry did not finish in time") {
		t.Fatalf("removal = %v; want the disk kept, the check not finished in time", err)
	}
}

// What the guest lists leaves out what its HEAD holds: a branch at an
// earlier commit and a clean linked worktree at HEAD.
func TestUncarriedLeavesOutWhatHeadHolds(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	runGit(t, p.checkout, "branch", "earlier")
	commitRandomIn(t, p.checkout, "later.bin", 100)
	runGit(t, p.checkout, "worktree", "add", "-q", "--detach", "wt")
	found, err := p.git.engine.ListUncarried(ctx, testRun)
	if err != nil || len(found) != 0 {
		t.Fatalf("ListUncarried = %+v, %v; want nothing", found, err)
	}
}

// Once the runtime no longer has the VM, as after the end deletes it, a
// check finds nothing to ask and leaves what the last one recorded.
func TestAGoneVMKeepsWhatItsLastCheckFound(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	runGit(t, p.checkout, "rm", "README")
	runGit(t, p.checkout, "stash")
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatalf("check of a gone VM = %v, want nothing to do", err)
	}
	err := p.host.RemoveRunCheckout(ctx, testRun)
	if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), "a stash") {
		t.Fatalf("removal = %v, want the disk kept for the stash", err)
	}
}
