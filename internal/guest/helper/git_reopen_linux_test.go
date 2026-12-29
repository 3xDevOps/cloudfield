package helper

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// An ended session reopened on a new disk, cut at its base branch's newer
// head before the session last published, boots on its branch at its tip:
// the server brings the objects the disk lacks before the setup, the setup
// moves the branch there, and Changes still count from the fork point.
func TestAReopenedCheckoutBootsOnItsBranchTip(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	root := filepath.Dir(filepath.Dir(p.repo))
	seed := filepath.Join(root, "seed")
	commit := func(file string) string {
		if err := os.WriteFile(filepath.Join(seed, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, seed, "add", "-A")
		runGit(t, seed, "commit", "--quiet", "-m", file)
		return runGit(t, seed, "rev-parse", "HEAD")
	}
	cut := commit("upstream.txt")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:main")
	disk := filepath.Join(t.TempDir(), string(testRun))
	runGit(t, root, "clone", "--quiet", "--no-hardlinks", "--no-checkout", p.repo, disk)
	runGit(t, disk, "checkout", "--quiet", "-b", gitengine.PreparedBranch, cut)
	runGit(t, seed, "checkout", "--quiet", "-B", "work", p.base)
	tip := commit("work.txt")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/"+p.branch)
	if exec.Command("git", "-C", disk, "cat-file", "-e", tip).Run() == nil {
		t.Fatal("the disk already holds the session's tip")
	}
	// The session ended and its checkout went with its VM.
	checkout := filepath.Join(root, "checkouts", string(testRun))
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(checkout + ".json"); err != nil {
		t.Fatal(err)
	}

	run := domain.Run{ID: testRun, WorkspaceID: testWorkspace, Branch: p.branch, BaseBranch: "main", BaseCommit: p.base}
	reopened, err := p.host.ReopenRunCheckout(ctx, &run, nil, false, false, "")
	if err != nil || len(reopened) != 1 || reopened[0].How != gitengine.ReopenAtTip || reopened[0].At != tip {
		t.Fatalf("ReopenRunCheckout = %+v, %v; want the tip %s", reopened, err, tip)
	}
	id, ok, err := p.host.VMCheckout(testRun, os.Getuid(), os.Getgid())
	if err != nil || !ok || id.Head != tip || id.Base != p.base {
		t.Fatalf("VMCheckout = %+v, %v, %v; want head %s over the fork point %s", id, ok, err, tip, p.base)
	}
	// The new VM's first boot.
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

	if got := runGit(t, disk, "symbolic-ref", "HEAD"); got != "refs/heads/"+p.branch {
		t.Errorf("HEAD is %s, want the session's branch", got)
	}
	if got := runGit(t, disk, "rev-parse", "HEAD"); got != tip {
		t.Errorf("HEAD is at %s, want the tip %s", got, tip)
	}
	if got := runGit(t, disk, "config", "cloudfield.base"); got != p.base {
		t.Errorf("cloudfield.base = %s, want the fork point %s", got, p.base)
	}
	if got := runGit(t, disk, "branch", "--list", gitengine.PreparedBranch); got != "" {
		t.Errorf("the prepared branch is still there: %s", got)
	}
	if got := runGit(t, disk, "status", "--porcelain", "--untracked-files=all"); got != "" {
		t.Errorf("the checkout is not the tip's alone: %s", got)
	}
	patch, err := client.Patch(ctx, string(testRun), "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Base != p.base || !strings.Contains(patch.Text, "work.txt") || strings.Contains(patch.Text, "upstream.txt") {
		t.Errorf("Changes count from %s: %q; want the session's work from the fork point %s", patch.Base, patch.Text, p.base)
	}

	// Once the session starts there, later boots bring nothing.
	if err = p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if id, _, err = p.host.VMCheckout(testRun, os.Getuid(), os.Getgid()); err != nil || id.Head != "" {
		t.Errorf("VMCheckout after the start = %+v, %v; want no head", id, err)
	}
}

// A comparison from a snapshot an earlier VM of the session recorded still
// answers on its next VM, whose own history starts empty: the server's
// history holds that snapshot.
func TestANewVMComparesFromASnapshotItsPredecessorRecorded(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "before.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := p.nextDiff(t, hasFile("before.txt")).Tree
	// The next VM's data disk is new, and so is its history.
	p.stop()
	if err := os.RemoveAll(filepath.Join(p.guestDir, string(testRun)+".diffsnap")); err != nil {
		t.Fatal(err)
	}
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: p.checkout}})
	if err := os.WriteFile(filepath.Join(p.checkout, "after.txt"), []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("after.txt"))
	patch, err := p.host.RunPatch(ctx, testRun, gitengine.PatchRequest{From: before})
	if err != nil || !strings.Contains(patch.Text, "after.txt") || strings.Contains(patch.Text, "before.txt") {
		t.Fatalf("comparison from %s on the new VM = %+v, %v; want what changed since", before, patch, err)
	}
}
