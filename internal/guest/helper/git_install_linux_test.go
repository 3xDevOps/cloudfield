package helper

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// git syncs a pack to disk and not a loose object. A ref that outlives a
// crash must not name an object that did not, so only a spare's switch
// takes its objects loose: the checkout it writes is not synced either, and
// the helper syncs the checkout's whole filesystem once the switch is done.
func TestOnlyASparesSwitchStoresItsObjectsLooseThenSyncsItsCheckout(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	synced := make(chan string, 8)
	p.git.syncFS = func(dir string) error {
		synced <- dir
		return nil
	}
	loose := func(checkout, object string) bool {
		_, err := os.Stat(filepath.Join(checkout, ".git", "objects", object[:2], object[2:]))
		return err == nil
	}
	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, filepath.Dir(clone), "clone", "--quiet", p.repo, clone)
	push := func(file, ref string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, clone, "add", file)
		runGit(t, clone, "commit", "--quiet", "-m", file)
		runGit(t, clone, "push", "--quiet", "origin", "HEAD:"+ref)
		return runGit(t, clone, "rev-parse", "HEAD")
	}

	const spare = domain.RunID("ses2")
	_, branch, err := p.host.CreateSpareCheckoutAt(ctx, testWorkspace, spare, p.base, "main", domain.DefaultBranchPrefix, "", false)
	if err != nil {
		t.Fatal(err)
	}
	spareCheckout := filepath.Join(p.guestDir, string(spare))
	runGit(t, p.guestDir, "clone", "--quiet", "--no-hardlinks", "--no-checkout", p.repo, spareCheckout)
	runGit(t, spareCheckout, "checkout", "--quiet", "-b", gitengine.PreparedBranch, p.base)
	if _, err = p.git.setup(ctx, []*guestpb.Checkout{{
		Key: string(spare), Workspace: string(testWorkspace), Branch: branch, Base: p.base, BaseBranch: "main",
		Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()), Spare: true,
	}}); err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := p.host.CommitAll(ctx, testRun, "a task", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, p.checkout, "rev-parse", "HEAD"); got != commit || loose(p.checkout, commit) {
		t.Errorf("the session's commit %s: HEAD is %s, loose %v; want it in a pack", commit, got, loose(p.checkout, commit))
	}

	child := push("child.txt", "refs/heads/cloudfield/run-child")
	if _, err = p.host.FetchRunBranch(ctx, testWorkspace, "cloudfield/run-child", testRun, "refs/remotes/children/c1"); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, p.checkout, "rev-parse", "refs/remotes/children/c1"); got != child || loose(p.checkout, child) {
		t.Errorf("the subsession's commit %s: the ref is %s, loose %v; want it in a pack", child, got, loose(p.checkout, child))
	}

	base := push("base.txt", "refs/heads/main")
	if _, err = p.host.SwitchSpareBase(ctx, spare, base, "main"); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, spareCheckout, "rev-parse", "HEAD"); got != base || !loose(spareCheckout, base) {
		t.Errorf("the spare's new base %s: HEAD is %s, loose %v; want it loose", base, got, loose(spareCheckout, base))
	}
	if got := runGit(t, spareCheckout, "config", "cloudfield.base"); got != base {
		t.Errorf("the spare's cloudfield.base = %q, want its new base %q", got, base)
	}
	select {
	case dir := <-synced:
		if dir != spareCheckout || len(synced) != 0 {
			t.Errorf("the helper synced %s and %d more; want only the switched checkout %s", dir, len(synced), spareCheckout)
		}
	case <-time.After(10 * time.Second):
		t.Error("the helper did not sync the switched checkout to disk")
	}
}
