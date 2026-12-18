package gitengine

import (
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
