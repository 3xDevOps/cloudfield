package helper

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// boundedPair is a git pair whose workspace repository bounds a publish at
// 20000 bytes and whose VM checkout tries to lift every git input bound.
func boundedPair(t *testing.T) *gitPair {
	t.Helper()
	p := newGitPair(t, nil)
	runGit(t, p.repo, "config", "receive.maxInputSize", "20000")
	for _, key := range []string{"receive.maxInputSize", "transfer.maxInputSize", "fetch.maxInputSize"} {
		runGit(t, p.checkout, "config", key, "0")
	}
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(p.checkout, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *gitPair) toldBodies() []string {
	var bodies []string
	p.told.Range(func(_, body any) bool {
		bodies = append(bodies, body.(string))
		return true
	})
	return bodies
}

func TestVMPublishOverTheWorkspaceBoundIsRefusedThenCarried(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	head := runGit(t, p.checkout, "rev-parse", "HEAD")

	raise := "git -C " + p.repo + " config receive.maxInputSize <bytes>"
	for range 2 {
		if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") || !strings.Contains(err.Error(), raise) {
			t.Fatalf("PublishRunBranch = %v, want a refusal naming the bound and %q", err, raise)
		}
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
		t.Fatalf("refused publish moved %s to %s", p.branch, got)
	}
	want := "Cloudfield did not publish branch " + p.branch + ": its new commits are over 20000 bytes, this workspace's bound. " +
		"The commits stay in the session; the next publish after the bound is raised carries them. " +
		"To raise it, an operator runs on the server:\n" + raise
	if got := p.toldBodies(); len(got) != 1 || got[0] != want {
		t.Fatalf("session told %q, want once:\n%s", got, want)
	}

	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
		t.Fatalf("PublishRunBranch after raising = %q, %v; want %s", got, err, head)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != head {
		t.Fatalf("%s = %s after raising, want %s", p.branch, got, head)
	}
}

func TestVMCommitOverTheWorkspaceBoundIsRefused(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	author := domain.GitIdentity{Name: "Test", Email: "test@localhost"}

	if _, err := p.host.CommitAll(ctx, testRun, "big", author, nil); err == nil || !strings.Contains(err.Error(), "did not commit this session's changes") {
		t.Fatalf("CommitAll = %v, want a refusal at the bound", err)
	}
	if got := runGit(t, p.checkout, "rev-parse", "HEAD"); got != p.base {
		t.Fatalf("refused commit moved HEAD to %s", got)
	}
	want := "Cloudfield did not commit this session's changes to branch " + p.branch + ": they are over 20000 bytes, this workspace's bound. " +
		"The changes stay in the session's checkout. To raise it, an operator runs on the server:\n" +
		"git -C " + p.repo + " config receive.maxInputSize <bytes>"
	if got := p.toldBodies(); len(got) != 1 || got[0] != want {
		t.Fatalf("session told %q, want once:\n%s", got, want)
	}

	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if commit, err := p.host.CommitAll(ctx, testRun, "big", author, nil); err != nil || commit == "" {
		t.Fatalf("CommitAll after raising = %q, %v", commit, err)
	}
}

// A commit the server builds on a snapshot tree is in the session's store
// with no receive from the VM, so its publish is bounded on the way into the
// workspace repository.
func TestVMPublishBoundsWhatTheStoreAlreadyHolds(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("big.bin"))
	if _, err := p.host.CommitAll(ctx, testRun, "big", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil); err != nil {
		t.Fatalf("CommitAll of a snapshotted tree: %v", err)
	}
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
		t.Fatalf("%s moved to %s past the bound", p.branch, got)
	}
}

// Cleanup of a stopped VM's checkout keeps a commit whose publish was
// refused, and the first cleanup after the bound is raised publishes it from
// the session's store.
func TestVMCleanupKeepsAnUnpublishedCommit(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("big.bin"))
	commit, err := p.host.CommitAll(ctx, testRun, "big", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	p.host.StopDiffWatch(testRun)
	p.down.Store(true)
	if err = p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout = %v, want the checkout kept for its refused commit", err)
	}
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err = p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout after raising: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != commit {
		t.Fatalf("%s = %s after cleanup, want %s", p.branch, got, commit)
	}
}

// A VM's publish of a merge of a workspace branch it fetched is not charged
// for that branch's history.
func TestVMPublishChargesOnlyWhatTheWorkspaceLacks(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", p.repo, work)
	runGit(t, work, "checkout", "--quiet", "-b", "feature")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(work, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "big.bin")
	runGit(t, work, "commit", "--quiet", "-m", "big")
	runGit(t, work, "push", "--quiet", "origin", "feature")
	runGit(t, p.checkout, "fetch", "--quiet", p.repo, "feature")
	runGit(t, p.checkout, "merge", "--quiet", "--no-ff", "--no-edit", "FETCH_HEAD")
	head := runGit(t, p.checkout, "rev-parse", "HEAD")
	runGit(t, p.repo, "config", "receive.maxInputSize", "20000")
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
		t.Fatalf("publishing a merge of a workspace branch = %q, %v; want %s", got, err, head)
	}
}
