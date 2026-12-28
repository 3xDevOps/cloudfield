package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

func TestAStoppedVMKeepsItsDiskWhileItsHeadIsOverWhatOneCopyMayBring(t *testing.T) {
	r := started(t)
	data := make([]byte, 64<<10)
	_, _ = rand.Read(data)
	r.write(t, "big.bin", string(data))
	r.commit(t, "big")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	limit := maxVMHistoryBytes
	maxVMHistoryBytes = 16 << 10
	t.Cleanup(func() { maxVMHistoryBytes = limit })

	ctx := context.Background()
	_, err := r.e.publishVMHead(ctx, baseRun, baseRun, r.meta, head)
	if !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("publish of a HEAD over the copy limit = %v, want %v", err, ErrSnapshotStorageLimit)
	}
	checkout, pathErr := r.e.checkoutPath(baseRun)
	if pathErr != nil {
		t.Fatal(pathErr)
	}
	if err = os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	r.e.cfg.VM.Guest = func(context.Context, domain.RunID) (*guest.Git, error) { return nil, guest.ErrVMNotRunning }
	kept := r.e.keepUnpublished(ctx, baseRun, checkout)
	if !errors.Is(kept, ErrCheckoutKept) || !strings.Contains(kept.Error(), "one copy from a VM may bring") {
		t.Fatalf("removal = %v, want the disk kept with the copy's error", kept)
	}
	if f := FinalFailures(kept); len(f) != 1 || f[0].Key != baseRun || f[0].Branch != r.meta.Branch || f[0].Outcome != domain.PublishCheckoutKept {
		t.Fatalf("kept checkouts = %+v, want %s on branch %s", f, baseRun, r.meta.Branch)
	}

	// A HEAD the VM reports later replaces the one no copy could bring.
	if err = recordVMHead(baseRun, r.store(t), r.base); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(r.store(t), vmCopyRefusedFile)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the refused copy is still recorded after a new HEAD: %v", statErr)
	}
}

// A session that runs on after its last commit, as after a stop that
// failed past it, may change its checkout again, so evidence of its VM once
// it is down asks for a boot rather than taking that commit's tree.
func TestEvidenceOfAStoppedVMThatRanOnAfterItsCommitAsksForABoot(t *testing.T) {
	r := started(t)
	ctx := context.Background()
	if _, err := r.e.vmCommit(ctx, baseRun, "wip: first", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	first := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	gitOutput(t, r.store(t), "update-ref", "refs/heads/"+r.meta.Branch, gitOutput(t, r.checkout, "rev-parse", "HEAD"))
	if err := r.e.ForgetFinalTrees(baseRun); err != nil {
		t.Fatal(err)
	}
	r.write(t, "later.txt", "written after the commit\n")
	r.e.cfg.VM.Guest = func(context.Context, domain.RunID) (*guest.Git, error) { return nil, guest.ErrVMNotRunning }
	meta, err := r.e.readRunMeta(baseRun)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.e.vmEvidenceTree(ctx, baseRun, meta, r.store(t))
	if tree == first || !errors.Is(err, guest.ErrVMNotRunning) {
		t.Fatalf("evidence = %s, %v; want a boot asked for, not the earlier commit's tree %s", tree, err, first)
	}
}
