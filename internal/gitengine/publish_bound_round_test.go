package gitengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// A publish moves the branch to the HEAD it checked against the bound, even
// when a concurrent publish stages a larger HEAD in the same store meanwhile.
func TestPublishMovesTheBranchOnlyToTheCheckedHead(t *testing.T) {
	dir := t.TempDir()
	hook := filepath.Join(dir, "hook")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" index-pack \"*) [ -f '" + hook + "' ] && sh '" + hook + "' ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "race", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "checkout", "--quiet", "-b", "side")
	big := commitRandom(t, checkout, "big.bin", 100_000)
	runCheckoutGit(t, checkout, "checkout", "--quiet", branch)
	small := commitRandom(t, checkout, "small.bin", 100)
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	// While the first publish indexes what it checked, another stages big.
	moved := filepath.Join(dir, "moved")
	move := "env -u GIT_OBJECT_DIRECTORY git -C '" + store + "' update-ref refs/heads/" + branch + " " + big + " && touch '" + moved + "'\n"
	if err = os.WriteFile(hook, []byte(move), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := e.PublishRunBranch(ctx, "run1")
	if _, statErr := os.Stat(moved); statErr != nil {
		t.Fatalf("the concurrent stage never ran: %v", statErr)
	}
	if err != nil {
		t.Fatalf("PublishRunBranch: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); got != small || tip != small {
		t.Fatalf("publish of %s returned %s and left the branch at %s; the concurrently staged %s bypassed the bound", small, got, tip, big)
	}
}

// A retry of a refused HEAD packs nothing while the bound is unchanged, and
// a new bound counts it again once, whether or not it passes the counted
// size.
func TestARefusedHeadIsPackedAgainOnlyForANewBound(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "packs")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" pack-objects \"*) echo >> '" + count + "' ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "big.bin", 100_000)
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	packs := func() int {
		data, _ := os.ReadFile(count)
		return strings.Count(string(data), "\n")
	}
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal", err)
	}
	refused := packs()
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) || packs() != refused {
		t.Fatalf("retry at the same bound = %v after %d packs, want the refusal with no pack after the first %d", err, packs(), refused)
	}
	runCheckoutGit(t, repo, "config", boundKey, "50000")
	if _, err = e.PublishRunBranch(ctx, "run1"); err == nil || !strings.Contains(err.Error(), "over 50000 bytes") || packs() != refused+1 {
		t.Fatalf("retry at a new bound = %v after %d packs, want the refusal at the new bound counted by one new pack after %d", err, packs(), refused)
	}
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) || packs() != refused+1 {
		t.Fatalf("retry at that bound = %v after %d packs, want the refusal with no pack after %d", err, packs(), refused+1)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("retry past the size = %q, %v; want %s published", got, err, head)
	}
}

// A refused HEAD is counted again only for a new HEAD or bound. Another
// ref's move, a member's push or even a branch that now holds the commits
// that made the pack too large, packs nothing; the session's next HEAD then
// costs only what no ref holds.
func TestARefusedHeadIsCountedAgainOnlyForANewHeadOrBound(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "packs")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" pack-objects \"*) echo >> '" + count + "' ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	packs := func() int {
		data, _ := os.ReadFile(count)
		return strings.Count(string(data), "\n")
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	big := commitRandom(t, checkout, "big.bin", 100_000)
	commitRandom(t, checkout, "small.bin", 100)
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal", err)
	}
	refused := packs()
	push := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", "refs/heads/main", "-m", "a member's push", "refs/heads/main^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", "refs/heads/main", push)
	runCheckoutGit(t, repo, "fetch", "--quiet", checkout, big+":refs/heads/other")
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) || packs() != refused {
		t.Fatalf("retry after other refs moved = %v after %d packs, want the refusal with no pack after the first %d", err, packs(), refused)
	}
	head := commitRandom(t, checkout, "next.bin", 100)
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("PublishRunBranch of the next HEAD, whose large commit another branch holds = %q, %v; want %s", got, err, head)
	}
}

// A refusal whose pack could not be counted to its end before the deadline
// names what was counted as a floor.
func TestARefusalCountCutShortSaysAtLeast(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in */checked-objects/check-*) ;; *\" pack-objects \"*) git \"$@\"; exec sleep 60 ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "slow", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "big.bin", 100_000)
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) || !strings.Contains(err.Error(), "its new commits are at least ") {
		t.Fatalf("PublishRunBranch = %v, want a refusal naming a floor", err)
	}
}

// What a publish is charged leaves out what the workspace repository already
// holds, even from a branch that moved on after the session fetched it.
func TestPublishChargesOnlyWhatTheWorkspaceLacks(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	work := t.TempDir()
	runCheckoutGit(t, work, "clone", "--quiet", repo, work)
	runCheckoutGit(t, work, "checkout", "--quiet", "-b", "feature")
	feature := commitRandom(t, work, "big.bin", 100_000)
	runCheckoutGit(t, work, "push", "--quiet", "origin", "feature")
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "merge", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, work, "later.bin", 100)
	runCheckoutGit(t, work, "push", "--quiet", "origin", "feature")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "merge", "--quiet", "--no-ff", "--no-edit", feature)...)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("publishing a merge of what the repository holds = %q, %v; want %s", got, err, head)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
}

// Checkout cleanup keeps a checkout whose commits were refused, and the first
// cleanup after the bound is raised publishes them before removing it.
func TestCleanupKeepsAnUnpublishedCheckout(t *testing.T) {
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
	if err = e.RemoveRunCheckout(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("RemoveRunCheckout = %v, want the checkout kept for its refused commits", err)
	}
	if _, err = os.Stat(checkout); err != nil {
		t.Fatalf("checkout of unpublished commits removed: %v", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout after raising: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s after cleanup, want %s", branch, tip, head)
	}
	if _, err = os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout survived cleanup after its commits published: %v", err)
	}
}

// Checkout cleanup keeps a checkout whose unpublished commits it could not
// publish for any reason, not only the bound: here git cannot read the bound.
func TestCleanupKeepsACheckoutItCouldNotPublish(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "small file", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	runCheckoutGit(t, repo, "config", boundKey, "a-lot")
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil || !strings.Contains(err.Error(), "read "+boundKey) {
		t.Fatalf("RemoveRunCheckout = %v, want the checkout kept and the publish's error", err)
	}
	if _, err = os.Stat(checkout); err != nil {
		t.Fatalf("checkout of unpublished commits removed: %v", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once the bound reads: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s after cleanup, want %s", branch, tip, head)
	}
}

// Checkout cleanup does not bring back a session branch a member deleted,
// and keeps the checkout while no ref holds its HEAD. Once one does, the
// checkout goes.
func TestCleanupKeepsTheCheckoutOfADeletedBranch(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "dropped", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "small.bin", 100)
	runCheckoutGit(t, repo, "update-ref", "-d", "refs/heads/"+branch)
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil {
		t.Fatal("RemoveRunCheckout = nil, want the checkout kept: no ref holds its HEAD")
	}
	if _, err = os.Stat(checkout); err != nil {
		t.Fatalf("checkout whose HEAD no ref holds removed: %v", err)
	}
	if out, readErr := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Output(); readErr == nil {
		t.Fatalf("cleanup brought back the deleted %s at %s", branch, out)
	}
	runCheckoutGit(t, repo, "fetch", "--quiet", checkout, head+":refs/heads/merged")
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once another branch holds its HEAD: %v", err)
	}
	if _, err = os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout survived cleanup once another branch held its HEAD: %v", err)
	}
}

// Checkout cleanup publishes only a fast-forward of the branch. A member's
// push that does not hold the session's HEAD stays, and so does the
// checkout.
func TestCleanupLeavesAMembersDivergedPushAndKeepsTheCheckout(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "diverged", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "small.bin", 100)
	ref := "refs/heads/" + branch
	push := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, push)
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil {
		t.Fatal("RemoveRunCheckout = nil, want the checkout kept beside the member's push")
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != push {
		t.Fatalf("%s = %s after cleanup, want the member's push %s", branch, tip, push)
	}
	if _, err = os.Stat(checkout); err != nil {
		t.Fatalf("checkout removed beside a diverged branch: %v", err)
	}
}

// Checkout cleanup keeps the checkout when it cannot read the session's
// branch, rather than taking the failure for a deleted branch.
func TestCleanupKeepsTheCheckoutWhenTheBranchCannotBeRead(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "unreadable", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "small.bin", 100)
	config := filepath.Join(repo, "config")
	good, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config, append(slices.Clone(good), "[broken\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(ctx, "run1"); err == nil {
		t.Fatal("RemoveRunCheckout = nil, want the checkout kept: the branch could not be read")
	}
	if _, err = os.Stat(checkout); err != nil {
		t.Fatalf("checkout removed when its branch could not be read: %v", err)
	}
	if err = os.WriteFile(config, good, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("RemoveRunCheckout once the branch reads: %v", err)
	}
}

// A watch started after a restart publishes a HEAD whose publish was refused
// once the bound is raised, with no new commit.
func TestRestartedWatchPublishesARefusedHead(t *testing.T) {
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
	restarted, err := New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = restarted.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch) == head })
}

// The import of a VM's staged HEAD into the workspace repository holds a
// share of the server's free disk while it writes, as the copy from the VM
// does, so imports and copies running together cannot each spend the same
// free space. The share is about what the import writes, never the
// workspace's bound or a copy's cap: an import into a workspace with no
// bound leaves the rest of the disk to every other workspace's receives.
func TestAVMImportReservesTheDiskItWrites(t *testing.T) {
	dir := t.TempDir()
	if free, err := disk.Free(dir); err != nil || free < uint64(4*maxVMPackBytes) {
		t.Skipf("needs %d bytes of free disk; free = %d, %v", 4*maxVMPackBytes, free, err)
	}
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in */checked-objects/check-*) ;; *\" index-pack \"*) touch '" + started + "'; while [ ! -f '" + release + "' ]; do sleep 0.05; done ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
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
	have := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch)
	runCheckoutGit(t, repo, "config", boundKey, "0")
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.InitWorkspaceRepo(ctx, "ws2")
	if err != nil {
		t.Fatal(err)
	}
	imported := make(chan error, 1)
	go func() {
		_, importErr := e.importVMHead(ctx, "run1", meta, repo, filepath.Join(checkout, ".git"), head, have, bound)
		imported <- importErr
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, statErr := os.Stat(started); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the import never reached its index-pack")
		}
	}
	e.vmReceiveMu.Lock()
	reserved := e.vmReceiveReserved
	e.vmReceiveMu.Unlock()
	snapshotGrant, snapshotErr := e.reserveVMReceive(other, maxVMPackBytes)
	if snapshotErr == nil {
		e.releaseVMReceive(snapshotGrant)
	}
	if err = os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = <-imported; err != nil {
		t.Fatalf("importVMHead: %v", err)
	}
	if reserved == 0 {
		t.Fatal("the import wrote into the workspace repository holding no share of the free disk")
	}
	if reserved > 4<<20 {
		t.Fatalf("the import of a 1000-byte commit held %d bytes of the free disk, want about what it writes", reserved)
	}
	if snapshotErr != nil || snapshotGrant != maxVMPackBytes {
		t.Fatalf("a snapshot receive into another workspace during the import got %d bytes, %v; want %d (the import holds %d)", snapshotGrant, snapshotErr, maxVMPackBytes, reserved)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
}

// The evidence gc, which prunes every object no ref reaches, waits for a
// publish that has written its objects but not yet moved the branch.
func TestEvidenceGCWaitsForAPublishInFlight(t *testing.T) {
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in */checked-objects/check-*) ;; *\" index-pack \"*) touch '" + started + "'; while [ ! -f '" + release + "' ]; do sleep 0.05; done ;; esac\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "gc race", "")
	if err != nil {
		t.Fatal(err)
	}
	head := commitRandom(t, checkout, "data.bin", 1000)
	published := make(chan error, 1)
	go func() {
		_, publishErr := e.PublishRunBranch(ctx, "run1")
		published <- publishErr
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, statErr := os.Stat(started); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the publish never reached its index-pack")
		}
	}
	pruned := make(chan error, 1)
	go func() { pruned <- e.pruneEvidence(ctx, "ws1") }()
	select {
	case pruneErr := <-pruned:
		t.Errorf("the evidence gc ran while a publish was in flight: %v", pruneErr)
	case <-time.After(time.Second):
	}
	if err = os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = <-published; err != nil {
		t.Fatalf("PublishRunBranch: %v", err)
	}
	if err = <-pruned; err != nil {
		t.Fatalf("pruneEvidence: %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != head {
		t.Fatalf("%s = %s, want %s", branch, tip, head)
	}
	runCheckoutGit(t, repo, "fsck", "--connectivity-only", "--no-dangling")
}

// A watch started after a restart leaves alone a branch a member pushed
// past the session's published HEAD.
func TestRestartedWatchKeepsAMembersPushPastTheHead(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "shared", "")
	if err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "agent.bin", 100)
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	runCheckoutGit(t, work, "clone", "--quiet", "--branch", branch, repo, work)
	member := commitRandom(t, work, "member.bin", 100)
	runCheckoutGit(t, work, "push", "--quiet", "origin", branch)
	restarted, err := New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if err = restarted.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != member {
		t.Fatalf("%s = %s after the restart, want the member's %s", branch, tip, member)
	}
}

// A refusal remembered for a HEAD does not outlive its publish: lowering the
// bound again does not refuse a HEAD the branch already holds.
func TestAPublishedHeadIsNotRefusedFromMemory(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	head := commitRandom(t, checkout, "big.bin", 100_000)
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatalf("PublishRunBranch after raising: %v", err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("publishing the already published %s at the old bound = %q, %v", head, got, err)
	}
}

// A refusal the session could not be told, its inbox full, is told on the
// next retry of the same HEAD.
func TestARefusalThatCouldNotBeToldIsToldOnRetry(t *testing.T) {
	e, told, repo := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	told.mu.Lock()
	told.full = 1
	told.mu.Unlock()
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) || !strings.Contains(err.Error(), "inbox full") {
		t.Fatalf("PublishRunBranch = %v, want a refusal that could not be told", err)
	}
	if _, err = e.PublishRunBranch(ctx, "run1"); !errors.Is(err, errPackTooLarge) {
		t.Fatalf("retry = %v, want the same refusal", err)
	}
	if msgs := told.messages(); len(msgs) != 1 {
		t.Fatalf("session told %d times after its inbox had room, want once: %q", len(msgs), msgs)
	}
}
