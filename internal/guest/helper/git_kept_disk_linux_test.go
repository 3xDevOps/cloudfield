package helper

import (
	"errors"
	"testing"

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
