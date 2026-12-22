package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
		if err := p.host.KeepRefusal(ctx, testRun); !errors.Is(err, gitengine.ErrNoKeptCopy) {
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
	if err := p.host.KeepRefusal(ctx, testRun); err != nil {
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

// submoduleOutsideTheCheckout leaves in the VM a linked worktree outside
// the checkout whose submodule lib, added on the workspace's main, is
// checked out; its git folder is in the checkout.
func submoduleOutsideTheCheckout(t *testing.T, server func(*gitService) guestpb.GitServer) (*gitPair, string) {
	t.Helper()
	lib := t.TempDir()
	runGit(t, lib, "init", "--quiet")
	runGit(t, lib, "commit", "--quiet", "--allow-empty", "-m", "lib")
	p := newGitPairOn(t, server, func(dir string) {
		runGit(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", lib, "lib")
	})
	wt := filepath.Join(t.TempDir(), "wt")
	runGit(t, p.checkout, "worktree", "add", "--quiet", "--detach", wt)
	runGit(t, wt, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
	return p, wt
}

// endVM does what the end of an attached subsession does while its VM runs,
// and then takes the VM away.
func (p *gitPair) endVM(t *testing.T) {
	t.Helper()
	ctx := testContext(t)
	if _, err := p.host.CommitAll(ctx, testRun, "wip: a task", removalAuthor, nil); err != nil {
		t.Fatal(err)
	}
	// One a member's push overtook is refused, as at a session's end.
	_, _ = p.host.PublishRunBranch(ctx, testRun)
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if err := p.host.CopyUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
}

// A commit that moves a submodule to one only the VM's disk holds keeps the
// disk, and a keep refuses it from the copy, as the notice to the parent
// says beforehand.
func TestAVMsNestedRepositoryKeepsItsDisk(t *testing.T) {
	p, wt := submoduleOutsideTheCheckout(t, nil)
	runGit(t, filepath.Join(wt, "lib"), "commit", "--quiet", "--allow-empty", "-m", "only here")
	runGit(t, wt, "commit", "--quiet", "-am", "move lib")
	p.endVM(t)
	ctx := testContext(t)
	_, keep := p.host.KeepWork(ctx, testRun)
	for what, err := range map[string]error{"KeepWork": keep, "KeepRefusal": p.host.KeepRefusal(ctx, testRun)} {
		if err == nil || !strings.Contains(err.Error(), `linked worktree "wt"`) || !strings.Contains(err.Error(), `"lib"`) {
			t.Errorf("%s = %v, want it refused with the worktree and lib named", what, err)
		}
	}
	if made := runGit(t, p.repo, "for-each-ref", "refs/heads/"+gitengine.KeptBranchRoot); made != "" {
		t.Errorf("a refused keep made %s", made)
	}
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Errorf("removal = %v, want the disk kept", err)
	}
}

// olderGuest answers as a guest from before it looked for nested
// repositories.
type olderGuest struct{ *gitService }

func (g olderGuest) Uncarried(ctx context.Context, req *guestpb.UncarriedRequest) (*guestpb.UncarriedReply, error) {
	reply, err := g.gitService.Uncarried(ctx, req)
	if err != nil {
		return nil, err
	}
	old := &guestpb.UncarriedReply{}
	for _, w := range reply.GetWork() {
		old.Work = append(old.Work, &guestpb.UncarriedWork{Kind: w.GetKind(), Name: w.GetName(), Commit: w.GetCommit()})
	}
	return old, nil
}

// A guest older than the server vouches for no linked worktree: one keeps
// the disk, and a keep refuses it with why.
func TestAnOlderGuestVouchesForNoLinkedWorktree(t *testing.T) {
	p, wt := submoduleOutsideTheCheckout(t, func(s *gitService) guestpb.GitServer { return olderGuest{s} })
	lib := filepath.Join(wt, "lib")
	runGit(t, lib, "switch", "--quiet", "-c", "side")
	runGit(t, lib, "commit", "--quiet", "--allow-empty", "-m", "only here")
	runGit(t, lib, "switch", "--quiet", "--detach", "side~1")
	runGit(t, wt, "commit", "--quiet", "--allow-empty", "-m", "reviewed")
	p.endVM(t)
	ctx := testContext(t)
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), `linked worktree "wt"`) {
		t.Fatalf("removal = %v, want the disk kept for the worktree", err)
	}
	if _, err := p.host.KeepWork(ctx, testRun); err == nil || !strings.Contains(err.Error(), "older than the server") {
		t.Fatalf("KeepWork = %v, want the older guest named", err)
	}
}

// A VM's HEAD its branch cannot take, since a member moved the branch, is
// put on a branch from what the VM sent, though the check found nothing
// else on the disk.
func TestAVMsDivergedHeadIsKept(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	head := p.commitWork(t, ctx)
	member := t.TempDir()
	runGit(t, member, "clone", "--quiet", "-b", "main", p.repo, ".")
	runGit(t, member, "commit", "--quiet", "--allow-empty", "-m", "member")
	runGit(t, member, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+p.branch)
	p.endVM(t)
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Fatalf("removal = %v, want the disk kept for its HEAD", err)
	}
	made, err := p.host.KeepWork(ctx, testRun)
	if err != nil || len(made) != 1 || made[0].Commit != head || runGit(t, p.repo, "rev-parse", gitengine.KeptBranchRoot+string(testRun)+"/head") != head {
		t.Fatalf("KeepWork = %+v, %v; want HEAD %s on a branch", made, err, head)
	}
	if err = p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("removal once HEAD is on a branch: %v", err)
	}
}

// A VM's checkout with nothing uncarried can still hold a nested
// repository's own work in a linked worktree at a commit its HEAD holds. A
// keep of the HEAD alone is refused for it, and the disk stays.
func TestAVMsHeadIsNotKeptWithoutANestedRepositorysWork(t *testing.T) {
	p, wt := submoduleOutsideTheCheckout(t, nil)
	ctx := testContext(t)
	lib := filepath.Join(wt, "lib")
	runGit(t, lib, "switch", "--quiet", "-c", "side")
	runGit(t, lib, "commit", "--quiet", "--allow-empty", "-m", "only here")
	runGit(t, lib, "switch", "--quiet", "--detach", "side~1")
	p.commitWork(t, ctx)
	member := t.TempDir()
	runGit(t, member, "clone", "--quiet", "-b", "main", p.repo, ".")
	runGit(t, member, "commit", "--quiet", "--allow-empty", "-m", "member")
	runGit(t, member, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+p.branch)
	p.endVM(t)
	_, keep := p.host.KeepWork(ctx, testRun)
	for what, err := range map[string]error{"KeepWork": keep, "KeepRefusal": p.host.KeepRefusal(ctx, testRun)} {
		if err == nil || !strings.Contains(err.Error(), `"lib"`) {
			t.Errorf("%s = %v, want it refused with lib named", what, err)
		}
	}
	if made := runGit(t, p.repo, "for-each-ref", "refs/heads/"+gitengine.KeptBranchRoot); made != "" {
		t.Errorf("a refused keep made %s", made)
	}
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Errorf("removal = %v, want the disk kept", err)
	}
}

// searchedReplies is the git service, counting the answers that say what a
// keep would lose.
type searchedReplies struct {
	*gitService
	searched *atomic.Int32
}

func (g searchedReplies) Uncarried(ctx context.Context, req *guestpb.UncarriedRequest) (*guestpb.UncarriedReply, error) {
	reply, err := g.gitService.Uncarried(ctx, req)
	if reply.GetUnkeptRead() {
		g.searched.Add(1)
	}
	return reply, err
}

// A VM's guest searches for what a keep would lose only when the server
// copies the work of an ending subsession for one, not at a check.
func TestAVMsCheckDoesNotSearchForAKeep(t *testing.T) {
	var searched atomic.Int32
	p := newGitPair(t, func(s *gitService) guestpb.GitServer { return searchedReplies{s, &searched} })
	ctx := testContext(t)
	p.commitWork(t, ctx)
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if err := p.host.CopyUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if n := searched.Load(); n != 0 {
		t.Fatalf("the end of a session with nothing to keep searched %d times", n)
	}
	runGit(t, p.checkout, "commit", "--quiet", "--allow-empty", "-m", "more")
	runGit(t, p.checkout, "rm", "--quiet", "README")
	runGit(t, p.checkout, "stash")
	if err := p.host.CheckUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if n := searched.Load(); n != 0 {
		t.Fatalf("a check searched %d times", n)
	}
	if err := p.host.CopyUncarried(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	if searched.Load() == 0 {
		t.Fatal("the copy for a keep did not search")
	}
}
