package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	script := "#!/bin/sh\ncase \" $* \" in */checked-objects/check-*) ;; *\" pack-objects \"*) exec sleep 30 ;; esac\nexec git \"$@\"\n"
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
		if err == nil || !strings.Contains(err.Error(), "no pack bytes arrived for 300ms") {
			t.Fatalf("a publish whose pack never arrived = %v, want it ended for no pack bytes", err)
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

// Checkout cleanup moves the branch only from the tip it checked: a member's
// push that lands after the check, and does not hold the session's HEAD,
// stays, and so does the checkout.
func TestCleanupPublishesOnlyFromTheTipItChecked(t *testing.T) {
	dir := t.TempDir()
	push, pushed := filepath.Join(dir, "push"), filepath.Join(dir, "pushed")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" merge-base \"*) if [ -f '" + push + "' ] && [ ! -f '" + pushed + "' ]; then touch '" + pushed + "'; sh '" + push + "'; fi ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "race", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "small.bin", 100)
	ref := "refs/heads/" + branch
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	if err = os.WriteFile(push, []byte("env -u GIT_OBJECT_DIRECTORY -u GIT_ALTERNATE_OBJECT_DIRECTORIES git -C '"+repo+"' update-ref "+ref+" "+member+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil {
		t.Fatal("RemoveRunCheckout = nil, want the checkout kept beside the member's push")
	}
	if _, statErr := os.Stat(pushed); statErr != nil {
		t.Fatalf("the member's push never ran: %v", statErr)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s after cleanup, want the member's push %s", branch, tip, member)
	}
	if _, err = os.Stat(checkout); err != nil {
		t.Fatalf("checkout removed beside a diverged branch: %v", err)
	}
}

// Once the whole pack has arrived, a publish waits for index-pack up to its
// indexing bound, whatever the bound on a pack that stops arriving.
func TestAPublishWaitsForIndexingAfterThePackArrived(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" index-pack \"*) git \"$@\"; rc=$?; sleep 1; exit $rc ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, _ := boundEngineWith(t, wrapper)
	e.publishIdle = 300 * time.Millisecond
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "slow index", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("PublishRunBranch with a slow index-pack = %q, %v; want %s", got, err, head)
	}
}

// Checkout cleanup's publish is not cut at the removal's deadline: a pack
// still on its way when the deadline passes is published.
func TestCleanupsPublishOutlivesTheRemovalDeadline(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in */checked-objects/check-*) ;; *\" pack-objects \"*) sleep 1 ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	checkout, branch, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "slow pack", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	// The removal after the publish runs under the deadline, which has passed.
	removeErr := e.RemoveRunCheckout(ctx, "run1")
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s after cleanup under a deadline shorter than its publish (%v), want %s", branch, tip, removeErr, head)
	}
	if err = e.RemoveRunCheckout(t.Context(), "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once published: %v", err)
	}
}

// Checkout cleanup publishes an amend of a tip the session published itself:
// the session rewrote its own commit, which no member holds.
func TestCleanupPublishesAnAmendOfATipTheSessionPublished(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "amend", "")
	if err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "small.bin", 100)
	if got, pubErr := e.PublishRunBranch(ctx, "run1"); pubErr != nil || got != first {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, pubErr, first)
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

// A publish stops at the main repository's failure, as before the bound,
// unless the failure is a refusal at the bound: only then are the extra
// repositories published anyway.
func TestPublishStopsAtAMainFailureOtherThanTheBound(t *testing.T) {
	e, _, _ := boundEngine(t)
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
	extraRepo, err := e.repoPath("ws2")
	if err != nil {
		t.Fatal(err)
	}
	before := runCheckoutGit(t, extraRepo, "rev-parse", "refs/heads/"+extraBranch)
	commitRandom(t, extra, "note.bin", 100)
	if err = os.WriteFile(filepath.Join(main, ".git", "HEAD"), []byte("not a ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.PublishRunBranch(ctx, "run-multi"); err == nil {
		t.Fatal("PublishRunBranch with an unreadable main HEAD = nil, want its error")
	}
	if tip := runCheckoutGit(t, extraRepo, "rev-parse", "refs/heads/"+extraBranch); tip != before {
		t.Fatalf("the extra repository's %s moved to %s past the main repository's failure, want it at %s", extraBranch, tip, before)
	}
}

// A watch that starts while its branch cannot be read takes the HEAD as
// not yet published, and publishes it once the branch reads.
func TestAWatchThatCannotReadItsBranchPublishesOnceItCan(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	head := commitRandom(t, checkout, "big.bin", 100_000)
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal", err)
	}
	dir := t.TempDir()
	fail := filepath.Join(dir, "fail")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" rev-parse --verify --quiet refs/heads/" + branch + " \"*) if [ -f '" + fail + "' ]; then mv '" + fail + "' '" + fail + ".done'; echo 'fatal: cannot read the branch' >&2; exit 128; fi ;; esac\nexec git \"$@\"\n"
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
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = restarted.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(fail + ".done"); statErr != nil {
		t.Fatalf("the watch never read its branch through the failing read: %v", statErr)
	}
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch) == head })
}

// With its diff watch running, a session that amends a commit it published
// into one over the bound has the amend published by cleanup once the bound
// is raised: the snapshots the watch takes between do not lose the tip the
// session published.
func TestCleanupPublishesAnAmendWhileTheWatchSnapshots(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "amend", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "small.bin", 100)
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch) == first })
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(checkout, "draft.txt"), []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		out, _ := exec.Command("git", "-C", store, "cat-file", "-t", snapshotPublishedRef).Output()
		return strings.TrimSpace(string(out)) == "tree"
	})
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err = os.WriteFile(filepath.Join(checkout, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "big.bin")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "--amend", "--no-edit")...)
	amend := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	e.StopDiffWatch("run1")
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once the bound is raised: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != amend {
		t.Fatalf("%s = %s after cleanup, want the amend %s", branch, tip, amend)
	}
}

// The tip a publish records stays out of the session's diff history: once
// the checkout goes, the session's patch still renders, and its store
// keeps none of the workspace's own history.
func TestThePublishedTipStaysOutOfTheDiffHistory(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	work := filepath.Join(t.TempDir(), "work")
	runCheckoutGit(t, filepath.Dir(work), "clone", "--quiet", repo, work)
	commitRandom(t, work, "history.bin", 200_000)
	runCheckoutGit(t, work, "push", "--quiet", "origin", "HEAD:main")
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "history", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch) == head })
	if err = os.WriteFile(filepath.Join(checkout, "draft.txt"), []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		out, _ := exec.Command("git", "-C", store, "cat-file", "-t", snapshotPublishedRef).Output()
		return strings.TrimSpace(string(out)) == "tree"
	})
	e.StopDiffWatch("run1")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if _, err = e.RunPatch(ctx, "run1", PatchRequest{}); err != nil {
		t.Fatalf("RunPatch of the ended session: %v", err)
	}
	for line := range strings.SplitSeq(runCheckoutGit(t, store, "count-objects", "-v"), "\n") {
		if kib, ok := strings.CutPrefix(line, "size-pack: "); ok {
			if n, convErr := strconv.Atoi(kib); convErr != nil || n >= 100 {
				t.Fatalf("the ended session's store packs %s KiB, want none of the workspace's 200 KB history", kib)
			}
		}
	}
}

// A VM's import moves the branch only from the tip its caller checked: a
// member's push that landed since, and does not hold the HEAD, stays.
func TestAVMImportMovesTheBranchOnlyFromTheCheckedTip(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "import", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "data.bin", 1000)
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	have := runCheckoutGit(t, repo, "rev-parse", ref)
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, member)
	if _, err = e.importVMHead(ctx, "run1", meta, repo, filepath.Join(checkout, ".git"), head, have, defaultPublishBound); err == nil {
		t.Fatal("importVMHead over a member's push since the check = nil, want the move refused")
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s, want the member's push %s", branch, tip, member)
	}
}

// CommitAll commits every extra repository even when the main one's commit
// fails.
func TestCommitAllReachesExtrasWhenTheMainCommitFails(t *testing.T) {
	e, _, _ := boundEngine(t)
	ctx := t.Context()
	main, _, err := e.CreateRunCheckout(ctx, "ws1", "run-multi", "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, _, err := e.CreateRunCheckout(ctx, "ws1", domain.RepoKey("run-multi", 1), "main", "multi", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{main, extra} {
		if err = os.WriteFile(filepath.Join(dir, "work.txt"), []byte("unsaved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// git cannot take the main checkout's index while this lock is there.
	if err = os.WriteFile(filepath.Join(main, ".git", "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CommitAll(ctx, "run-multi", "wip", domain.GitIdentity{Name: "Test", Email: "test@example.com"}, nil); err == nil {
		t.Fatal("CommitAll with the main checkout's index locked = nil, want its error")
	}
	status, err := exec.Command("git", "-C", extra, "status", "--porcelain").Output()
	if err != nil || len(status) != 0 {
		t.Fatalf("extra after CommitAll: status %q, %v; want committed", status, err)
	}
}

// An import over the bound reserves no more of the disk than the bound
// lets it write: past that, the bound refuses it.
func TestAVMImportReservesNoMoreThanItsBoundLetsItWrite(t *testing.T) {
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" index-pack \"*) touch '" + started + "'; while [ ! -f '" + release + "' ]; do sleep 0.05; done ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "import", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "big.bin", 1_000_000)
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	have := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch)
	imported := make(chan error, 1)
	go func() {
		_, importErr := e.importVMHead(ctx, "run1", meta, repo, filepath.Join(checkout, ".git"), head, have, 20000)
		imported <- importErr
	}()
	waitFor(t, func() bool { _, statErr := os.Stat(started); return statErr == nil })
	e.vmReceiveMu.Lock()
	reserved := e.vmReceiveReserved
	e.vmReceiveMu.Unlock()
	if err = os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = <-imported; !errors.Is(err, errPackTooLarge) {
		t.Fatalf("importVMHead of a 1 MB HEAD at a 20000-byte bound = %v, want the bound's refusal", err)
	}
	if reserved > 20000 {
		t.Fatalf("the import held %d bytes of the free disk, want no more than the 20000 its bound lets it write", reserved)
	}
}
