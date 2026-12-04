package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A publish that only moves a large file the branch already holds to
// another directory is charged nothing for the file: the pack carries only
// objects the workspace repository lacks.
func TestAPublishThatMovesAFileIsNotChargedForIt(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "move", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(checkout, "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "old/a.bin", 100_000)
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatalf("PublishRunBranch of the file: %v", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	if err = os.MkdirAll(filepath.Join(checkout, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "mv", "old/a.bin", "new/b.bin")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "-m", "move")...)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("PublishRunBranch of the move = %q, %v; want %s published", got, err, head)
	}
}

// A refused HEAD is counted again once the bound changes, so a raise that
// the pack now fits, because another ref has come to hold part of it,
// publishes it.
func TestARaisedBoundCountsARefusedHeadAgain(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "two files", "")
	if err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "one.bin", 60_000)
	head := commitRandom(t, checkout, "two.bin", 60_000)
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal", err)
	}
	runCheckoutGit(t, repo, "fetch", "--quiet", checkout, first+":refs/heads/other")
	runCheckoutGit(t, repo, "config", boundKey, "80000")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("PublishRunBranch at a bound the rest fits = %q, %v; want %s", got, err, head)
	}
}

// A session's publish, as it ends, reaches every repository of the session,
// even when the main one's is refused.
func TestPublishReachesExtrasWhenTheMainPublishIsRefused(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	if _, err := e.InitWorkspaceRepo(ctx, "ws2"); err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws2")
	main, _, err := e.CreateRunCheckout(ctx, "ws1", "run-multi", "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, extraBranch, err := e.CreateRunCheckout(ctx, "ws2", domain.RepoKey("run-multi", 1), "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err = os.WriteFile(filepath.Join(main, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(extra, "note.txt"), []byte("one line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run-multi", "wip", domain.GitIdentity{Name: "Test", Email: "test@example.com"}, nil); err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if _, err = e.PublishRunBranch(ctx, "run-multi"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want the main repository's refusal", err)
	}
	extraRepo, err := e.repoPath("ws2")
	if err != nil {
		t.Fatal(err)
	}
	head := runCheckoutGit(t, extra, "rev-parse", "HEAD")
	if tip := runCheckoutGit(t, extraRepo, "rev-parse", "refs/heads/"+extraBranch); tip != head {
		t.Fatalf("the extra repository's %s = %s, want its commit %s", extraBranch, tip, head)
	}
}

// A publish whose pack stops arriving ends after the publish's idle window.
func TestAPublishWhosePackStopsArrivingEnds(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" pack-objects \"*) sleep 30 ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, _ := boundEngineWith(t, wrapper)
	e.publishIdle = 300 * time.Millisecond
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "stalled", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "small.bin", 100)
	done := make(chan error, 1)
	go func() {
		_, publishErr := e.PublishRunBranch(context.WithoutCancel(ctx), "run1")
		done <- publishErr
	}()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("a publish whose pack never arrived succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a publish whose pack stopped arriving was still running after 10s")
	}
}

// A publish into a workspace repository that checks the objects it fetches
// (fetch.fsckObjects) checks the session's objects the same way, with the
// repository's own severities.
func TestAPublishChecksObjectsAsTheWorkspaceFetches(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "fsck", "")
	if err != nil {
		t.Fatal(err)
	}
	tree := runCheckoutGit(t, checkout, "rev-parse", "HEAD^{tree}")
	parent := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	object := "tree " + tree + "\nparent " + parent + "\nauthor Test <test@example.com> notadate +0000\ncommitter Test <test@example.com> 1700000000 +0000\n\nbad date\n"
	write := exec.Command("git", "-C", checkout, "hash-object", "--literally", "-w", "-t", "commit", "--stdin")
	write.Stdin = strings.NewReader(object)
	out, err := write.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	bad := strings.TrimSpace(string(out))
	runCheckoutGit(t, checkout, "reset", "--quiet", "--soft", bad)
	runCheckoutGit(t, repo, "config", "fetch.fsckObjects", "true")
	if _, err = e.PublishRunBranch(ctx, "run1"); err == nil {
		t.Fatal("a commit with a malformed author date was published into a repository that checks what it fetches")
	}
	runCheckoutGit(t, repo, "config", "fetch.fsck.badDate", "ignore")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != bad {
		t.Fatalf("PublishRunBranch with badDate ignored = %q, %v; want %s", got, err, bad)
	}
}
