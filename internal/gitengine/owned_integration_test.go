//go:build integration

package gitengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func ownedMarkerExists(t *testing.T, e *Engine, ws domain.WorkspaceID, branch string) bool {
	t.Helper()
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	exists, err := e.refExists(t.Context(), repo, ownedRef("refs/heads/"+branch))
	if err != nil {
		t.Fatal(err)
	}
	return exists
}

// A session branch is protected by its marker, whatever it is called.
func TestReceivePackProtectsAMarkedBranchOfAnyName(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	const branch = "team/clo-147-any-name"
	claimed, err := e.claimBranch(t.Context(), repo, branch, bareRevParse(t, e, "ws1", "refs/heads/main"))
	if err != nil || !claimed {
		t.Fatalf("claimBranch = %v, %v", claimed, err)
	}
	assertSessionBranchProtected(t, e, url, "ws1", branch)
}

func TestSessionBranchMarkerGoesWithItsBranch(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}

	// A launch that fails after the reservation gives back the marker too.
	const failed = "01m0h6tym4y65102a721nq0jf3"
	sidecar := filepath.Join(e.cfg.CheckoutsDir, failed+".json")
	if err = os.MkdirAll(sidecar, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.CreateRunCheckout(ctx, "ws1", failed, "main", "Fix the Auth bug!", ""); err == nil {
		t.Fatal("checkout with an unwritable sidecar path succeeded, want a failure")
	}
	if ownedMarkerExists(t, e, "ws1", "cloudfield/fix-the-auth-bug") {
		t.Fatal("a released branch name kept its owned marker")
	}

	// A publish marks a branch that lost its marker again.
	branch, _ := publishRun(t, e, "ws1", "run1", "artifact")
	if !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatalf("session branch %s has no owned marker", branch)
	}
	if _, err = e.git(ctx, repo, "update-ref", "-d", ownedRef("refs/heads/"+branch)); err != nil {
		t.Fatal(err)
	}
	checkout, err := e.checkoutPath("run1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run1", "more", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	if !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatal("a publish did not mark its branch again")
	}
}

func TestNamingASpareMarksItsBranch(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	if _, _, err := e.CreateSpareCheckoutAt(ctx, "ws1", "run-spare1", base, "main", domain.DefaultBranchPrefix, "", false); err != nil {
		t.Fatal(err)
	}
	branch, err := e.NameRunBranch(ctx, "run-spare1", domain.DefaultBranchPrefix, "Fix login bug", "")
	if err != nil {
		t.Fatal(err)
	}
	if !ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatalf("named spare branch %s has no owned marker", branch)
	}
	// As for a claim that did not finish: the branch and its marker go.
	if err = e.ReleaseSpareBranch(ctx, "ws1", "run-spare1"); err != nil {
		t.Fatal(err)
	}
	if ownedMarkerExists(t, e, "ws1", branch) {
		t.Fatal("a released spare branch kept its owned marker")
	}
}

// A caller's cancel must not kill git inside the commit of a transaction,
// where it would leave a branch without its marker.
func TestARefTransactionOutlivesItsCallersCancel(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	claimed, err := e.claimBranch(ctx, repo, "after-cancel", bareRevParse(t, e, "ws1", "refs/heads/main"))
	if err != nil || !claimed {
		t.Fatalf("claimBranch with a cancelled context = %v, %v", claimed, err)
	}
	if !ownedMarkerExists(t, e, "ws1", "after-cancel") {
		t.Fatal("the branch was made without its marker")
	}
}
