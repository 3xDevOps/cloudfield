//go:build integration

package gitengine

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A teammate's clone fetches through the server's own upload-pack. It is
// offered no ref of a spare session, whatever it asks for: every ref, or the
// session branches the sync daemon follows.
func TestAFetchThroughTheServerNeverSeesASpare(t *testing.T) {
	e := newTestEngine(t, nil)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	ctx := t.Context()
	clone := t.TempDir()
	gitc(t, clone, "clone", "--quiet", url("ws1"), ".")
	seen := func() string {
		t.Helper()
		gitc(t, clone, "fetch", "--quiet", "--prune", "origin", "+refs/*:refs/fetched/*", "+refs/heads/cloudfield/run-*:refs/remotes/sync/*")
		return gitc(t, clone, "ls-remote", "origin") + "\n" + gitc(t, clone, "for-each-ref", "--format=%(refname)", "refs/fetched", "refs/remotes/sync")
	}
	before := seen()

	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	checkout, made, err := e.CreateSpareCheckoutAt(ctx, "ws1", "run-spare1", base, "main", domain.DefaultBranchPrefix, "", false)
	if err != nil {
		t.Fatalf("CreateSpareCheckoutAt: %v", err)
	}
	if got := seen(); got != before {
		t.Fatalf("a fetch after the spare was made:\n%s\nwant what it saw before:\n%s", got, before)
	}
	gitc(t, checkout, "commit", "--allow-empty", "-m", "a hook's commit")
	if _, err = e.PublishRunBranch(ctx, "run-spare1"); err != nil {
		t.Fatalf("PublishRunBranch: %v", err)
	}
	if got := seen(); got != before {
		t.Fatalf("a fetch after the spare published:\n%s\nwant what it saw before:\n%s", got, before)
	}

	branch, err := e.NameRunBranch(ctx, "run-spare1", domain.DefaultBranchPrefix, "Fix login bug", "")
	if err != nil {
		t.Fatalf("NameRunBranch: %v", err)
	}
	got := seen()
	if strings.Contains(got, made) || strings.Contains(got, spareRefRoot) || !strings.Contains(got, "refs/fetched/heads/"+branch) {
		t.Fatalf("a fetch after the claim, which made %s:\n%s", branch, got)
	}

	if _, _, err = e.CreateSpareCheckoutAt(ctx, "ws1", "run-spare2", base, "main", domain.DefaultBranchPrefix, "", false); err != nil {
		t.Fatalf("CreateSpareCheckoutAt: %v", err)
	}
	if err = e.ReleaseSpareBranch(ctx, "ws1", "run-spare2"); err != nil {
		t.Fatalf("ReleaseSpareBranch: %v", err)
	}
	if after := seen(); after != got {
		t.Fatalf("a fetch after another spare was made and removed:\n%s\nwant what it saw before:\n%s", after, got)
	}
}
