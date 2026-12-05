package gitengine

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TestCommitPublishEvidenceAndHistoryRefuseAnObjectTheSessionDoesNotHold
// commits, publishes, captures as evidence and keeps as detached history a
// checkout whose index names a blob only the workspace repository holds:
// the checkout lacks it, holds other content under its id loose or in a
// pack, or also holds, under the id of a folder of its fork point, a tree
// that lists it. Each move is refused and a history whose snapshot names
// the blob borrows nothing; the checkout's objects and the history's patch
// do not hold that blob's content, and no ref of the workspace repository
// reaches it.
func TestCommitPublishEvidenceAndHistoryRefuseAnObjectTheSessionDoesNotHold(t *testing.T) {
	puts := []struct {
		name string
		put  func(t *testing.T, checkout, id string)
	}{
		{"absent", func(*testing.T, string, string) {}},
		{"loose", func(t *testing.T, checkout, id string) { putUnder(t, checkout, id, false) }},
		{"packed", func(t *testing.T, checkout, id string) { putUnder(t, checkout, id, true) }},
		{"fork-point folder", func(t *testing.T, checkout, id string) {
			putTreeUnder(t, checkout, runCheckoutGit(t, checkout, "rev-parse", "HEAD:sub"), id)
			putUnder(t, checkout, id, false)
		}},
	}
	for _, step := range []string{"commit", "publish", "evidence", "history"} {
		for _, c := range puts {
			t.Run(step+"/"+c.name, func(t *testing.T) {
				e := newUnitEngine(t)
				seedEvidenceWorkspace(t, e, "ws-held")
				repo, err := e.repoPath("ws-held")
				if err != nil {
					t.Fatal(err)
				}
				work := t.TempDir()
				gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
				putFile(t, filepath.Join(work, "sub", "a.txt"), "made-up a\n")
				gitFileTest(t, work, "add", "-A")
				gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "sub")
				gitFileTest(t, work, "push", "-q", repo, "HEAD:refs/heads/main")
				checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-held", "run-held", "main", "write", "")
				if err != nil {
					t.Fatal(err)
				}
				hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
				marker := "made-up held only by the workspace repository " + rand.Text() + "\n"
				hash.Stdin = strings.NewReader(marker)
				out, err := hash.Output()
				if err != nil {
					t.Fatalf("git hash-object: %v", err)
				}
				id := strings.TrimSpace(string(out))
				c.put(t, checkout, id)
				runCheckoutGit(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
				runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "held.txt")
				ctx := t.Context()
				var shown string
				switch step {
				case "commit":
					_, err = e.CommitAll(ctx, "run-held", "made-up", domain.GitIdentity{}, nil)
				case "publish":
					tree := runCheckoutGit(t, checkout, "write-tree", "--missing-ok")
					commit := runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit-tree", tree, "-p", "HEAD", "-m", "made-up")
					runCheckoutGit(t, checkout, "update-ref", "HEAD", commit)
					_, err = e.PublishRunBranch(ctx, "run-held")
				case "evidence":
					_, err = e.CaptureEvidence(ctx, "run-held", "packet-held")
				default:
					_, snapErr := e.writeWatchSnapshot(ctx, "run-held", checkout, "", func(string) error { return nil })
					t.Logf("snapshot: %v", snapErr)
					if err = e.detachSnapshotStore(ctx, "run-held", checkout); err != nil {
						t.Fatalf("detach: %v", err)
					}
					if err = os.RemoveAll(checkout); err != nil {
						t.Fatal(err)
					}
					var patch Patch
					patch, err = e.recordedPatch(ctx, "run-held", "", 1<<20)
					shown = patch.Text
					store, storeErr := e.snapshotStorePath("run-held")
					if storeErr != nil {
						t.Fatal(storeErr)
					}
					// A snapshot that names the blob keeps the history from
					// borrowing.
					if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || snapErr == nil && borrowed != "" {
						t.Fatalf("the history borrows %q (%v)", borrowed, borrowErr)
					}
				}
				t.Logf("%s: %v", step, err)
				if err == nil && step != "history" {
					t.Fatalf("%s took a %s naming %s", step, c.name, id)
				}
				if strings.Contains(shown, marker) {
					t.Fatalf("the history's patch shows the content of %s", id)
				}
				if reached := runCheckoutGit(t, repo, "rev-list", "--objects", "--all"); strings.Contains(reached, id) {
					t.Fatalf("a ref of the workspace repository reaches %s", id)
				}
				if step == "history" {
					return
				}
				held, err := exec.Command("git", "--git-dir", filepath.Join(checkout, ".git"), "cat-file", "--batch-all-objects", "--batch").Output()
				if err != nil {
					t.Fatalf("read the checkout's objects: %v", err)
				}
				if strings.Contains(string(held), marker) {
					t.Fatalf("the checkout's objects hold the content of %s", id)
				}
			})
		}
	}
}

// putTreeUnder makes the checkout hold, in a pack whose index lists it
// under id, a made-up tree listing blob as file.txt.
func putTreeUnder(t *testing.T, checkout, id, blob string) {
	t.Helper()
	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	mktree := exec.Command("git", "-C", other, "mktree", "--missing")
	mktree.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	mktree.Stdin = strings.NewReader("100644 blob " + blob + "\tfile.txt\n")
	out, err := mktree.Output()
	if err != nil {
		t.Fatalf("git mktree: %v", err)
	}
	putPackUnder(t, checkout, other, strings.TrimSpace(string(out)), id)
}

// putUnder makes the checkout hold a made-up blob under id: as a loose
// object file, or in a pack whose index lists it under id.
func putUnder(t *testing.T, checkout, id string, packed bool) {
	t.Helper()
	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	putFile(t, filepath.Join(other, "other.txt"), "made-up other content\n")
	blob := runCheckoutGit(t, other, "hash-object", "-w", "other.txt")
	objects := filepath.Join(checkout, ".git", "objects")
	if !packed {
		data, err := os.ReadFile(filepath.Join(other, ".git", "objects", blob[:2], blob[2:]))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(filepath.Join(objects, id[:2]), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(objects, id[:2], id[2:]), data, 0o444); err != nil {
			t.Fatal(err)
		}
		return
	}
	putPackUnder(t, checkout, other, blob, id)
}

// putPackUnder puts into the checkout a pack of object, from the
// repository at other, whose index lists it under id.
func putPackUnder(t *testing.T, checkout, other, object, id string) {
	t.Helper()
	pack := exec.Command("git", "-C", other, "pack-objects", "-q", filepath.Join(other, "one"))
	pack.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	pack.Stdin = strings.NewReader(object + "\n")
	out, err := pack.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	name := strings.TrimSpace(string(out))
	data, err := os.ReadFile(filepath.Join(other, "one-"+name+".pack"))
	if err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(other, "one-"+name+".idx"))
	if err != nil {
		t.Fatal(err)
	}
	// A version 2 index of one object: a header, a fan-out table counting
	// it from its id's first byte on, then its id.
	raw, err := hex.DecodeString(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 256 {
		var count uint32
		if i >= int(raw[0]) {
			count = 1
		}
		binary.BigEndian.PutUint32(index[8+4*i:], count)
	}
	copy(index[8+4*256:], raw)
	objects := filepath.Join(checkout, ".git", "objects")
	for ext, content := range map[string][]byte{".pack": data, ".idx": index} {
		if err = os.WriteFile(filepath.Join(objects, "pack", "pack-"+name+ext), content, 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCommitOfContentTheWorkspaceGainedLater commits a file whose content
// the workspace repository gained after the checkout was made, as when
// another session published the same file: the commit succeeds and the
// checkout holds the blob.
func TestCommitOfContentTheWorkspaceGainedLater(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-later", "run-later")
	repo, err := e.repoPath("ws-later")
	if err != nil {
		t.Fatal(err)
	}
	content := "made-up content another session published " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(content)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	putFile(t, filepath.Join(checkout, "same.txt"), content)
	commit, err := e.CommitAll(t.Context(), "run-later", "made-up", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", commit+":same.txt"); got != id {
		t.Fatalf("same.txt is %s in the commit, want %s", got, id)
	}
	runCheckoutGit(t, checkout, "cat-file", "-e", id)
}

// TestADetachedHistoryHoldsObjectsOnlyUnderTheirOwnIDs snapshots a checkout
// whose index names a blob only the workspace repository holds, with other
// content under that id in the checkout, and detaches its history as
// checkout removal does: the history's own objects do not hold that id, and
// a capture after it is refused.
func TestADetachedHistoryHoldsObjectsOnlyUnderTheirOwnIDs(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-detach", "run-detach")
	repo, err := e.repoPath("ws-detach")
	if err != nil {
		t.Fatal(err)
	}
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader("made-up held only by the workspace repository " + rand.Text() + "\n")
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	putUnder(t, checkout, id, false)
	runCheckoutGit(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
	runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "held.txt")
	ctx := t.Context()
	if _, err = e.writeWatchSnapshot(ctx, "run-detach", checkout, "", func(string) error { return nil }); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = e.detachSnapshotStore(ctx, "run-detach", checkout); err != nil {
		t.Fatalf("detach: %v", err)
	}
	store, err := e.snapshotStorePath("run-detach")
	if err != nil {
		t.Fatal(err)
	}
	held, err := e.sessionHolds(ctx, "run-detach", store, "", []string{id})
	if err != nil {
		t.Fatal(err)
	}
	if held[id] {
		t.Fatalf("the detached history's own objects hold %s", id)
	}
	if _, err = e.CaptureEvidence(ctx, "run-detach", "packet-detach"); err == nil {
		t.Fatalf("captured evidence naming %s", id)
	}
	t.Logf("capture: %v", err)
	if reached := runCheckoutGit(t, repo, "rev-list", "--objects", "--all"); strings.Contains(reached, id) {
		t.Fatalf("a ref of the workspace repository reaches %s", id)
	}
}

// TestADetachedHistoryThatLacksAnObjectBorrowsNothing snapshots a
// checkout whose index names a blob only the workspace repository holds,
// with other content under its id loose in the checkout, then deletes that
// file and removes the checkout: the removal succeeds, the history borrows
// nothing, and its patch does not show the workspace repository's content.
func TestADetachedHistoryThatLacksAnObjectBorrowsNothing(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-gone", "run-gone")
	repo, err := e.repoPath("ws-gone")
	if err != nil {
		t.Fatal(err)
	}
	marker := "made-up held only by the workspace repository " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(marker)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	putUnder(t, checkout, id, false)
	runCheckoutGit(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
	runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "held.txt")
	ctx := t.Context()
	if _, err = e.writeWatchSnapshot(ctx, "run-gone", checkout, "", func(string) error { return nil }); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = os.Remove(filepath.Join(checkout, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(ctx, "run-gone"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	store, err := e.snapshotStorePath("run-gone")
	if err != nil {
		t.Fatal(err)
	}
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != "" {
		t.Fatalf("the history borrows %q (%v)", borrowed, borrowErr)
	}
	patch, err := e.recordedPatch(ctx, "run-gone", "", 1<<20)
	t.Logf("patch: %v", err)
	if strings.Contains(patch.Text, marker) {
		t.Fatalf("the history's patch shows the content of %s", id)
	}
}

// TestCommitOfALinkTheWorkspaceGainedLater commits a new link whose target
// the workspace repository holds as a blob, as when another session
// published the same link: the commit succeeds.
func TestCommitOfALinkTheWorkspaceGainedLater(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-link", "run-link")
	repo, err := e.repoPath("ws-link")
	if err != nil {
		t.Fatal(err)
	}
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader("AGENTS.md")
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	if err = os.Symlink("AGENTS.md", filepath.Join(checkout, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	commit, err := e.CommitAll(t.Context(), "run-link", "made-up", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "ls-tree", commit, "CLAUDE.md"); got != "120000 blob "+id+"\tCLAUDE.md" {
		t.Fatalf("CLAUDE.md in the commit is %q, want a link to blob %s", got, id)
	}
}

// TestASessionsOwnWorkMovesWhereItWasGiven merges a branch a member pushed
// and the session fetched, reverts a change, commits a link and a file
// another session published, then publishes, captures evidence and
// removes the checkout: each succeeds, and the removed checkout's history
// borrows the workspace repository's objects for the fork point.
func TestASessionsOwnWorkMovesWhereItWasGiven(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-own", "run-own")
	ctx := t.Context()
	repo, err := e.repoPath("ws-own")
	if err != nil {
		t.Fatal(err)
	}
	identity := []string{"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "core.hooksPath=/dev/null"}
	pushBranch(t, e, "ws-own", 2)
	if _, err = e.FetchRunBranch(ctx, "ws-own", "feature", "run-own", "refs/remotes/origin/feature"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	putFile(t, filepath.Join(checkout, "own.txt"), "made-up own work\n")
	if _, err = e.CommitAll(ctx, "run-own", "own work", domain.GitIdentity{}, nil); err != nil {
		t.Fatalf("commit: %v", err)
	}
	runCheckoutGit(t, checkout, append(identity, "merge", "-q", "--no-ff", "-m", "merge feature", "refs/remotes/origin/feature")...)
	putFile(t, filepath.Join(checkout, "file.txt"), "changed\n")
	changed, err := e.CommitAll(ctx, "run-own", "change", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("commit a change: %v", err)
	}
	runCheckoutGit(t, checkout, append(identity, "revert", "--no-edit", changed)...)
	content := "made-up content another session published " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(content)
	if _, err = hash.Output(); err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	putFile(t, filepath.Join(checkout, "same.txt"), content)
	if err = os.Symlink("own.txt", filepath.Join(checkout, "link.txt")); err != nil {
		t.Fatal(err)
	}
	head, err := e.CommitAll(ctx, "run-own", "more", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("commit after the revert: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "show", head+":file.txt"); got != "one\ntwo" {
		t.Fatalf("file.txt after the revert is %q", got)
	}
	published, err := e.PublishRunBranch(ctx, "run-own")
	if err != nil || published != head {
		t.Fatalf("publish: %s, %v; want %s", published, err, head)
	}
	if _, err = e.CaptureEvidence(ctx, "run-own", "packet-own"); err != nil {
		t.Fatalf("evidence: %v", err)
	}
	if _, err = e.writeWatchSnapshot(ctx, "run-own", checkout, "", func(string) error { return nil }); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = e.RemoveRunCheckout(ctx, "run-own"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	store, err := e.snapshotStorePath("run-own")
	if err != nil {
		t.Fatal(err)
	}
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != repo {
		t.Fatalf("the history borrows %q (%v), not the workspace repository", borrowed, borrowErr)
	}
	patch, err := e.recordedPatch(ctx, "run-own", "", 1<<20)
	if err != nil || !strings.Contains(patch.Text, "made-up own work") {
		t.Fatalf("the history's patch: %v\n%s", err, patch.Text)
	}
}

// TestARemovalThatStoppedAfterTheDetachFinishes removes a checkout whose
// history a removal that stopped halfway already detached: the removal
// succeeds and the checkout is gone.
func TestARemovalThatStoppedAfterTheDetachFinishes(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-again", "run-again")
	ctx := t.Context()
	putFile(t, filepath.Join(checkout, "new.txt"), "made-up new\n")
	if _, err := e.writeWatchSnapshot(ctx, "run-again", checkout, "", func(string) error { return nil }); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err := e.detachSnapshotStore(ctx, "run-again", checkout); err != nil {
		t.Fatalf("detach: %v", err)
	}
	if err := e.RemoveRunCheckout(ctx, "run-again"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(checkout); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the checkout is still there: %v", err)
	}
}

// TestASharedHistoryIsCheckedOnce removes two checkouts, so their histories
// borrow the workspace repository, then has one history's refs also reach a
// blob only the workspace repository holds and drops both marks, as a
// history shared before the mark has none. The check leaves the other
// history borrowing and gives this one its own copy of what it holds and of
// the fork point, borrowing nothing and no longer reading that blob. Each is
// marked, the counts are logged, and a marked history is not checked again.
func TestASharedHistoryIsCheckedOnce(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-checked", "run-checked")
	repo, err := e.repoPath("ws-checked")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	other, _, err := e.CreateRunCheckout(ctx, "ws-checked", "run-fine", "main", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	stores := map[domain.RunID]string{}
	for run, dir := range map[domain.RunID]string{"run-checked": checkout, "run-fine": other} {
		putFile(t, filepath.Join(dir, "new.txt"), "made-up new for "+string(run)+"\n")
		if _, err = e.writeWatchSnapshot(ctx, run, dir, "", func(string) error { return nil }); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		if err = e.RemoveRunCheckout(ctx, run); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if stores[run], err = e.snapshotStorePath(run); err != nil {
			t.Fatal(err)
		}
		if borrowed, borrowErr := e.borrowedRepo(stores[run]); borrowErr != nil || borrowed != repo {
			t.Fatalf("the history of %s borrows %q (%v)", run, borrowed, borrowErr)
		}
		if _, err = os.Stat(filepath.Join(stores[run], sharedChecked)); err != nil {
			t.Fatalf("the shared history of %s is not marked: %v", run, err)
		}
	}
	marker := "made-up held only by the workspace repository " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(marker)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	reach := func(run domain.RunID) {
		store := stores[run]
		mktree := exec.Command("git", "--git-dir", store, "mktree")
		mktree.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		mktree.Stdin = strings.NewReader("100644 blob " + id + "\theld.txt\n")
		tree, mktreeErr := mktree.Output()
		if mktreeErr != nil {
			t.Fatalf("git mktree: %v", mktreeErr)
		}
		runCheckoutGit(t, store, "--git-dir", store, "update-ref", "refs/aether/made-up", strings.TrimSpace(string(tree)))
	}
	reach("run-checked")
	for _, store := range stores {
		if err = os.Remove(filepath.Join(store, sharedChecked)); err != nil {
			t.Fatal(err)
		}
	}
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	if err = e.CheckSharedHistory(ctx); err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(logged.String(), "checked=2 kept_shared=1 unshared=1") {
		t.Fatalf("the check logged:\n%s", logged.String())
	}
	for run, store := range stores {
		if _, err = os.Stat(filepath.Join(store, sharedChecked)); err != nil {
			t.Fatalf("the checked history of %s is not marked: %v", run, err)
		}
	}
	if borrowed, borrowErr := e.borrowedRepo(stores["run-fine"]); borrowErr != nil || borrowed != repo {
		t.Fatalf("the history of run-fine borrows %q (%v)", borrowed, borrowErr)
	}
	store := stores["run-checked"]
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != "" {
		t.Fatalf("the history of run-checked borrows %q (%v)", borrowed, borrowErr)
	}
	if held, readErr := exec.Command("git", "--git-dir", store, "cat-file", "-p", id).Output(); readErr == nil || strings.Contains(string(held), marker) {
		t.Fatalf("the history of run-checked reads %s (%v)", id, readErr)
	}
	runCheckoutGit(t, store, "--git-dir", store, "rev-list", "--objects", "refs/aether/base")
	if pins := runCheckoutGit(t, repo, "--git-dir", repo, "for-each-ref", historyPinRoot+"run-checked"); pins != "" {
		t.Fatalf("the workspace repository still pins the fork point of run-checked: %s", pins)
	}
	reach("run-fine")
	if err = e.CheckSharedHistory(ctx); err != nil {
		t.Fatalf("second check: %v", err)
	}
	if borrowed, borrowErr := e.borrowedRepo(stores["run-fine"]); borrowErr != nil || borrowed != repo {
		t.Fatalf("a marked history was checked again: it borrows %q (%v)", borrowed, borrowErr)
	}
}

// TestCommitOfAFolderTheWorkspaceGainedLater commits a folder, with a
// folder in it, whose files another session published the same: the
// commit succeeds and the checkout holds the folder's tree.
func TestCommitOfAFolderTheWorkspaceGainedLater(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-folder", "run-folder")
	repo, err := e.repoPath("ws-folder")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"gen/a.txt":     "made-up a " + rand.Text() + "\n",
		"gen/b.txt":     "made-up b " + rand.Text() + "\n",
		"gen/sub/c.txt": "made-up c " + rand.Text() + "\n",
	}
	other := t.TempDir()
	gitFileTest(t, other, "clone", "-q", "--branch", "main", repo, ".")
	for name, content := range files {
		putFile(t, filepath.Join(other, name), content)
		putFile(t, filepath.Join(checkout, name), content)
	}
	gitFileTest(t, other, "add", "-A")
	gitFileTest(t, other, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "gen")
	gitFileTest(t, other, "push", "-q", repo, "HEAD:refs/heads/other")
	folder := runCheckoutGit(t, repo, "--git-dir", repo, "rev-parse", "refs/heads/other:gen")
	commit, err := e.CommitAll(t.Context(), "run-folder", "made-up", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", commit+":gen"); got != folder {
		t.Fatalf("gen is %s in the commit, want %s", got, folder)
	}
	runCheckoutGit(t, checkout, "cat-file", "-e", folder)
}

// TestARetriedRemovalCountsOnlyTheHistorysOwnObjects detaches a checkout's
// history, has its refs also reach a blob only the workspace repository
// holds, as a history an earlier server shared may, then removes the
// checkout: the history borrows nothing and does not read that blob.
func TestARetriedRemovalCountsOnlyTheHistorysOwnObjects(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-retry", "run-retry")
	repo, err := e.repoPath("ws-retry")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	putFile(t, filepath.Join(checkout, "new.txt"), "made-up new\n")
	if _, err = e.writeWatchSnapshot(ctx, "run-retry", checkout, "", func(string) error { return nil }); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = e.detachSnapshotStore(ctx, "run-retry", checkout); err != nil {
		t.Fatalf("detach: %v", err)
	}
	store, err := e.snapshotStorePath("run-retry")
	if err != nil {
		t.Fatal(err)
	}
	marker := "made-up held only by the workspace repository " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(marker)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	id := strings.TrimSpace(string(out))
	mktree := exec.Command("git", "--git-dir", store, "mktree")
	mktree.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	mktree.Stdin = strings.NewReader("100644 blob " + id + "\theld.txt\n")
	tree, err := mktree.Output()
	if err != nil {
		t.Fatalf("git mktree: %v", err)
	}
	runCheckoutGit(t, store, "--git-dir", store, "update-ref", "refs/aether/made-up", strings.TrimSpace(string(tree)))
	if err = e.RemoveRunCheckout(ctx, "run-retry"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != "" {
		t.Fatalf("the history borrows %q (%v)", borrowed, borrowErr)
	}
	if held, readErr := exec.Command("git", "--git-dir", store, "cat-file", "-p", id).Output(); readErr == nil || strings.Contains(string(held), marker) {
		t.Fatalf("the history reads %s (%v)", id, readErr)
	}
}

// putDamagedUnder puts into the objects folder at objects a pack whose
// index lists id for a made-up blob whose compressed data is damaged, with
// a checksum that matches the damaged data, so git copies it as it is.
func putDamagedUnder(t *testing.T, objects, id string) {
	t.Helper()
	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	putFile(t, filepath.Join(other, "other.txt"), "made-up damaged content\n")
	blob := runCheckoutGit(t, other, "hash-object", "-w", "other.txt")
	pack := exec.Command("git", "-C", other, "pack-objects", "-q", filepath.Join(other, "one"))
	pack.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	pack.Stdin = strings.NewReader(blob + "\n")
	out, err := pack.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	name := strings.TrimSpace(string(out))
	data, err := os.ReadFile(filepath.Join(other, "one-"+name+".pack"))
	if err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(other, "one-"+name+".idx"))
	if err != nil {
		t.Fatal(err)
	}
	end := len(data) - 20
	data[end-1] ^= 0xff
	raw, err := hex.DecodeString(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 256 {
		var count uint32
		if i >= int(raw[0]) {
			count = 1
		}
		binary.BigEndian.PutUint32(index[8+4*i:], count)
	}
	copy(index[8+4*256:], raw)
	binary.BigEndian.PutUint32(index[8+4*256+len(raw):], crc32.ChecksumIEEE(data[12:end]))
	for ext, content := range map[string][]byte{".pack": data, ".idx": index} {
		if err = os.WriteFile(filepath.Join(objects, "pack", "pack-"+name+ext), content, 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

// heldOnlyByTheRepository writes a made-up blob into repo alone and returns
// its id and content.
func heldOnlyByTheRepository(t *testing.T, repo string) (id, content string) {
	t.Helper()
	content = "made-up held only by the workspace repository " + rand.Text() + "\n"
	hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
	hash.Stdin = strings.NewReader(content)
	out, err := hash.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	return strings.TrimSpace(string(out)), content
}

// readsNot fails t when the store reads id, or reads content anywhere.
func readsNot(t *testing.T, store, id, content string) {
	t.Helper()
	cmd := exec.Command("git", "--git-dir", store, "cat-file", "-p", id)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.Output(); err == nil || strings.Contains(string(out), content) {
		t.Fatalf("the history reads %s (%v)", id, err)
	}
}

// TestAHistoryWithADamagedObjectEndsUnborrowed gives a shared history a
// damaged pack entry listed under the id of a blob only the workspace
// repository holds, and a ref that reaches that id, as an earlier server's
// share could leave it. The check at start, and a retried removal, each
// leave the history borrowing nothing, marked, and not reading that blob.
func TestAHistoryWithADamagedObjectEndsUnborrowed(t *testing.T) {
	for _, step := range []string{"check", "removal"} {
		t.Run(step, func(t *testing.T) {
			e, checkout := writeCheckout(t, "ws-damaged", "run-damaged")
			repo, err := e.repoPath("ws-damaged")
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			putFile(t, filepath.Join(checkout, "new.txt"), "made-up new\n")
			if _, err = e.writeWatchSnapshot(ctx, "run-damaged", checkout, "", func(string) error { return nil }); err != nil {
				t.Fatalf("snapshot: %v", err)
			}
			if err = e.detachSnapshotStore(ctx, "run-damaged", checkout); err != nil {
				t.Fatalf("detach: %v", err)
			}
			if step == "check" {
				if err = e.RemoveRunCheckout(ctx, "run-damaged"); err != nil {
					t.Fatalf("remove: %v", err)
				}
			}
			store, err := e.snapshotStorePath("run-damaged")
			if err != nil {
				t.Fatal(err)
			}
			id, content := heldOnlyByTheRepository(t, repo)
			putDamagedUnder(t, filepath.Join(store, "objects"), id)
			mktree := exec.Command("git", "--git-dir", store, "mktree", "--missing")
			mktree.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
			mktree.Stdin = strings.NewReader("100644 blob " + id + "\theld.txt\n")
			tree, err := mktree.Output()
			if err != nil {
				t.Fatalf("git mktree: %v", err)
			}
			runCheckoutGit(t, store, "--git-dir", store, "update-ref", "refs/aether/made-up", strings.TrimSpace(string(tree)))
			if err = os.Remove(filepath.Join(store, sharedChecked)); err != nil {
				t.Fatal(err)
			}
			if step == "check" {
				err = e.CheckSharedHistory(ctx)
			} else {
				err = e.RemoveRunCheckout(ctx, "run-damaged")
			}
			t.Logf("%s: %v", step, err)
			if step == "removal" && err != nil {
				t.Fatalf("remove: %v", err)
			}
			if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != "" {
				t.Fatalf("the history borrows %q (%v)", borrowed, borrowErr)
			}
			if _, err = os.Stat(filepath.Join(store, sharedChecked)); step == "check" && err != nil {
				t.Fatalf("the history is not marked: %v", err)
			}
			readsNot(t, store, id, content)
		})
	}
}

// TestRemovingACheckoutWithADamagedObjectFinishes snapshots a checkout
// whose index names a blob only the workspace repository holds, with a
// damaged pack entry under its id in the checkout, then removes the
// checkout: the removal finishes, and the history borrows nothing and does
// not read that blob.
func TestRemovingACheckoutWithADamagedObjectFinishes(t *testing.T) {
	e, checkout := writeCheckout(t, "ws-broken", "run-broken")
	repo, err := e.repoPath("ws-broken")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	id, content := heldOnlyByTheRepository(t, repo)
	putDamagedUnder(t, filepath.Join(checkout, ".git", "objects"), id)
	runCheckoutGit(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
	runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "held.txt")
	putFile(t, filepath.Join(checkout, "new.txt"), "made-up new\n")
	_, err = e.writeWatchSnapshot(ctx, "run-broken", checkout, "", func(string) error { return nil })
	t.Logf("snapshot: %v", err)
	if err = e.RemoveRunCheckout(ctx, "run-broken"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err = os.Stat(checkout); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the checkout is still there: %v", err)
	}
	store, err := e.snapshotStorePath("run-broken")
	if err != nil {
		t.Fatal(err)
	}
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != "" {
		t.Fatalf("the history borrows %q (%v)", borrowed, borrowErr)
	}
	readsNot(t, store, id, content)
}
