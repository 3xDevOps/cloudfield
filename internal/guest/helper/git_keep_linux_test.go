package helper

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

// The work a session VM's checkout holds goes on branches after the VM is
// gone, from the copy made while it ran, and the disk then goes by the
// usual rule. The copy itself changes neither why the disk is kept nor what
// a next disk restores. With no copy, or one a resume made old, the keep is
// refused and the disk stays.
func TestAVMCheckoutsWorkIsKeptFromTheCopyOfItsEnd(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := os.WriteFile(filepath.Join(p.checkout, "stashed.txt"), []byte("parked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "stash", "push", "--quiet", "--include-untracked", "-m", "parked")
	stash := runGit(t, p.checkout, "rev-parse", "stash@{0}")
	wt := filepath.Join(t.TempDir(), "wt")
	runGit(t, p.checkout, "worktree", "add", "--quiet", "--detach", wt)
	runGit(t, wt, "commit", "--quiet", "--allow-empty", "-m", "reviewed")
	reviewed := runGit(t, wt, "rev-parse", "HEAD")
	if _, err := p.host.CommitAll(ctx, testRun, "wip: a task", removalAuthor, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if err := p.host.CheckUncarried(ctx, testRun); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(when string) {
		t.Helper()
		p.gone.Store(true)
		defer p.gone.Store(false)
		if _, err := p.host.KeepWork(ctx, testRun); !errors.Is(err, gitengine.ErrNoKeptCopy) {
			t.Fatalf("KeepWork %s = %v, want %v", when, err, gitengine.ErrNoKeptCopy)
		}
		if err := p.host.KeepRefusal(testRun); !errors.Is(err, gitengine.ErrNoKeptCopy) {
			t.Fatalf("KeepRefusal %s = %v, want %v", when, err, gitengine.ErrNoKeptCopy)
		}
		if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), "a stash") {
			t.Fatalf("removal %s = %v, want the disk kept for its stash", when, err)
		}
	}
	check()
	refused("with no copy")
	if err := p.host.CopyUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	check()
	refused("after a check newer than the copy")
	if err := p.host.CopyUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	// The pair's disk is a folder of the test: a reopen looks for its file.
	if err := os.WriteFile(filepath.Join(p.hostDisk(), "disk.qcow2"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: testRun, WorkspaceID: testWorkspace, Branch: p.branch, BaseBranch: "main", BaseCommit: p.base}
	if reopened, err := p.host.ReopenRunCheckout(ctx, &run, nil, false, false, ""); err != nil || reopened[0].How != gitengine.ReopenReused {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the kept disk taken up", reopened, err)
	}
	refused("after a resume took the disk up")

	if err := p.host.CopyUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if err := p.host.KeepRefusal(testRun); err != nil {
		t.Fatalf("KeepRefusal with a copy = %v", err)
	}
	if _, err := p.host.KeepWork(ctx, testRun); !errors.Is(err, gitengine.ErrVMRunning) {
		t.Fatalf("KeepWork while the VM runs = %v, want %v", err, gitengine.ErrVMRunning)
	}
	p.gone.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Fatalf("removal with a copy and no keep = %v, want the disk kept", err)
	}
	made, err := p.host.KeepWork(ctx, testRun)
	if err != nil {
		t.Fatal(err)
	}
	root := gitengine.KeptBranchRoot + string(testRun) + "/"
	if len(made) != 2 || runGit(t, p.repo, "rev-parse", root+"stash/0") != stash || runGit(t, p.repo, "rev-parse", root+"worktree/wt") != reviewed {
		t.Fatalf("KeepWork = %+v, want the stash and the worktree's commit on branches", made)
	}
	if got := runGit(t, p.repo, "show", root+"stash/0^3:stashed.txt"); got != "parked" {
		t.Fatalf("the stash's branch holds %q of its untracked file", got)
	}
	if err = p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("removal once the work is on branches: %v", err)
	}
	if _, err = os.Stat(p.hostDisk()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the disk's stat = %v, want it gone", err)
	}
}
