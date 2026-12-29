package helper

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Publishing an ended VM session's kept checkout, as the scheduler does
// before it removes the checkout's disk, publishes the commit the server's
// final commit made in the VM.
func TestPublishKeptPublishesAVMsFinalCommit(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := p.host.CommitAll(ctx, testRun, "wip", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.host.PublishKept(ctx, testRun); err != nil {
		t.Fatalf("PublishKept: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != commit {
		t.Fatalf("%s = %s, want the final commit %s", p.branch, got, commit)
	}
}
