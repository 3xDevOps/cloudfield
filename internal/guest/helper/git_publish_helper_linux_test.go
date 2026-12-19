package helper

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The park of a subsession's tree fetches its commit into the session's
// checkout and sets a branch there. The checkout's HEAD and files do not
// change, so no snapshot of them follows, and the publish of that commit
// still finds its objects.
func TestAParkedCommitIsPublishedFromTheSessionsCheckout(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "own.txt"), []byte("the session's own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("own.txt"))
	const sub domain.RunID = "run-sub"
	_, branch, err := p.host.CreateRunCheckoutAt(ctx, testWorkspace, sub, p.base, "main", domain.DefaultBranchPrefix, "a subtask", "", false)
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(t.TempDir(), "tree")
	runGit(t, filepath.Dir(tree), "clone", "--quiet", p.checkout, tree)
	if err = os.WriteFile(filepath.Join(tree, "sub.txt"), []byte("the subsession's work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, tree, "add", "sub.txt")
	runGit(t, tree, "commit", "--quiet", "-m", "the subsession's work")
	head := runGit(t, tree, "rev-parse", "HEAD")
	runGit(t, p.checkout, "fetch", "--quiet", tree, "HEAD")
	runGit(t, p.checkout, "update-ref", "refs/heads/"+branch, head)

	got, err := p.host.PublishHelperBranch(ctx, sub, testRun, head)
	if err != nil || got != head {
		t.Fatalf("publish = %s, %v; want %s", got, err, head)
	}
	if at := runGit(t, p.repo, "rev-parse", "refs/heads/"+branch); at != head {
		t.Fatalf("the workspace's repository has the subsession's branch at %s, want %s", at, head)
	}
}
