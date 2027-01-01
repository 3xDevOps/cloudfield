package helper

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A session VM's checkout is captured through its guest with nothing
// written on its disk: no commit, no ref and no index. The release then
// builds the commit and moves the branch with the VM gone, and the next
// disk gets the stash and the old staging back.
func TestAVMCheckoutIsCapturedThroughItsGuestAndReleasedWithoutIt(t *testing.T) {
	pairCarriesGitWork = true
	t.Cleanup(func() { pairCarriesGitWork = false })
	p := newGitPair(t, nil)
	ctx := testContext(t)
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p.checkout, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("stashed.txt", "stashed\n")
	runGit(t, p.checkout, "stash", "push", "--quiet", "--include-untracked", "-m", "kept")
	stash := runGit(t, p.checkout, "rev-parse", "stash@{0}")
	write("staged.txt", "v1\n")
	runGit(t, p.checkout, "add", "staged.txt")
	write("staged.txt", "edited since\n")
	write("untracked.txt", "draft\n")
	head := runGit(t, p.checkout, "rev-parse", "HEAD")
	state := func() string {
		t.Helper()
		index, err := os.ReadFile(filepath.Join(p.checkout, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(index)
		return runGit(t, p.checkout, "symbolic-ref", "HEAD") + "\n" + runGit(t, p.checkout, "for-each-ref", "--format=%(objectname) %(refname)") + "\n" + string(sum[:])
	}
	before := state()

	run := &domain.Run{ID: testRun, WorkspaceID: testWorkspace, Branch: p.branch, BaseBranch: "main", BaseCommit: p.base, VMGeneration: 2}
	capture := artifact.Capture{Run: testRun, Generation: 2, Wake: 4, At: time.Unix(1_700_000_000, 0), Clean: true}
	receipts, first, err := p.host.CaptureWorkMeasured(ctx, run, capture)
	if err != nil {
		t.Fatalf("CaptureWork: %v", err)
	}
	if first.Read == 0 || first.Changed == 0 {
		t.Fatalf("initial transfer: %+v", first)
	}
	if err = p.host.VerifyCaptured(ctx, run, receipts); err != nil {
		t.Fatal(err)
	}
	capture.At = capture.At.Add(time.Second)
	receipts, again, err := p.host.CaptureWorkMeasured(ctx, run, capture)
	if err != nil || again.Read != 0 || again.Changed != 0 {
		t.Fatalf("unchanged transfer: %+v, error %v", again, err)
	}
	if err = p.host.VerifyCaptured(ctx, run, receipts); err != nil {
		t.Fatal(err)
	}
	write("untracked.txt", "new\n")
	capture.Wake++
	capture.At = capture.At.Add(time.Second)
	receipts, changed, err := p.host.CaptureWorkMeasured(ctx, run, capture)
	if err != nil || changed.Read <= 0 || changed.Read >= first.Read || changed.Changed != changed.Read {
		t.Fatalf("later transfer: %+v after %+v, error %v", changed, first, err)
	}
	if err = artifact.VerifyDelete(testRun, 2, capture.Wake, artifact.Digest{}, []domain.RunID{testRun}, receipts); err != nil {
		t.Fatalf("the proofs do not cover the checkout: %v", err)
	}
	if got := state(); got != before {
		t.Fatalf("the capture changed the disk's HEAD, refs or index:\n%q\nwas\n%q", got, before)
	}
	if tip := runGit(t, p.repo, "rev-parse", "refs/heads/"+p.branch); tip != p.base {
		t.Fatalf("the capture moved the workspace branch to %s", tip)
	}

	p.gone.Store(true)
	commit, err := p.host.PublishCaptured(ctx, run, receipts, "wip: a task", removalAuthor, nil)
	if err != nil {
		t.Fatalf("PublishCaptured with the VM gone: %v", err)
	}
	if tip := runGit(t, p.repo, "rev-parse", "refs/heads/"+p.branch); tip != commit {
		t.Fatalf("the branch is at %s, want the released commit %s", tip, commit)
	}
	if parent := runGit(t, p.repo, "rev-parse", commit+"^"); parent != head {
		t.Fatalf("the released commit is on %s, want the captured HEAD %s", parent, head)
	}
	for file, want := range map[string]string{"staged.txt": "edited since", "untracked.txt": "new"} {
		if got := runGit(t, p.repo, "show", commit+":"+file); got != want {
			t.Fatalf("%s in the released commit = %q, want %q", file, got, want)
		}
	}
	if again, againErr := p.host.PublishCaptured(ctx, run, receipts, "wip: a task", removalAuthor, nil); againErr != nil || again != commit {
		t.Fatalf("a second release = %q, %v, want %s again", again, againErr, commit)
	}
	if _, err = p.host.CaptureReleaseEvidence(ctx, testRun, "packet-other", p.base); err == nil {
		t.Fatal("retained evidence for a commit other than the release")
	}
	revision, err := p.host.CaptureReleaseEvidence(ctx, testRun, "packet-released", commit)
	if err != nil {
		t.Fatalf("capture release evidence with the VM gone: %v", err)
	}
	if want := runGit(t, p.repo, "rev-parse", commit+"^{tree}"); revision.Tree != want || revision.BaseCommit != p.base {
		t.Fatalf("release evidence = %+v, want tree %s on %s", revision, want, p.base)
	}
	if err = p.host.DiscardRunCheckout(context.WithoutCancel(ctx), testRun); err != nil {
		t.Fatal(err)
	}

	disk, client := p.reopenCarried(t, ctx)
	if err = p.host.RestoreVMCheckoutCarry(ctx, testRun, client); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, disk, "stash", "list", "--format=%H"); got != stash {
		t.Fatalf("stash list = %q, want %s", got, stash)
	}
	var staged string
	for ref := range strings.SplitSeq(runGit(t, disk, "for-each-ref", "--format=%(refname)", "refs/carried/"), "\n") {
		if strings.HasSuffix(ref, "/staged") {
			staged = ref
		}
	}
	if staged == "" || runGit(t, disk, "show", staged+":staged.txt") != "v1" {
		t.Fatalf("the next disk's old staging = %q, want a tree with staged.txt as v1", staged)
	}
	runGit(t, disk, "fsck", "--connectivity-only", "--no-dangling")
}

// A release from a capture is a publish of the session's own: with its
// branch deleted afterwards, the session's next disk starts at the released
// commit, not at the tip an earlier publish recorded.
func TestAVMSessionStartsAgainAtTheCommitItsCaptureReleased(t *testing.T) {
	pairCarriesGitWork = true
	t.Cleanup(func() { pairCarriesGitWork = false })
	p := newGitPair(t, nil)
	ctx := testContext(t)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("published\n")
	if _, err := p.host.CommitAll(ctx, testRun, "a first commit", removalAuthor, nil); err != nil {
		t.Fatal(err)
	}
	published, err := p.host.PublishRunBranch(ctx, testRun)
	if err != nil || published == p.base {
		t.Fatalf("an ordinary publish = %q, %v, want a commit past the fork point", published, err)
	}
	write("released\n")

	run := &domain.Run{ID: testRun, WorkspaceID: testWorkspace, Branch: p.branch, BaseBranch: "main", BaseCommit: p.base, VMGeneration: 2}
	receipts, err := p.host.CaptureWork(ctx, run, artifact.Capture{Run: testRun, Generation: 2, Wake: 4, At: time.Unix(1_700_000_000, 0), Clean: true})
	if err != nil {
		t.Fatalf("CaptureWork: %v", err)
	}
	p.gone.Store(true)
	commit, err := p.host.PublishCaptured(ctx, run, receipts, "wip: a task", removalAuthor, nil)
	if err != nil {
		t.Fatalf("PublishCaptured: %v", err)
	}
	ref := "refs/heads/" + p.branch
	if tip := runGit(t, p.repo, "rev-parse", ref); tip != commit || commit == published {
		t.Fatalf("the branch is at %s, want the released commit %s past %s", tip, commit, published)
	}
	if err = p.host.DiscardRunCheckout(context.WithoutCancel(ctx), testRun); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.repo, "update-ref", "-d", ref)

	disk, _ := p.reopenCarried(t, ctx)
	if tip := runGit(t, p.repo, "rev-parse", ref); tip != commit {
		t.Fatalf("the deleted branch was made again at %s, want the released commit %s (the earlier publish was %s)", tip, commit, published)
	}
	if head := runGit(t, disk, "rev-parse", "HEAD"); head != commit {
		t.Fatalf("the new disk starts at %s, want %s", head, commit)
	}

	runGit(t, disk, "commit", "--quiet", "--amend", "-m", "amended")
	amended := runGit(t, disk, "rev-parse", "HEAD")
	other := runGit(t, p.repo, "commit-tree", commit+"^{tree}", "-p", published, "-m", "another push")
	runGit(t, p.repo, "update-ref", ref, other, commit)
	if _, err = p.host.PublishRunBranch(ctx, testRun); err == nil || runGit(t, p.repo, "rev-parse", ref) != other {
		t.Fatalf("publishing the amend over another push should have left %s alone: %v", other, err)
	}
	runGit(t, p.repo, "update-ref", ref, commit, other)
	if tip, publishErr := p.host.PublishRunBranch(ctx, testRun); publishErr != nil || tip != amended {
		t.Fatalf("publishing the amend of the session's release = %s, %v, want %s", tip, publishErr, amended)
	}
}
