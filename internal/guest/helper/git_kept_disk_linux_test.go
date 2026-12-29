package helper

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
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
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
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

func TestARemovalKeepsTheDiskOfAGoneVMWhoseCheckoutAnOlderServerMade(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	identity := p.hostDisk() + ".json"
	data, err := os.ReadFile(identity)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err = json.Unmarshal(data, &meta); err != nil || meta["records_watch"] != true {
		t.Fatalf("the checkout's identity record = %s, %v; want records_watch set", data, err)
	}
	delete(meta, "records_watch")
	if data, err = json.Marshal(meta); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(identity, data, 0o600); err != nil {
		t.Fatal(err)
	}
	p.gone.Store(true)
	if _, err = p.host.CaptureEvidence(ctx, testRun, "cleanup"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("capture of a session whose VM is gone = %v, want it to find no VM", err)
	}
	if err := p.host.RemoveRunCheckout(ctx, testRun); !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept", err)
	}
	if _, err := os.Stat(p.hostDisk()); err != nil {
		t.Fatalf("the checkout disk is gone: %v", err)
	}
}

func TestAWatchThatFailsToStartLeavesNoCommitStandingForTheCheckout(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	p.commitWork(t, ctx)
	if _, err := p.host.PublishRunBranch(ctx, testRun); err != nil {
		t.Fatal(err)
	}
	// The session runs again, but its watch cannot start.
	moved := p.repo + ".moved"
	if err := os.Rename(p.repo, moved); err != nil {
		t.Fatal(err)
	}
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err == nil {
		t.Fatal("StartDiffWatch without the workspace repository = nil, want its error")
	}
	if err := os.Rename(moved, p.repo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "later.txt"), []byte("later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.down.Store(true)
	if _, err := p.host.CaptureEvidence(ctx, testRun, "after-close"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("capture of a stopped VM that ran after its last commit = %v, want it to ask for a boot", err)
	}
}

func TestARemovalLetsTheCheckoutOfALaunchThatNeverWatchedGo(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	p.gone.Store(true)
	if _, err := p.host.CaptureEvidence(ctx, testRun, "cleanup"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("capture of a launch whose VM is gone = %v, want it to find no VM", err)
	}
	if err := p.host.RemoveRunCheckout(ctx, testRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if _, err := os.Stat(p.hostDisk()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the checkout of a launch that never watched stayed: %v", err)
	}
}
