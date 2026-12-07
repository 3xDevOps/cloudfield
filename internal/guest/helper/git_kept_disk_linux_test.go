package helper

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

func TestTheCaptureBootPublishesAStoppedVMsCommitThatNeverReachedTheServer(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	commit := p.commitWork(t, ctx)
	p.down.Store(true)
	if _, err := p.host.CaptureEvidence(ctx, testRun, "end"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("capture of a stopped VM whose commit never reached the server = %v, want it to ask for a boot", err)
	}

	// The capture boot: the VM runs, its work is committed and published.
	p.down.Store(false)
	if _, err := p.host.CommitAll(ctx, testRun, "wip", removalAuthor, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	p.down.Store(true)

	if _, err := p.host.CaptureEvidence(ctx, testRun, "after-boot"); err != nil {
		t.Fatalf("capture after the boot: %v", err)
	}
	p.assertPublished(t, p.host.RemoveRunCheckout(ctx, testRun), commit)
}

func TestARemovalKeepsTheDiskOfAVMThatIsGoneBeforeItsFinalCommit(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	first := commitRandomIn(t, p.checkout, "first.bin", 100)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != first {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, first)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept", err)
	}
	if _, err := os.Stat(p.hostDisk()); err != nil {
		t.Fatalf("the checkout disk is gone: %v", err)
	}
}
