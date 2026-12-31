package gitengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// historyCase is a checkout with one recorded snapshot that adds new.txt.
type historyCase struct {
	e                     *Engine
	ws                    domain.WorkspaceID
	run                   domain.RunID
	checkout, store, repo string
}

func newHistoryCase(t *testing.T) *historyCase {
	t.Helper()
	e, checkout := writeCheckout(t, "ws-history", "run-history")
	return historyCaseOf(t, e, "ws-history", "run-history", checkout)
}

func historyCaseOf(t *testing.T, e *Engine, ws domain.WorkspaceID, run domain.RunID, checkout string) *historyCase {
	t.Helper()
	c := &historyCase{e: e, ws: ws, run: run, checkout: checkout}
	var err error
	if c.store, err = e.snapshotStorePath(c.run); err != nil {
		t.Fatal(err)
	}
	if c.repo, err = e.repoPath(ws); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "new.txt"), "made-up new\n")
	return c
}

func (c *historyCase) snapshot(t *testing.T) {
	t.Helper()
	if _, err := c.e.writeWatchSnapshot(t.Context(), c.run, c.checkout, "", "", publishNothing); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
}

// name puts a blob id the checkout's index names as held.txt, not read
// from the work tree.
func (c *historyCase) name(t *testing.T, id string) {
	t.Helper()
	runCheckoutGit(t, c.checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
	runCheckoutGit(t, c.checkout, "update-index", "--skip-worktree", "held.txt")
}

// refTo makes the store's ref refs/cloudfield/made-up name a tree that lists ids.
func (c *historyCase) refTo(t *testing.T, ids ...string) {
	t.Helper()
	var listing strings.Builder
	for i, id := range ids {
		fmt.Fprintf(&listing, "100644 blob %s\tf%d.txt\n", id, i)
	}
	mktree := exec.Command("git", "--git-dir", c.store, "mktree", "--missing")
	mktree.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	mktree.Stdin = strings.NewReader(listing.String())
	tree, err := mktree.Output()
	if err != nil {
		t.Fatalf("git mktree: %v", err)
	}
	runCheckoutGit(t, c.store, "--git-dir", c.store, "update-ref", "refs/cloudfield/made-up", strings.TrimSpace(string(tree)))
}

// readsNew fails t unless the history's last snapshot reads new.txt.
func (c *historyCase) readsNew(t *testing.T) {
	t.Helper()
	if got := runCheckoutGit(t, c.store, "--git-dir", c.store, "cat-file", "-p", "refs/cloudfield/latest:new.txt"); got != "made-up new" {
		t.Fatalf("new.txt reads %q", got)
	}
}

// reads fails t unless the history still shows new.txt.
func (c *historyCase) reads(t *testing.T) {
	t.Helper()
	patch, err := c.e.recordedPatch(t.Context(), c.run, "", 1<<20)
	if err != nil || !strings.Contains(patch.Text, "+made-up new") {
		t.Fatalf("the history's patch = %q, %v", patch.Text, err)
	}
}

func (c *historyCase) borrows(t *testing.T) string {
	t.Helper()
	repo, err := c.e.borrowedRepo(c.store)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func (c *historyCase) pinned(t *testing.T) bool {
	t.Helper()
	pinned, err := c.e.refExists(t.Context(), c.repo, historyPinRoot+string(c.run))
	if err != nil {
		t.Fatal(err)
	}
	return pinned
}

func (c *historyCase) packs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(c.store, "objects", "pack"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (c *historyCase) alternates(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(c.store, "objects", "info", "alternates"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// kept fails t unless a removal that failed left the checkout, the store's
// alternates as alternates, no pin and no scratch, and the history reading.
func (c *historyCase) kept(t *testing.T, alternates string) {
	t.Helper()
	if _, err := os.Stat(c.checkout); err != nil {
		t.Fatalf("the checkout: %v", err)
	}
	if got := c.alternates(t); got != alternates {
		t.Fatalf("the store's alternates are %q, were %q", got, alternates)
	}
	if c.pinned(t) {
		t.Fatal("a failed removal pinned the history")
	}
	c.noScratch(t)
	c.reads(t)
}

// noScratch fails t when a share scratch is left.
func (c *historyCase) noScratch(t *testing.T) {
	t.Helper()
	if left, _ := filepath.Glob(c.store + ".share-*"); len(left) > 0 {
		t.Fatalf("the removal left %v", left)
	}
}

// removed fails t unless the checkout is gone and the history reads.
func (c *historyCase) removed(t *testing.T) {
	t.Helper()
	if err := c.e.RemoveRunCheckout(t.Context(), c.run); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(c.checkout); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the checkout is still there: %v", err)
	}
	c.noScratch(t)
	c.readsNew(t)
}

// onStep runs f as a share enters each step, until the test ends.
func onStep(t *testing.T, f func(step string)) {
	t.Helper()
	historyShareStep = func(_ domain.RunID, step string) { f(step) }
	t.Cleanup(func() { historyShareStep = nil })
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

// readsNot fails t when the store reads id, or reads content under it.
func readsNot(t *testing.T, store, id, content string) {
	t.Helper()
	cmd := exec.Command("git", "--git-dir", store, "cat-file", "-p", id)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.Output(); err == nil || strings.Contains(string(out), content) {
		t.Fatalf("the history reads %s (%v)", id, err)
	}
}

// listedPack is a pack of one made-up object, and its index, which put lists
// under any id.
type listedPack struct{ data, index []byte }

// newListedPack packs a made-up blob; damaged, its compressed data is
// damaged too, with a checksum that matches, so git copies it as it is.
func newListedPack(t *testing.T, damaged bool) listedPack {
	t.Helper()
	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	putFile(t, filepath.Join(other, "other.txt"), "made-up other content "+rand.Text()+"\n")
	object := runCheckoutGit(t, other, "hash-object", "-w", "other.txt")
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
	if damaged {
		data[len(data)-21] ^= 0xff
	}
	return listedPack{data, index}
}

// put puts the pack into the objects folder at objects, its index listing
// its object under id.
func (p listedPack) put(t *testing.T, objects, id string) {
	t.Helper()
	// A version 2 index of one object: a header, a fan-out table counting
	// it from its id's first byte on, its id, then its checksum.
	raw, err := hex.DecodeString(id)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.Clone(p.index)
	for i := range 256 {
		var count uint32
		if i >= int(raw[0]) {
			count = 1
		}
		binary.BigEndian.PutUint32(index[8+4*i:], count)
	}
	copy(index[8+4*256:], raw)
	binary.BigEndian.PutUint32(index[8+4*256+len(raw):], crc32.ChecksumIEEE(p.data[12:len(p.data)-20]))
	for ext, content := range map[string][]byte{".pack": p.data, ".idx": index} {
		if err = os.WriteFile(filepath.Join(objects, "pack", "pack-"+id+ext), content, 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSnapshotRootsExcludePublishRecords(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	tip := runCheckoutGit(t, c.checkout, "rev-parse", "HEAD")
	for _, ref := range []string{publishedTipRef, publishingTipRef} {
		runCheckoutGit(t, c.store, "--git-dir", c.store, "update-ref", ref, tip)
	}
	roots := runCheckoutGit(t, c.store, "--git-dir", c.store, "for-each-ref", "--format=%(objectname)", "refs/cloudfield/")
	if roots == "" || strings.Contains(roots, tip) {
		t.Fatalf("snapshot roots = %q, want trees without publish commit %s", roots, tip)
	}
}

func TestRemovingACheckoutSharesItsHistory(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	c.removed(t)
	c.reads(t)
	if c.borrows(t) != c.repo || !c.pinned(t) {
		t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
	}
	if packs := c.packs(t); len(slices.DeleteFunc(packs, func(name string) bool { return !strings.HasSuffix(name, ".idx") })) != 1 {
		t.Fatalf("the history's packs: %v", packs)
	}
}

func TestRemovingACheckoutKeepsAllWhenTheWorkspaceLacksTheForkPoint(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	objects := filepath.Join(c.repo, "objects")
	if err := errors.Join(os.RemoveAll(objects), os.MkdirAll(filepath.Join(objects, "pack"), 0o755)); err != nil {
		t.Fatal(err)
	}
	c.removed(t)
	c.reads(t)
	if c.borrows(t) != "" || c.pinned(t) {
		t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
	}
}

// TestRemovingACheckoutWithAnObjectGitCannotReadKeepsIt removes checkouts
// whose index names a blob only the workspace repository holds, with other
// content listed under its id, or with a damaged pack entry under it.
func TestRemovingACheckoutWithAnObjectGitCannotReadKeepsIt(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		t.Run(fmt.Sprint("damaged=", damaged), func(t *testing.T) {
			newHistoryCase(t).removeWithListed(t, damaged)
		})
	}
}

// removeWithListed lists a pack's object under the id of a blob only the
// workspace repository holds and names it in the checkout's index. No
// snapshot reads it. A damaged pack fails the removal, which leaves the
// checkout and the history as they were; an intact one is taken by its
// content, so the removal finishes and the history reads under that id the
// repository's blob or nothing.
func (c *historyCase) removeWithListed(t *testing.T, damaged bool) {
	t.Helper()
	id, content := heldOnlyByTheRepository(t, c.repo)
	newListedPack(t, damaged).put(t, filepath.Join(c.checkout, ".git", "objects"), id)
	c.name(t, id)
	if _, err := c.e.writeWatchSnapshot(t.Context(), c.run, c.checkout, "", "", publishNothing); err == nil {
		t.Fatal("a snapshot read the object listed under " + id)
	}
	alternates, packs := c.alternates(t), c.packs(t)
	err := c.e.RemoveRunCheckout(t.Context(), c.run)
	t.Logf("remove: %v", err)
	if !damaged {
		if err != nil {
			t.Fatalf("remove: %v", err)
		}
		cmd := exec.Command("git", "--git-dir", c.store, "cat-file", "-p", id)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if out, catErr := cmd.Output(); catErr == nil && string(out) != content {
			t.Fatalf("the history reads %q under %s", out, id)
		}
		return
	}
	if err == nil {
		t.Fatal("a removal of a checkout with an object git cannot read finished")
	}
	if _, statErr := os.Stat(c.checkout); statErr != nil || c.alternates(t) != alternates || c.pinned(t) || !slices.Equal(c.packs(t), packs) {
		t.Fatalf("a failed removal changed the history: checkout %v, alternates %q, pinned %v, packs %v", statErr, c.alternates(t), c.pinned(t), c.packs(t))
	}
}

// TestARemovalThatCannotWriteThePackKeepsTheCheckout makes the history's pack
// folder unwritable: the removal fails before the store borrows anything else.
func TestARemovalThatCannotWriteThePackKeepsTheCheckout(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a folder it may not write")
	}
	c := newHistoryCase(t)
	c.snapshot(t)
	alternates := c.alternates(t)
	packs := filepath.Join(c.store, "objects", "pack")
	if err := os.Chmod(packs, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(packs, 0o700) })
	err := c.e.RemoveRunCheckout(t.Context(), c.run)
	t.Logf("remove: %v", err)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("remove: %v", err)
	}
	c.kept(t, alternates)
	if err = os.Chmod(packs, 0o700); err != nil {
		t.Fatal(err)
	}
	c.removed(t)
	c.reads(t)
}

// TestARemovalCancelledAtEachStep cancels a removal as it enters each step of
// the share. Before the alternates switch it fails and the history is as it
// was; after it, the history is shared, what is left to drop is logged, and
// the removal goes on. The next removal finishes.
func TestARemovalCancelledAtEachStep(t *testing.T) {
	for _, step := range []string{"build", "verify", "move", "switch", "drop"} {
		t.Run(step, func(t *testing.T) {
			c := newHistoryCase(t)
			c.snapshot(t)
			alternates := c.alternates(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			onStep(t, func(at string) {
				if at == step {
					cancel()
				}
			})
			logged := captureLog(t)
			err := c.e.RemoveRunCheckout(ctx, c.run)
			if step == "drop" {
				// What follows the share sees the cancel too, and may fail.
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Fatalf("remove: %v", err)
				}
				if c.borrows(t) != c.repo || !c.pinned(t) {
					t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
				}
				if line := logged(); !strings.Contains(line, "a session's history is shared but keeps files it no longer needs") ||
					strings.Contains(line, "could not be shared") {
					t.Fatalf("the removal logged %q", line)
				}
				c.reads(t)
			} else {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("remove: %v", err)
				}
				c.kept(t, alternates)
			}
			c.removed(t)
			c.reads(t)
			if c.borrows(t) != c.repo || !c.pinned(t) {
				t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
			}
		})
	}
}

// TestARemovalBuildsAgainWhenTheHistoryMoves records a tree in the history
// while the share builds, once and then every time, and checks the build and
// the linking of the checkout's objects run with no lock held and the move
// with both.
func TestARemovalBuildsAgainWhenTheHistoryMoves(t *testing.T) {
	for _, always := range []bool{false, true} {
		t.Run(fmt.Sprint("always=", always), func(t *testing.T) {
			c := newHistoryCase(t)
			c.snapshot(t)
			alternates := c.alternates(t)
			var builds int
			var contents []string
			objectLinked = func(string) {
				if !c.e.repoMaintenanceMu.TryLock() {
					t.Error("linking the checkout's objects holds repoMaintenanceMu")
					return
				}
				c.e.repoMaintenanceMu.Unlock()
			}
			t.Cleanup(func() { objectLinked = nil })
			onStep(t, func(step string) {
				maintenance := !c.e.repoMaintenanceMu.TryLock()
				if !maintenance {
					c.e.repoMaintenanceMu.Unlock()
				}
				snapshot := !c.e.snapshotLock(c.run).TryLock()
				if !snapshot {
					c.e.snapshotLock(c.run).Unlock()
				}
				switch step {
				case "build":
					builds++
					if maintenance || snapshot {
						t.Error("the build holds a lock")
					}
				case "verify":
					if !always && builds > 1 {
						return
					}
					content := fmt.Sprintf("made-up recorded meanwhile %d %s\n", builds, rand.Text())
					hash := exec.Command("git", "--git-dir", filepath.Join(c.checkout, ".git"), "hash-object", "-w", "--stdin")
					hash.Stdin = strings.NewReader(content)
					out, err := hash.Output()
					if err != nil {
						t.Errorf("git hash-object: %v", err)
						return
					}
					c.refTo(t, strings.TrimSpace(string(out)))
					contents = append(contents, content)
				case "move":
					if !maintenance || !snapshot {
						t.Error("the pack moves without both locks")
					}
				}
			})
			err := c.e.RemoveRunCheckout(t.Context(), c.run)
			if always {
				if !errors.Is(err, errHistoryMoved) || builds != shareAttempts {
					t.Fatalf("remove after %d builds: %v", builds, err)
				}
				c.kept(t, alternates)
				return
			}
			if err != nil || builds != 2 {
				t.Fatalf("remove after %d builds: %v", builds, err)
			}
			if c.borrows(t) != c.repo {
				t.Fatalf("the history borrows %q", c.borrows(t))
			}
			tree := runCheckoutGit(t, c.store, "--git-dir", c.store, "rev-parse", "refs/cloudfield/made-up")
			if got := runCheckoutGit(t, c.store, "--git-dir", c.store, "cat-file", "-p", tree+":f0.txt"); got+"\n" != contents[0] {
				t.Fatalf("the tree recorded meanwhile reads %q", got)
			}
		})
	}
}

// TestADetachLinksTheCheckoutWithoutTheLocks repacks a checkout after its
// snapshot, so its checkout reader has a new pack to link, and detaches its
// history: every link is made with repoMaintenanceMu free.
func TestADetachLinksTheCheckoutWithoutTheLocks(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	runCheckoutGit(t, c.checkout, "repack", "-adq")
	var linked int
	objectLinked = func(string) {
		linked++
		if !c.e.repoMaintenanceMu.TryLock() {
			t.Error("linking the checkout's objects holds repoMaintenanceMu")
			return
		}
		c.e.repoMaintenanceMu.Unlock()
	}
	t.Cleanup(func() { objectLinked = nil })
	release, err := c.e.detachSnapshotStore(t.Context(), c.run, c.checkout)
	release()
	if err != nil || linked == 0 {
		t.Fatalf("detach after %d links: %v", linked, err)
	}
}

// oldOwnCopy leaves c's history as servers before the share left a removed
// checkout's: everything its refs reach in its own pack, borrowing nothing.
func (c *historyCase) oldOwnCopy(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	roots, _, err := c.e.gitBareBounded(ctx, c.store, -1, "for-each-ref", "--format=%(objectname)", "refs/cloudfield/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.e.gitInput(ctx, c.store, c.e.gitEnv(), []byte(roots), "pack-objects", "--revs", filepath.Join(c.store, "objects", "pack", "pack")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(c.store, "objects", "info", "alternates"), c.checkout, c.checkout + ".json"} {
		if err = os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	c.reads(t)
}

func (c *historyCase) shareAtStart(t *testing.T) error {
	t.Helper()
	return c.e.ShareDetachedHistory(t.Context(), func(context.Context, domain.RunID) (domain.WorkspaceID, error) { return c.ws, nil })
}

func TestSharingAnOwnCopyAtStart(t *testing.T) {
	t.Run("good", func(t *testing.T) {
		c := newHistoryCase(t)
		c.snapshot(t)
		c.oldOwnCopy(t)
		if err := c.shareAtStart(t); err != nil {
			t.Fatal(err)
		}
		if c.borrows(t) != c.repo || !c.pinned(t) {
			t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
		}
		c.reads(t)
	})
	t.Run("planted", func(t *testing.T) {
		c := newHistoryCase(t)
		c.snapshot(t)
		c.oldOwnCopy(t)
		id, _ := heldOnlyByTheRepository(t, c.repo)
		newListedPack(t, false).put(t, filepath.Join(c.store, "objects"), id)
		c.refTo(t, id)
		before := c.packs(t)
		err := c.shareAtStart(t)
		t.Logf("share: %v", err)
		if err == nil {
			t.Fatal("a share of a history with other content under an id finished")
		}
		if c.borrows(t) != "" || c.pinned(t) || !slices.Equal(c.packs(t), before) {
			t.Fatalf("a failed share changed the history: borrows %q, pinned %v, packs %v", c.borrows(t), c.pinned(t), c.packs(t))
		}
		c.reads(t)
	})
}

// TestDetachingAHistoryWhoseFilesCannotBeRead detaches, as a session in a
// VM is detached, a history whose own pack, a loose object file of it, or
// the folder holding that file cannot be opened, or whose pack is cut short:
// the detach fails, the history stays as it was, and once the file is whole
// again the next detach shares it.
func TestDetachingAHistoryWhoseFilesCannotBeRead(t *testing.T) {
	for _, broken := range []string{"pack", "loose", "folder", "truncated"} {
		t.Run(broken, func(t *testing.T) {
			if broken != "truncated" && os.Geteuid() == 0 {
				t.Skip("root opens a file whatever its mode; run as another user")
			}
			c := newHistoryCase(t)
			c.snapshot(t)
			// A VM session's history: its own pack, borrowing the workspace
			// repository's objects.
			meta, err := c.e.readRunMeta(c.run)
			if err != nil {
				t.Fatal(err)
			}
			c.oldOwnCopy(t)
			runCheckoutGit(t, c.store, "--git-dir", c.store, "prune-packed")
			meta.VM = true
			if err = c.e.writeRunMeta(c.run, meta); err != nil {
				t.Fatal(err)
			}
			if _, err = borrowObjects(c.store, filepath.Join(c.repo, "objects"), c.run); err != nil {
				t.Fatal(err)
			}
			packs, err := filepath.Glob(filepath.Join(c.store, "objects", "pack", "*.pack"))
			if err != nil || len(packs) != 1 {
				t.Fatalf("the history's packs: %v, %v", packs, err)
			}
			file := packs[0]
			if broken == "loose" || broken == "folder" {
				content := "made-up loose " + rand.Text() + "\n"
				hash := exec.Command("git", "--git-dir", c.store, "hash-object", "-w", "--stdin")
				hash.Stdin = strings.NewReader(content)
				out, hashErr := hash.Output()
				if hashErr != nil {
					t.Fatalf("git hash-object: %v", hashErr)
				}
				id := strings.TrimSpace(string(out))
				c.refTo(t, id)
				file = filepath.Join(c.store, "objects", id[:2], id[2:])
			}
			if broken == "folder" {
				file = filepath.Dir(file)
			}
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			mode := info.Mode().Perm()
			var whole []byte
			before, alternates := c.packs(t), c.alternates(t)
			if broken == "truncated" {
				if whole, err = os.ReadFile(file); err == nil {
					err = errors.Join(os.Chmod(file, 0o644), os.Truncate(file, int64(len(whole)/2)))
				}
			} else {
				err = os.Chmod(file, 0)
				t.Cleanup(func() { _ = os.Chmod(file, mode) })
			}
			if err != nil {
				t.Fatal(err)
			}
			detach := func() error {
				release, detachErr := c.e.detachVMStore(t.Context(), c.run)
				release()
				return detachErr
			}
			err = detach()
			t.Logf("detach: %v", err)
			if err == nil {
				t.Fatal("a detach of a history whose file cannot be read succeeded")
			}
			if c.alternates(t) != alternates || c.pinned(t) || !slices.Equal(c.packs(t), before) {
				t.Fatalf("a failed detach changed the history: alternates %q, pinned %v, packs %v", c.alternates(t), c.pinned(t), c.packs(t))
			}
			if broken == "truncated" {
				err = os.WriteFile(file, whole, 0o644)
			} else {
				err = os.Chmod(file, mode)
			}
			if err != nil {
				t.Fatal(err)
			}
			c.reads(t)
			if err = detach(); err != nil || c.borrows(t) != c.repo {
				t.Fatalf("the next detach: %v, borrows %q", err, c.borrows(t))
			}
			c.reads(t)
		})
	}
}

// TestARemovalThatCannotReadACheckoutFileLogsIt makes the checkout
// reader's copy of the checkout's fork-point tree unreadable: the removal fails, keeps the
// checkout and the history, and logs the line docs/failure-handling.md
// names.
func TestARemovalThatCannotReadACheckoutFileLogsIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a file whatever its mode; run as another user")
	}
	c := newHistoryCase(t)
	c.snapshot(t)
	alternates := c.alternates(t)
	tree := runCheckoutGit(t, c.checkout, "rev-parse", "HEAD^{tree}")
	loose := filepath.Join(c.store, checkoutReaderDir, "objects", tree[:2], tree[2:])
	if err := os.Chmod(loose, 0); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)
	if err := c.e.RemoveRunCheckout(t.Context(), c.run); err == nil {
		t.Fatal("the removal read a file it cannot open")
	}
	if err := os.Chmod(loose, 0o444); err != nil {
		t.Fatal(err)
	}
	c.kept(t, alternates)
	if line := logged(); !strings.Contains(line, "a session's history could not be shared and stays as it was") || !strings.Contains(line, string(c.run)) {
		t.Fatalf("the removal logged %q", line)
	}
}

// captureLog sends the default logger to a buffer until the test ends and
// returns what it holds so far.
func captureLog(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lockedWriter{mu: &mu, w: &logged}, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return logged.String()
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// TestARemovalWaitsForTheHistoryLocksUntilItsContextEnds holds a lock the
// removal takes, before it starts or once it has built the new pack: the
// removal fails when its context ends, the history as it was, and the next
// one finishes.
func TestARemovalWaitsForTheHistoryLocksUntilItsContextEnds(t *testing.T) {
	for _, when := range []string{"start", "verify"} {
		t.Run(when, func(t *testing.T) {
			c := newHistoryCase(t)
			c.snapshot(t)
			alternates := c.alternates(t)
			var unlock sync.Once
			var held atomic.Bool
			release := func() {
				if held.Load() {
					unlock.Do(c.e.repoMaintenanceMu.Unlock)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			hold := func() {
				c.e.repoMaintenanceMu.Lock()
				held.Store(true)
				time.AfterFunc(time.Second, cancel)
			}
			if when == "start" {
				hold()
			} else {
				onStep(t, func(step string) {
					if step == when {
						hold()
					}
				})
			}
			defer release()
			done := make(chan error, 1)
			go func() { done <- c.e.RemoveRunCheckout(ctx, c.run) }()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "wait for the history of session") {
					t.Fatalf("remove: %v", err)
				}
			case <-time.After(10 * time.Second):
				release()
				<-done
				t.Fatal("the removal waited for the history's locks past its context")
			}
			release()
			historyShareStep = nil
			c.kept(t, alternates)
			c.removed(t)
		})
	}
}

// TestARemovalInADataFolderWithGlobCharacters removes a checkout whose data
// folder's name holds glob characters: a start removes its own share
// scratch and nothing of a folder the name matches as a pattern, and the
// removal shares the history.
func TestARemovalInADataFolderWithGlobCharacters(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{ReposDir: filepath.Join(dir, "data[1]", "repos"), CheckoutsDir: filepath.Join(dir, "data[1]", "checkouts")}
	e, err := newConfiguredEngine(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	seedEvidenceWorkspace(t, e, "ws-history")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-history", "run-history", "main", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	c := historyCaseOf(t, e, "ws-history", "run-history", checkout)
	c.snapshot(t)
	scratch, err := e.scratchBeside(c.run, "share")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := e.scratchBeside(c.run, restoreScratch)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "data1", "checkouts", "run-other"+snapshotStoreSuffix+".share-made-up")
	if err = os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	again, err := New(e.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if _, err = os.Lstat(scratch); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the share scratch after a start: %v", err)
	}
	if _, err = os.Lstat(restored); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the restore scratch after a start: %v", err)
	}
	if _, err = os.Lstat(other); err != nil {
		t.Fatalf("the folder the data folder's name matches: %v", err)
	}
	c.removed(t)
	if c.borrows(t) != c.repo || !c.pinned(t) {
		t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
	}
	if packs := c.packs(t); !slices.ContainsFunc(packs, func(name string) bool { return strings.HasSuffix(name, ".pack") }) {
		t.Fatalf("the history's packs are %v", packs)
	}
}

// TestAVMDetachKeepsAFinalTreeRecordedWhileItBuilds records, while the share
// builds, a session's final tree that only an older pack of its history
// holds: the history still reads it once shared.
func TestAVMDetachKeepsAFinalTreeRecordedWhileItBuilds(t *testing.T) {
	ctx := t.Context()
	c := newHistoryCase(t)
	c.snapshot(t)
	meta, err := c.e.readRunMeta(c.run)
	if err != nil {
		t.Fatal(err)
	}
	c.oldOwnCopy(t)
	runCheckoutGit(t, c.store, "--git-dir", c.store, "prune-packed")
	meta.VM = true
	if err = c.e.writeRunMeta(c.run, meta); err != nil {
		t.Fatal(err)
	}
	if _, err = borrowObjects(c.store, filepath.Join(c.repo, "objects"), c.run); err != nil {
		t.Fatal(err)
	}
	content := "made-up final " + rand.Text() + "\n"
	blob, err := c.e.gitInput(ctx, c.store, c.e.gitEnv(), []byte(content), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	blob = strings.TrimSpace(blob)
	tree, err := c.e.gitInput(ctx, c.store, c.e.gitEnv(), []byte("100644 blob "+blob+"\tfinal.txt\n"), "mktree")
	if err != nil {
		t.Fatal(err)
	}
	tree = strings.TrimSpace(tree)
	if _, err = c.e.gitInput(ctx, c.store, c.e.gitEnv(), []byte(tree+"\n"+blob+"\n"), "pack-objects", "-q", filepath.Join(c.store, "objects", "pack", "pack")); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, c.store, "--git-dir", c.store, "prune-packed")
	recorded := false
	onStep(t, func(step string) {
		if step == "verify" && !recorded {
			recorded = true
			if recordErr := c.e.recordFinalTree(c.run, tree); recordErr != nil {
				t.Error(recordErr)
			}
		}
	})
	release, err := c.e.detachVMStore(ctx, c.run)
	release()
	if err != nil || c.borrows(t) != c.repo {
		t.Fatalf("detach: %v, borrows %q", err, c.borrows(t))
	}
	if got := runCheckoutGit(t, c.store, "--git-dir", c.store, "cat-file", "-p", tree+":final.txt"); got+"\n" != content {
		t.Fatalf("the final tree's file reads %q", got)
	}
}

// snapshotAt records a snapshot that names commit as the checkout's HEAD.
func (c *historyCase) snapshotAt(t *testing.T, commit string) {
	t.Helper()
	if _, err := c.e.writeWatchSnapshot(t.Context(), c.run, c.checkout, "", commit, publishNothing); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if got := runCheckoutGit(t, c.store, "--git-dir", c.store, "rev-parse", snapshotPublishedHeadRef); got != commit {
		t.Fatalf("the snapshot names commit %s, want %s", got, commit)
	}
}

// owns reports whether the store holds id itself, not through what it borrows.
func (c *historyCase) owns(t *testing.T, id string) bool {
	t.Helper()
	held := make(map[string]bool)
	if err := ownObjects(t.Context(), "git", filepath.Join(c.store, "objects"), []string{id}, held); err != nil {
		t.Fatal(err)
	}
	return held[id]
}

// names is the commit the store's last snapshot names, "" for none.
func (c *historyCase) names(t *testing.T) string {
	t.Helper()
	tip, err := c.e.refTip(t.Context(), c.store, snapshotPublishedHeadRef)
	if err != nil {
		t.Fatal(err)
	}
	return tip
}

// prune deletes every branch and reflog of the workspace's repository, then
// prunes what no other ref reaches.
func (c *historyCase) prune(t *testing.T) {
	t.Helper()
	for ref := range strings.FieldsSeq(runCheckoutGit(t, c.repo, "--git-dir", c.repo, "for-each-ref", "--format=%(refname)", "refs/heads/")) {
		runCheckoutGit(t, c.repo, "--git-dir", c.repo, "update-ref", "-d", ref)
	}
	if err := os.RemoveAll(filepath.Join(c.repo, "logs")); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, c.repo, "--git-dir", c.repo, "gc", "--prune=now", "--quiet")
}

func (c *historyCase) headPins(t *testing.T) string {
	t.Helper()
	return runCheckoutGit(t, c.repo, "--git-dir", c.repo, "for-each-ref", "--format=%(objectname)", headPinRoot+string(c.run))
}

func TestRemovingACheckoutBorrowsTheCommitOfItsSnapshot(t *testing.T) {
	c := newHistoryCase(t)
	tip := runCheckoutGit(t, c.checkout, "rev-parse", "HEAD")
	c.snapshotAt(t, tip)
	runCheckoutGit(t, c.store, "--git-dir", c.store, "update-ref", snapshotInflightHeadRef, tip)
	c.removed(t)
	c.prune(t)
	c.reads(t)
	if c.borrows(t) != c.repo || c.owns(t, tip) || c.names(t) != tip {
		t.Fatalf("the history borrows %q, holds the project's commit %v, names %q", c.borrows(t), c.owns(t, tip), c.names(t))
	}
	for _, ref := range snapshotHeadRefs {
		if got := runCheckoutGit(t, c.store, "--git-dir", c.store, "log", "-1", "--format=%H", ref); got != tip {
			t.Fatalf("%s reads %s, want %s", ref, got, tip)
		}
	}
	if err := c.e.RemoveRunHistory(t.Context(), c.run); err != nil {
		t.Fatal(err)
	}
	if pins := c.headPins(t); pins != "" || c.pinned(t) {
		t.Fatalf("a deleted history left its pins %q, %v", pins, c.pinned(t))
	}
}

// Discarding a checkout publishes nothing first, so its history can name a
// commit the workspace never got.
func TestAHistoryKeepsACommitItsWorkspaceLacks(t *testing.T) {
	c := newHistoryCase(t)
	runCheckoutGit(t, c.checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "--allow-empty", "-m", "unpublished")
	tip := runCheckoutGit(t, c.checkout, "rev-parse", "HEAD")
	c.snapshotAt(t, tip)
	// The unfinished snapshot names a commit the workspace does hold.
	runCheckoutGit(t, c.store, "--git-dir", c.store, "update-ref", snapshotInflightHeadRef, tip+"^")
	if err := c.e.DiscardRunCheckout(t.Context(), c.run); err != nil {
		t.Fatal(err)
	}
	for _, after := range []struct {
		step string
		run  func() error
	}{
		{"the discard", func() error { return nil }},
		{"a start", func() error {
			onStep(t, func(step string) { t.Errorf("a start shared again what it cannot shrink: %s", step) })
			defer func() { historyShareStep = nil }()
			return c.shareAtStart(t)
		}},
		{"its workspace's removal", func() error { return c.e.RemoveWorkspaceRepo(t.Context(), c.ws) }},
	} {
		if err := after.run(); err != nil {
			t.Fatalf("%s: %v", after.step, err)
		}
		c.reads(t)
		if !c.owns(t, tip) || c.names(t) != tip {
			t.Fatalf("after %s the only copy of a commit is held %v, named %q", after.step, c.owns(t, tip), c.names(t))
		}
	}
}

func TestRemovingAWorkspaceLeavesItsHistoryOutOfTheSessions(t *testing.T) {
	c := newHistoryCase(t)
	tip := runCheckoutGit(t, c.checkout, "rev-parse", "HEAD")
	c.snapshotAt(t, tip)
	c.removed(t)
	if err := c.e.RemoveWorkspaceRepo(t.Context(), c.ws); err != nil {
		t.Fatal(err)
	}
	c.reads(t)
	if c.borrows(t) != "" || c.owns(t, tip) || c.names(t) != "" {
		t.Fatalf("the history borrows %q, holds the removed project's commit %v, names %q", c.borrows(t), c.owns(t, tip), c.names(t))
	}
}

// TestSharingAPackedProjectHistoryAtStart shares again a removed checkout's
// history that borrows the workspace's repository but packs the project's
// history too, as servers that packed a snapshot's commit left it.
func TestSharingAPackedProjectHistoryAtStart(t *testing.T) {
	packed := func(t *testing.T) (*historyCase, string) {
		c := newHistoryCase(t)
		tip := runCheckoutGit(t, c.checkout, "rev-parse", "HEAD")
		c.snapshotAt(t, tip)
		c.removed(t)
		for _, ref := range snapshotHeadRefs {
			runCheckoutGit(t, c.repo, "--git-dir", c.repo, "update-ref", "-d", headPin(c.run, ref))
		}
		if _, err := c.e.gitInput(t.Context(), c.store, c.e.gitEnv(), []byte(tip+"\nrefs/cloudfield/latest\n"), "pack-objects", "-q", "--revs", filepath.Join(c.store, "objects", "pack", "pack")); err != nil {
			t.Fatal(err)
		}
		if !c.owns(t, tip) {
			t.Fatal("the store does not hold the project's history to begin with")
		}
		return c, tip
	}
	once := func(t *testing.T, step string, f func()) {
		done := false
		onStep(t, func(at string) {
			if at == step && !done {
				done = true
				f()
			}
		})
	}
	t.Run("shrinks", func(t *testing.T) {
		c, tip := packed(t)
		// Cut short before the old pack goes, the next start does it again.
		ctx, cancel := context.WithCancel(t.Context())
		once(t, "switch", cancel)
		_ = c.e.ShareDetachedHistory(ctx, func(context.Context, domain.RunID) (domain.WorkspaceID, error) { return c.ws, nil })
		c.reads(t)
		if !c.owns(t, tip) {
			t.Fatal("the share was not cut short")
		}
		if err := c.shareAtStart(t); err != nil {
			t.Fatal(err)
		}
		c.prune(t)
		c.reads(t)
		if c.owns(t, tip) || c.names(t) != tip || c.headPins(t) != tip || c.borrows(t) != c.repo || !c.pinned(t) {
			t.Fatalf("after the share: holds the commit %v, names %q, pins %q, borrows %q, pinned %v", c.owns(t, tip), c.names(t), c.headPins(t), c.borrows(t), c.pinned(t))
		}
		shared := c.packs(t)
		onStep(t, func(step string) { t.Errorf("a shared history was shared again: %s", step) })
		if err := c.shareAtStart(t); err != nil || !slices.Equal(c.packs(t), shared) {
			t.Fatalf("a second start: %v, packs %v, were %v", err, c.packs(t), shared)
		}
	})
	t.Run("pruned while it builds", func(t *testing.T) {
		c, tip := packed(t)
		once(t, "verify", func() {
			c.prune(t)
			if c.e.holdsCommit(t.Context(), c.repo, tip) {
				t.Error("the prune left the commit in the workspace")
			}
		})
		before := c.packs(t)
		// The pack it would take now is one the share reserved no disk for.
		if err := c.shareAtStart(t); err == nil || !slices.Equal(c.packs(t), before) {
			t.Fatalf("a share whose commit went: %v, packs %v, were %v", err, c.packs(t), before)
		}
		c.reads(t)
		if !c.owns(t, tip) || c.names(t) != tip {
			t.Fatalf("the last copy of a commit is held %v, named %q", c.owns(t, tip), c.names(t))
		}
	})
	t.Run("reopened while it is shared", func(t *testing.T) {
		c, tip := packed(t)
		before := c.packs(t)
		once(t, "switch", func() {
			if err := os.Mkdir(c.checkout, 0o700); err != nil {
				t.Error(err)
			}
		})
		if err := c.shareAtStart(t); err != nil || !slices.Equal(c.packs(t), before) || c.names(t) != tip {
			t.Fatalf("a reopened session: %v, packs %v, were %v, names %q", err, c.packs(t), before, c.names(t))
		}
		c.noScratch(t)
	})
}
