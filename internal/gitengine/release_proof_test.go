package gitengine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestReleaseChecksPublishedWorkAndTheLaunchInventory(t *testing.T) {
	s := newProofSession(t)
	ctx := t.Context()
	run := &domain.Run{ID: "run1", WorkspaceID: "ws1"}
	if err := s.e.VerifyReleaseWork(ctx, run); err == nil {
		t.Fatal("accepted an unpublished head")
	}
	if _, err := s.e.PublishRunBranch(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.e.VerifyReleaseWork(ctx, run); err != nil {
		t.Fatal(err)
	}
	run.Extras = []domain.RunRepo{{Key: "run1-r1", WorkspaceID: "ws2"}}
	if err := s.e.VerifyReleaseWork(ctx, run); err == nil || !strings.Contains(err.Error(), "run1-r1") {
		t.Fatalf("missing extra checkout: %v", err)
	}
	run.Extras = nil
	runCheckoutGit(t, s.repo, "update-ref", "-d", "refs/heads/"+s.branch)
	if err := s.e.VerifyReleaseWork(ctx, run); err == nil {
		t.Fatal("accepted a deleted branch")
	}
}

func TestVMReleaseProofChecksTheRecordedTrees(t *testing.T) {
	s := newProofSession(t)
	ctx := t.Context()
	const run = "run1"
	writeCarryFile(t, filepath.Join(s.checkout, "work"), "staged")
	runCheckoutGit(t, s.checkout, "add", "work")
	writeCarryFile(t, filepath.Join(s.checkout, "work"), "work")
	if _, err := s.e.CommitAll(ctx, run, "save", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.e.PublishRunBranch(ctx, run); err != nil {
		t.Fatal(err)
	}
	carries, err := s.e.CheckAndCarry(ctx, run)
	if err != nil || len(carries) != 1 || carries[0].Carry == nil {
		t.Fatalf("carry of the staged tree: %v, %v", carries, err)
	}
	// Give the verifier the final tree a VM records at commit time.
	meta, err := s.e.readRunMeta(run)
	if err != nil || meta.Staged == "" {
		t.Fatalf("staged tree %q, %v", meta.Staged, err)
	}
	meta.VM = true
	meta.FinalTree = runCheckoutGit(t, s.checkout, "rev-parse", "HEAD^{tree}")
	if err = s.e.writeRunMeta(run, meta); err != nil {
		t.Fatal(err)
	}
	verify := func(c CheckoutCarry) error { return s.e.verifyReleaseCheckout(ctx, c, meta.Workspace) }
	if err = verify(carries[0]); err != nil {
		t.Fatal(err)
	}
	if err = verify(CheckoutCarry{Key: run}); err == nil || !strings.Contains(err.Error(), "no carry") {
		t.Fatalf("missing carry: %v", err)
	}
	if err = verify(CheckoutCarry{Key: run, Carry: &Carry{Digest: strings.Repeat("0", 64)}}); err == nil || !strings.Contains(err.Error(), "carry changed") {
		t.Fatalf("superseded carry: %v", err)
	}
	meta.FinalTree = meta.Staged
	if err = s.e.writeRunMeta(run, meta); err != nil {
		t.Fatal(err)
	}
	if err = verify(carries[0]); err == nil || !strings.Contains(err.Error(), "final tree") {
		t.Fatalf("different final tree: %v", err)
	}
}
