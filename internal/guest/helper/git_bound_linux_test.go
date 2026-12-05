package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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

// packBytes is the size of the pack git pack-objects writes in dir for revs,
// one per line.
func packBytes(t *testing.T, dir, revs string) int {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "pack-objects", "--revs", "--stdout", "-q")
	cmd.Stdin = strings.NewReader(revs)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	return len(out)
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

	raise := "sudo git -C " + p.repo + " config receive.maxInputSize <bytes>"
	size := fmt.Sprintf("its new commits are %d bytes, over 20000 bytes", packBytes(t, p.checkout, head+"\n^"+p.base+"\n"))
	for range 2 {
		if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), size) || !strings.Contains(err.Error(), raise) {
			t.Fatalf("PublishRunBranch = %v, want a refusal saying %q and %q", err, size, raise)
		}
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
		t.Fatalf("refused publish moved %s to %s", p.branch, got)
	}
	want := "Cloudfield did not publish branch " + p.branch + ": " + size + ", this workspace's bound. " +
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
	// The commit is charged for the staged tree's objects the HEAD, here the
	// fork point, lacks.
	index := filepath.Join(t.TempDir(), "index")
	stage := exec.Command("sh", "-c", "git add -A && git write-tree")
	stage.Dir, stage.Env = p.checkout, append(os.Environ(), "GIT_INDEX_FILE="+index)
	tree, err := stage.Output()
	if err != nil {
		t.Fatal(err)
	}
	size := packBytes(t, p.checkout, strings.TrimSpace(string(tree))+"\n^"+p.base+"^{tree}\n")
	want := "Cloudfield did not commit this session's changes to branch " + p.branch + fmt.Sprintf(": they are %d bytes, over 20000 bytes, this workspace's bound. ", size) +
		"The changes stay in the session's checkout. To raise it, an operator runs on the server:\n" +
		"sudo git -C " + p.repo + " config receive.maxInputSize <bytes>"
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
	commit, err := p.host.CommitAll(ctx, testRun, "big", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil)
	if err != nil {
		t.Fatalf("CommitAll of a snapshotted tree: %v", err)
	}
	size := fmt.Sprintf("its new commits are %d bytes, over 20000 bytes", packBytes(t, p.checkout, commit+"\n^"+p.base+"\n"))
	if _, err = p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), size) {
		t.Fatalf("PublishRunBranch = %v, want a refusal saying %q", err, size)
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

// Once the bound is raised, a publish of a stopped VM's session carries the
// commit its refused publish staged, with no VM to ask.
func TestAStoppedVMPublishesWhatItsRefusedPublishStaged(t *testing.T) {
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
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != commit {
		t.Fatalf("PublishRunBranch of the stopped VM = %q, %v; want %s", got, err, commit)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != commit {
		t.Fatalf("%s = %s, want %s", p.branch, got, commit)
	}
}

// A commit the agent made in its VM, refused at the bound, is kept by
// cleanup once the VM stops, and published after the bound is raised.
func TestAStoppedVMKeepsAndPublishesTheAgentsRefusedCommit(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	head := runGit(t, p.checkout, "rev-parse", "HEAD")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	p.down.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout = %v, want the checkout kept for the refused commit", err)
	}
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
		t.Fatalf("PublishRunBranch of the stopped VM = %q, %v; want %s", got, err, head)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != head {
		t.Fatalf("%s = %s, want %s", p.branch, got, head)
	}
}

// A VM that resets a refused HEAD back to its published branch is not
// published at the refused HEAD by cleanup, once it is stopped and the
// bound raised: the reset is what the session left.
func TestAStoppedVMKeepsTheResetOfARefusedHead(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	published := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch)
	runGit(t, p.checkout, "reset", "--quiet", "--hard", published)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != published {
		t.Fatalf("PublishRunBranch after the reset = %q, %v; want %s", got, err, published)
	}
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != published {
		t.Fatalf("%s = %s, want the reset's %s", p.branch, got, published)
	}
}

// A VM's publish of a merge of a release only a workspace tag holds copies
// only the merge from the VM: the release stays the workspace's.
func TestVMPublishOfATaggedReleaseMergeCopiesOnlyTheMerge(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", p.repo, work)
	runGit(t, work, "checkout", "--quiet", "--detach")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(work, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "big.bin")
	runGit(t, work, "commit", "--quiet", "-m", "release")
	runGit(t, work, "tag", "-a", "-m", "v1", "v1")
	runGit(t, work, "push", "--quiet", "origin", "refs/tags/v1")
	runGit(t, p.checkout, "fetch", "--quiet", p.repo, "refs/tags/v1:refs/tags/v1")
	runGit(t, p.checkout, "merge", "--quiet", "--no-ff", "--no-edit", "v1")
	head := runGit(t, p.checkout, "rev-parse", "HEAD")
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
		t.Fatalf("publishing a merge of a tagged release = %q, %v; want %s", got, err, head)
	}
	store := filepath.Join(filepath.Dir(filepath.Dir(p.repo)), "checkouts", string(testRun)+".diffsnap")
	for line := range strings.SplitSeq(runGit(t, store, "count-objects", "-v"), "\n") {
		if kib, ok := strings.CutPrefix(line, "size-pack: "); ok {
			if n, err := strconv.Atoi(kib); err != nil || n >= 50 {
				t.Fatalf("the session's store holds %s KiB of packs copied from the VM, want the merge alone", kib)
			}
		}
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

// sessionStore is the server's store of the pair's session.
func (p *gitPair) sessionStore() string {
	return filepath.Join(filepath.Dir(filepath.Dir(p.repo)), "checkouts", string(testRun)+".diffsnap")
}

// packKiB is the size of the packs in git directory dir.
func packKiB(t *testing.T, dir string) int {
	t.Helper()
	for line := range strings.SplitSeq(runGit(t, dir, "count-objects", "-v"), "\n") {
		if kib, ok := strings.CutPrefix(line, "size-pack: "); ok {
			n, err := strconv.Atoi(kib)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatalf("git count-objects in %s printed no size-pack", dir)
	return 0
}

// commitRandomIn commits size bytes that do not compress as name in dir.
func commitRandomIn(t *testing.T, dir, name string, size int) string {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "--quiet", "-m", name)
	return runGit(t, dir, "rev-parse", "HEAD")
}

// waitUntil fails the test unless ok holds within 15 seconds.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited 15s for %s", what)
		}
	}
}

// A reset back to the published branch after a refused publish reaches the
// server through the watch, so a stopped VM's cleanup does not publish the
// refused HEAD it staged once the bound is raised.
func TestAStoppedVMKeepsAResetTheWatchSaw(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	published := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	big := runGit(t, p.checkout, "rev-parse", "HEAD")
	var staged string
	waitUntil(t, "the refused HEAD staged", func() bool {
		staged = runGitQuiet(p.sessionStore(), "for-each-ref", "--format=%(refname)", "--points-at", big)
		return staged != "" && len(p.toldBodies()) == 1
	})
	runGit(t, p.checkout, "reset", "--quiet", "--hard", published)
	waitUntil(t, "the reset staged", func() bool {
		return runGitQuiet(p.sessionStore(), "rev-parse", staged) == published
	})
	p.host.StopDiffWatch(testRun)
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != published {
		t.Fatalf("%s = %s, want the reset's %s", p.branch, got, published)
	}
}

// A git service that starts again at a refused HEAD reports it, so the
// first check after the bound is raised publishes it with no new commit.
func TestARestartedGitServicePublishesARefusedHeadOnceTheBoundIsRaised(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	big := runGit(t, p.checkout, "rev-parse", "HEAD")
	waitUntil(t, "the refusal told", func() bool { return len(p.toldBodies()) == 1 })
	p.stop()
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: p.checkout}})
	waitUntil(t, "the branch at the refused HEAD", func() bool {
		return runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch) == big
	})
}

// A git service that starts again does not move the branch back from a
// member's push past the HEAD it published.
func TestARestartedGitServiceKeepsAMembersPushPastItsHead(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	head := commitRandomIn(t, p.checkout, "small.bin", 100)
	waitUntil(t, "the branch at the session's HEAD", func() bool {
		return runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch) == head
	})
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", "--branch", p.branch, p.repo, work)
	member := commitRandomIn(t, work, "member.bin", 100)
	runGit(t, work, "push", "--quiet", "origin", p.branch)
	p.stop()
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: p.checkout}})
	if err := os.WriteFile(filepath.Join(p.checkout, "after.txt"), []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("after.txt"))
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != member {
		t.Fatalf("%s = %s after the service started again, want the member's %s", p.branch, got, member)
	}
}

// A commit on top of a refused one copies only itself from the VM: the
// refused commit is already in the session's store.
func TestAVMCommitOnARefusedOneCopiesOnlyItself(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	before := packKiB(t, p.sessionStore())
	commitRandomIn(t, p.checkout, "small.bin", 100)
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch of the next commit = %v, want a refusal at the bound", err)
	}
	if grown := packKiB(t, p.sessionStore()) - before; grown >= 50 {
		t.Fatalf("the session's store grew by %d KiB for a 100-byte commit, want the commit alone", grown)
	}
}

// The server's final commit of a VM's changes copies only what its HEAD
// lacks: commits the VM published are already in the session's store.
func TestAVMFinalCommitCopiesOnlyWhatItsHeadLacks(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	runGit(t, p.repo, "config", "receive.maxInputSize", "150000")
	for _, name := range []string{"one.bin", "two.bin"} {
		head := commitRandomIn(t, p.checkout, name, 100_000)
		if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
			t.Fatalf("PublishRunBranch of %s = %q, %v; want %s", name, got, err, head)
		}
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "note.txt"), []byte("one line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.host.CommitAll(ctx, testRun, "note", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil); err != nil {
		t.Fatalf("CommitAll of a one-line change = %v, want it committed", err)
	}
}

// Cleanup of a stopped VM writes nothing over a branch a member moved
// elsewhere or deleted, and keeps the session's disk beside it.
func TestAStoppedVMsCleanupLeavesAMembersBranchAndKeepsTheDisk(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", "--branch", p.branch, p.repo, work)
	member := commitRandomIn(t, work, "member.bin", 100)
	runGit(t, work, "push", "--quiet", "origin", p.branch)
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err := p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout beside a member's push = %v, want the disk kept", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != member {
		t.Fatalf("%s = %s after cleanup, want the member's %s", p.branch, got, member)
	}
	runGit(t, p.repo, "update-ref", "-d", "refs/heads/"+p.branch)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout after a member deleted the branch = %v, want the disk kept", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.branch); got != "" {
		t.Fatalf("cleanup brought back the deleted %s at %s", p.branch, got)
	}
}

// Cleanup of a stopped VM keeps the session's disk when it cannot read what
// the VM staged, rather than taking the failure for nothing staged.
func TestAStoppedVMsCleanupKeepsTheDiskWhenItsStoreCannotBeRead(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	p.down.Store(true)
	config := filepath.Join(p.sessionStore(), "config")
	good, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config, append(good, "[broken\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept: what the VM staged could not be read", err)
	}
}

// A VM commit refused at the bound leaves nothing of the pack it cut short
// in the session's store, however often it is tried.
func TestARefusedVMCommitLeavesNoPartialPackInTheStore(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	author := domain.GitIdentity{Name: "Test", Email: "test@localhost"}
	for range 2 {
		if _, err := p.host.CommitAll(ctx, testRun, "big", author, nil); err == nil || !strings.Contains(err.Error(), "did not commit this session's changes") {
			t.Fatalf("CommitAll = %v, want a refusal at the bound", err)
		}
	}
	for _, pattern := range []string{"objects/pack/tmp_pack_*", "objects/tmp_objdir-*", "objects/tmp_objdir-*/pack/*"} {
		if left, err := filepath.Glob(filepath.Join(p.sessionStore(), pattern)); err != nil || len(left) > 0 {
			t.Fatalf("the refused commits left %v in the session's store (%v)", left, err)
		}
	}
}

// A VM that resets a refused HEAD back to its fork point while its git
// service is down reports the reset when the service starts again, so a
// stopped VM's cleanup does not publish the refused HEAD.
func TestAStoppedVMKeepsAResetToTheForkPointMadeWhileItsServiceWasDown(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	big := runGit(t, p.checkout, "rev-parse", "HEAD")
	var staged string
	waitUntil(t, "the refused HEAD staged", func() bool {
		staged = runGitQuiet(p.sessionStore(), "for-each-ref", "--format=%(refname)", "--points-at", big)
		return staged != "" && len(p.toldBodies()) == 1
	})
	p.stop()
	runGit(t, p.checkout, "reset", "--quiet", "--hard", p.base)
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: p.checkout}})
	waitUntil(t, "the reset staged", func() bool {
		return runGitQuiet(p.sessionStore(), "rev-parse", staged) == p.base
	})
	p.host.StopDiffWatch(testRun)
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
		t.Fatalf("%s = %s, want the reset's %s", p.branch, got, p.base)
	}
}

// Cleanup of a stopped VM keeps its disk while the HEAD the VM last
// reported never reached the server.
func TestAStoppedVMKeepsItsDiskWhileItsHeadNeverReachedTheServer(t *testing.T) {
	liar := &lyingGit{objects: func(func([]byte) error) error { return errors.New("the copy failed") }}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	commitRandomIn(t, p.checkout, "small.bin", 100)
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil {
		t.Fatal("PublishRunBranch with a failing copy = nil, want its error")
	}
	p.down.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept for a HEAD that never reached the server", err)
	}
}

// Cleanup of a VM session that never made a store, as when its launch
// failed, lets the checkout go.
func TestCleanupOfAVMWithNoStoreLetsItGo(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if _, err := os.Stat(p.sessionStore()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the session has a store before any publish (%v); this test needs none", err)
	}
	p.down.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout of a VM with no store: %v", err)
	}
}

// Cleanup of a stopped VM publishes an amend of a commit the session
// published itself, once the bound is raised: no member moved the branch.
func TestAStoppedVMsCleanupPublishesAnAmendOfItsOwnTip(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	first := commitRandomIn(t, p.checkout, "small.bin", 100)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != first {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, first)
	}
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "--amend", "--no-edit")
	amend := runGit(t, p.checkout, "rev-parse", "HEAD")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch of the amend = %v, want a refusal at the bound", err)
	}
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout once the bound is raised: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != amend {
		t.Fatalf("%s = %s after cleanup, want the amend %s", p.branch, got, amend)
	}
}

// A git service starting on a fresh session does not move the branch back
// to the fork point from a member's push made before its first report.
func TestAStartingGitServiceKeepsAMembersPushPastTheForkPoint(t *testing.T) {
	liar := &lyingGit{}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", "--branch", p.branch, p.repo, work)
	member := commitRandomIn(t, work, "member.bin", 100)
	runGit(t, work, "push", "--quiet", "origin", p.branch)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the server's answer to the service's first HEAD report", liar.headAcked.Load)
	p.host.StopDiffWatch(testRun)
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != member {
		t.Fatalf("%s = %s after the service started, want the member's %s", p.branch, got, member)
	}
}

// A VM's publish of a HEAD a member's push has since passed returns the
// branch's tip, the member's, which the branch is at.
func TestAVMPublishPastWhichAMemberPushedReturnsTheBranchTip(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	head := commitRandomIn(t, p.checkout, "small.bin", 100)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, head)
	}
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", "--branch", p.branch, p.repo, work)
	member := commitRandomIn(t, work, "member.bin", 100)
	runGit(t, work, "push", "--quiet", "origin", p.branch)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != member {
		t.Fatalf("PublishRunBranch past a member's push = %q, %v; want the member's %s", got, err, member)
	}
}

// A stopped VM whose last reported HEAD never reached the server does not
// publish the older HEAD it staged before, once the bound is raised: the
// session replaced that HEAD.
func TestAStoppedVMDoesNotPublishAStagedHeadItReplaced(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	runGit(t, p.checkout, "commit", "--quiet", "--amend", "-m", "replaced")
	objects := filepath.Join(p.sessionStore(), "objects")
	if err := os.Chmod(objects, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := p.host.PublishRunBranch(ctx, testRun)
	if chmodErr := os.Chmod(objects, 0o755); chmodErr != nil {
		t.Fatal(chmodErr)
	}
	if err == nil {
		t.Fatal("PublishRunBranch with the store unwritable = nil, want its error")
	}
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if _, err = p.host.PublishRunBranch(ctx, testRun); err == nil {
		t.Fatal("PublishRunBranch of the stopped VM = nil, want it refused: the VM replaced what it staged")
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
		t.Fatalf("%s = %s, want it left at %s", p.branch, got, p.base)
	}
}

// The final commit of a VM whose HEAD moved past what it published, and
// never reached the server, is not charged for the published commits: a
// one-line change commits under a bound they are over.
func TestAVMFinalCommitIsNotChargedForWhatItPublished(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	big := commitRandomIn(t, p.checkout, "big.bin", 100_000)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != big {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, big)
	}
	runGit(t, p.checkout, "rm", "--quiet", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "drop big")
	runGit(t, p.repo, "config", "receive.maxInputSize", "20000")
	if err := os.WriteFile(filepath.Join(p.checkout, "note.txt"), []byte("one line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.host.CommitAll(ctx, testRun, "note", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil); err != nil {
		t.Fatalf("CommitAll of a one-line change = %v, want it committed", err)
	}
}

// Cleanup of a stopped VM keeps its disk while the server's commit of the
// VM's changes was refused at the bound: those changes are on that disk
// alone. A commit of them once the bound is raised lets the disk go.
func TestAStoppedVMKeepsItsDiskWhileItsCommitWasRefused(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	author := domain.GitIdentity{Name: "Test", Email: "test@localhost"}
	if _, err := p.host.CommitAll(ctx, testRun, "big", author, nil); err == nil || !strings.Contains(err.Error(), "did not commit this session's changes") {
		t.Fatalf("CommitAll = %v, want a refusal at the bound", err)
	}
	p.down.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err == nil || !strings.Contains(err.Error(), "not published") {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept for the refused commit", err)
	}
	p.down.Store(false)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	commit, err := p.host.CommitAll(ctx, testRun, "big", author, nil)
	if err != nil {
		t.Fatalf("CommitAll after raising: %v", err)
	}
	if got, pubErr := p.host.PublishRunBranch(ctx, testRun); pubErr != nil || got != commit {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, pubErr, commit)
	}
	p.down.Store(true)
	if err = p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout once the commit is published: %v", err)
	}
}

// A VM that resets a refused HEAD back to the tip it published keeps a
// member's push made on that tip since, and its stopped VM's cleanup does
// not publish the refused HEAD once the bound is raised.
func TestAVMResetToItsPublishedTipKeepsAMembersPush(t *testing.T) {
	p := boundedPair(t)
	ctx := testContext(t)
	published := commitRandomIn(t, p.checkout, "small.bin", 100)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != published {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, published)
	}
	runGit(t, p.checkout, "add", "big.bin")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
	if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", "--branch", p.branch, p.repo, work)
	member := commitRandomIn(t, work, "member.bin", 100)
	runGit(t, work, "push", "--quiet", "origin", p.branch)
	runGit(t, p.checkout, "reset", "--quiet", "--hard", published)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != member {
		t.Fatalf("PublishRunBranch after the reset = %q, %v; want the member's %s", got, err, member)
	}
	p.down.Store(true)
	runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != member {
		t.Fatalf("%s = %s after cleanup, want the member's %s", p.branch, got, member)
	}
}

// Cleanup of a stopped VM with no commits of its own lets its disk go after
// it reported the fork point a member's push has since passed.
func TestAStoppedVMAtItsForkPointLetsItsDiskGo(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	work := t.TempDir()
	runGit(t, work, "clone", "--quiet", "--branch", p.branch, p.repo, work)
	member := commitRandomIn(t, work, "member.bin", 100)
	runGit(t, work, "push", "--quiet", "origin", p.branch)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != member {
		t.Fatalf("PublishRunBranch at the fork point = %q, %v; want the member's %s", got, err, member)
	}
	p.down.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
}

// A VM's publish works with a data directory whose path holds ':', which git
// splits an object-directory list on.
func TestAVMPublishesUnderADataDirectoryWithAColon(t *testing.T) {
	root := filepath.Join(t.TempDir(), "cf:data")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	p := newGitPairIn(t, root, nil, nil)
	ctx := testContext(t)
	head := commitRandomIn(t, p.checkout, "small.bin", 100)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, head)
	}
}

// stagedAs answers Stage with the ids a test gives in place of the real ones.
type stagedAs struct {
	*gitService
	tree, head string
}

func (s stagedAs) Stage(ctx context.Context, req *guestpb.StageRequest) (*guestpb.StageReply, error) {
	reply, err := s.gitService.Stage(ctx, req)
	if err == nil {
		if s.tree != "" {
			reply.Tree = s.tree
		}
		if s.head != "" {
			reply.Head = s.head
		}
	}
	return reply, err
}

// The server checks the ids a VM's final commit reports before any git
// reads them.
func TestTheServerChecksTheIDsAVMsFinalCommitReports(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for name, reported := range map[string]stagedAs{
		"head": {head: "zzreported-head"},
		"tree": {tree: "zzreported-tree"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			seen := filepath.Join(dir, "seen")
			script := "#!/bin/sh\ncase \"$*\" in *zzreported*) echo \"$*\" >> '" + seen + "' ;; esac\nexec '" + realGit + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			p := newGitPair(t, func(real *gitService) guestpb.GitServer {
				reported.gitService = real
				return reported
			})
			ctx := testContext(t)
			if err := os.WriteFile(filepath.Join(p.checkout, "note.txt"), []byte("one line\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := p.host.CommitAll(ctx, testRun, "note", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil); !errors.Is(err, gitengine.ErrInvalidObjectID) {
				t.Fatalf("CommitAll = %v, want %v", err, gitengine.ErrInvalidObjectID)
			}
			if got, _ := os.ReadFile(seen); len(got) != 0 {
				t.Fatalf("git read the reported %s: %s", name, got)
			}
		})
	}
}

// A VM HEAD refused at the bound, which merged a workspace branch or an
// annotated tag the VM left out of its copy, still publishes once the bound
// is raised after that branch is deleted or moved to another commit, or that
// tag deleted, and the workspace repository pruned.
func TestARefusedVMHeadStillPublishesAfterABranchItBorrowedFromGoes(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, repo, work string){
		"deleted": func(t *testing.T, repo, _ string) {
			runGit(t, repo, "update-ref", "-d", "refs/heads/topic")
		},
		"moved": func(t *testing.T, _, work string) {
			runGit(t, work, "checkout", "--quiet", "--orphan", "other")
			commitRandomIn(t, work, "other.bin", 100)
			runGit(t, work, "push", "--quiet", "--force", "origin", "other:topic")
		},
		"tag": func(t *testing.T, repo, _ string) {
			runGit(t, repo, "update-ref", "-d", "refs/tags/v1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := boundedPair(t)
			ctx := testContext(t)
			work := t.TempDir()
			runGit(t, work, "clone", "--quiet", p.repo, work)
			runGit(t, work, "checkout", "--quiet", "-b", "topic")
			commitRandomIn(t, work, "topic.bin", 5000)
			borrowed := "refs/heads/topic"
			if name == "tag" {
				runGit(t, work, "tag", "-a", "-m", "v1", "v1")
				borrowed = "refs/tags/v1"
			}
			runGit(t, work, "push", "--quiet", "origin", borrowed)
			runGit(t, p.checkout, "fetch", "--quiet", p.repo, borrowed)
			runGit(t, p.checkout, "merge", "--quiet", "--no-edit", "FETCH_HEAD")
			runGit(t, p.checkout, "add", "big.bin")
			runGit(t, p.checkout, "commit", "--quiet", "-m", "big")
			head := runGit(t, p.checkout, "rev-parse", "HEAD")
			if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 20000 bytes") {
				t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
			}
			change(t, p.repo, work)
			runGit(t, p.repo, "reflog", "expire", "--expire=now", "--all")
			runGit(t, p.repo, "gc", "--quiet", "--prune=now")
			p.down.Store(true)
			runGit(t, p.repo, "config", "receive.maxInputSize", "10m")
			if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != head {
				t.Fatalf("PublishRunBranch once the bound is raised = %q, %v; want %s", got, err, head)
			}
		})
	}
}
