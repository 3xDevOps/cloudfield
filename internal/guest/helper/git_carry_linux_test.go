package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// pairCarriesGitWork has the server engine of the next gitPair carry git
// work.
var pairCarriesGitWork bool

// A session VM's stashes, local tag and other ref leave with its disk and
// are on the disk its next VM boots, in the same order, once and not again
// at a second boot.
func TestAVMCheckoutsGitWorkIsCarriedToItsNextDisk(t *testing.T) {
	pairCarriesGitWork = true
	t.Cleanup(func() { pairCarriesGitWork = false })
	p := newGitPair(t, nil)
	ctx := testContext(t)
	for _, name := range []string{"older", "middle", "newer"} {
		if err := os.WriteFile(filepath.Join(p.checkout, "stashed.txt"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, p.checkout, "stash", "push", "--quiet", "--include-untracked", "-m", name)
	}
	older := runGit(t, p.checkout, "rev-parse", "stash@{2}")
	middle, newer := runGit(t, p.checkout, "rev-parse", "stash@{1}"), runGit(t, p.checkout, "rev-parse", "stash@{0}")
	runGit(t, p.checkout, "tag", "-a", "-m", "local", "local")
	tag := runGit(t, p.checkout, "rev-parse", "refs/tags/local")
	runGit(t, p.checkout, "update-ref", "refs/custom/thing", p.base)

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
	if err := p.host.RemoveRunCheckout(context.WithoutCancel(ctx), testRun); err != nil {
		t.Fatalf("the disk was kept though its git work was carried: %v", err)
	}
	if _, err := os.Stat(p.hostDisk()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the disk's stat = %v, want it gone", err)
	}

	disk, client := p.reopenCarried(t, ctx)
	for boot := range 3 {
		if err := p.host.RestoreVMCheckoutCarry(ctx, testRun, client); err != nil {
			t.Fatalf("boot %d: %v", boot, err)
		}
		if got := runGit(t, disk, "stash", "list", "--format=%H"); got != newer+"\n"+middle+"\n"+older {
			t.Fatalf("boot %d: stash list = %q, want newest first", boot, got)
		}
		if got := runGit(t, disk, "rev-parse", "refs/tags/local", "refs/custom/thing"); got != tag+"\n"+p.base {
			t.Fatalf("boot %d: the tag and the other ref = %q", boot, got)
		}
		if boot == 0 {
			// Reproduce an interrupted restore after storing the oldest stash.
			runGit(t, disk, "stash", "drop", "--quiet")
			runGit(t, disk, "stash", "drop", "--quiet")
		}
	}
	runGit(t, disk, "fsck", "--connectivity-only", "--no-dangling")
}

func (p *gitPair) reopenCarried(t *testing.T, ctx context.Context) (string, *guest.Git) {
	t.Helper()
	root := filepath.Dir(filepath.Dir(p.repo))
	disk := filepath.Join(t.TempDir(), string(testRun))
	runGit(t, root, "clone", "--quiet", "--no-hardlinks", "--no-checkout", p.repo, disk)
	runGit(t, disk, "checkout", "--quiet", "-b", gitengine.PreparedBranch, p.base)
	run := domain.Run{ID: testRun, WorkspaceID: testWorkspace, Branch: p.branch, BaseBranch: "main", BaseCommit: p.base}
	if _, err := p.host.ReopenRunCheckout(ctx, &run, nil, false, false, ""); err != nil {
		t.Fatal(err)
	}
	id, ok, err := p.host.VMCheckout(testRun, os.Getuid(), os.Getgid())
	if err != nil || !ok {
		t.Fatalf("VMCheckout = %+v, %v, %v", id, ok, err)
	}
	p.gone.Store(false)
	p.stop()
	p.guestDir = filepath.Dir(disk)
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: disk}})
	client, err := guest.DialGit(p.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err = p.host.InstallVMCheckoutHead(ctx, testRun, client); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Setup(ctx, []guest.Checkout{id}); err != nil {
		t.Fatal(err)
	}
	return disk, client
}

func TestVMReleaseRetriesTheOriginalIndex(t *testing.T) {
	checkVMReleaseIndex(t, false)
}

func TestVMReleaseAfterANewCommitUsesItsIndex(t *testing.T) {
	checkVMReleaseIndex(t, true)
}

func checkVMReleaseIndex(t *testing.T, newCommit bool) {
	t.Helper()
	pairCarriesGitWork = true
	t.Cleanup(func() { pairCarriesGitWork = false })
	p := newGitPair(t, nil)
	ctx := testContext(t)
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p.checkout, "README"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("staged")
	runGit(t, p.checkout, "add", "README")
	staged := runGit(t, p.checkout, "write-tree")
	write("unstaged")
	commit := func() {
		t.Helper()
		if _, err := p.host.CommitAll(ctx, testRun, "wip: a task", removalAuthor, nil); err != nil {
			t.Fatal(err)
		}
	}
	commit()
	if err := os.Rename(p.repo, p.repo+".offline"); err != nil {
		t.Fatal(err)
	}
	_, publishErr := p.host.PublishRunBranch(ctx, testRun)
	if err := os.Rename(p.repo+".offline", p.repo); err != nil {
		t.Fatal(err)
	}
	if publishErr == nil {
		t.Fatal("published without the repository")
	}
	want := "unstaged"
	if newCommit {
		want, staged = "later", ""
		write(want)
		runGit(t, p.checkout, "commit", "--quiet", "-am", "later work")
	}
	commit()
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if err := p.host.VerifyReleaseWork(ctx, &domain.Run{ID: testRun, WorkspaceID: testWorkspace}); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	disk, client := p.reopenCarried(t, ctx)
	if err := p.host.RestoreVMCheckoutCarry(ctx, testRun, client); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, disk, "show", "HEAD:README"); got != want {
		t.Fatalf("restored file = %q", got)
	}
	if got := runGit(t, disk, "for-each-ref", "--format=%(objectname)", "refs/carried/*/staged"); got != staged {
		t.Fatalf("restored staged tree = %q, want %q", got, staged)
	}
}
