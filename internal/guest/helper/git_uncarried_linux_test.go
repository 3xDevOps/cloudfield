package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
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
	for _, tc := range []struct {
		name string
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
			name: "another local branch",
			work: func(t *testing.T, p *gitPair) {
				runGit(t, p.checkout, "checkout", "-q", "-b", "side")
				commitRandomIn(t, p.checkout, "side.bin", 100)
				runGit(t, p.checkout, "checkout", "-q", p.branch)
			},
			kept: `local branch "side"`,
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
			name: "a VM that will not boot",
			work: func(t *testing.T, p *gitPair) { p.down.Store(true) },
			kept: "the check for work a commit cannot carry did not run",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newGitPair(t, nil)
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
	runGit(t, p.checkout, "checkout", "-q", "-b", "side")
	commitRandomIn(t, p.checkout, "side.bin", 100)
	runGit(t, p.checkout, "checkout", "-q", p.branch)
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatalf("check of a gone VM = %v, want nothing to do", err)
	}
	err := p.host.RemoveRunCheckout(ctx, testRun)
	if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), `local branch "side"`) {
		t.Fatalf("removal = %v, want the disk kept for the side branch", err)
	}
}
