package gitengine

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A publish that moved the branch but stopped before it recorded the tip,
// as at a server crash, still lets cleanup publish an amend of that tip
// once the bound is raised: the session published it itself.
func TestCleanupPublishesAnAmendOfATipWhoseRecordWasCutShort(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "amend", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "small.bin", 100)
	// git cannot write the record while a ref sits below its name.
	blocker := filepath.Join(store, filepath.FromSlash(publishedTipRef))
	if err = os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(blocker, "blocked"), []byte(first+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.PublishRunBranch(ctx, "run1"); err == nil {
		t.Fatal("PublishRunBranch with its record blocked = nil, want the record's failure")
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != first {
		t.Fatalf("%s = %s, want the publish's move to %s", branch, tip, first)
	}
	if err = os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err = os.WriteFile(filepath.Join(checkout, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "big.bin")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "--amend", "--no-edit")...)
	amend := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch of the amend = %v, want a refusal", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once the bound is raised: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != amend {
		t.Fatalf("%s = %s after cleanup, want the amend %s", branch, tip, amend)
	}
}
