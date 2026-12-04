package gitengine

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

// A watch that starts while its branch cannot be read does not move the
// branch back from a member's push past the HEAD: it reads the branch again
// before it publishes.
func TestAWatchThatCannotReadItsBranchKeepsAMembersPush(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "member", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	if got, pubErr := e.PublishRunBranch(ctx, "run1"); pubErr != nil || got != head {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, pubErr, head)
	}
	ref := "refs/heads/" + branch
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, member)
	dir := t.TempDir()
	fail, reads := filepath.Join(dir, "fail"), filepath.Join(dir, "reads")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" rev-parse --verify --quiet " + ref + " \"*) echo >> '" + reads + "'; if [ -f '" + fail + "' ]; then mv '" + fail + "' '" + fail + ".done'; echo 'fatal: cannot read the branch' >&2; exit 128; fi ;; esac\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(fail, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.GitPath = wrapper
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if err = restarted.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(fail + ".done"); statErr != nil {
		t.Fatalf("the watch never read its branch through the failing read: %v", statErr)
	}
	waitFor(t, func() bool {
		data, _ := os.ReadFile(reads)
		return strings.Count(string(data), "\n") >= 2
	})
	restarted.StopDiffWatch("run1")
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s, want the member's push %s", branch, tip, member)
	}
}

// Publishing an ended session's kept main checkout, as a parent's fetch of
// its ended subsession does, is not held up by an extra repository whose
// commits are over its own workspace's bound: the fetch copies the main
// branch alone.
func TestPublishKeptBranchLeavesTheExtrasOut(t *testing.T) {
	e, _, _ := boundEngine(t)
	ctx := t.Context()
	extraRepo, err := e.InitWorkspaceRepo(ctx, "ws2")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws2")
	main, branch, err := e.CreateRunCheckout(ctx, "ws1", "run-multi", "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, _, err := e.CreateRunCheckout(ctx, "ws2", domain.RepoKey("run-multi", 1), "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, extraRepo, "config", boundKey, "20000")
	head := commitRandom(t, main, "small.bin", 100)
	commitRandom(t, extra, "big.bin", 100_000)
	if _, err = e.PublishRunBranch(ctx, "run-multi"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want the extra repository's refusal", err)
	}
	if err = e.PublishKeptBranch(ctx, "run-multi"); err != nil {
		t.Fatalf("publishing the kept main checkout = %v, want nil beside the extra's refusal", err)
	}
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
}
