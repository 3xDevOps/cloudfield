package gitengine

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// outsideSize is the size of the file outside the checkout that a planted
// pack index links to.
const outsideSize = 104729

// TestDetachingAHistoryReadsOnlyItsObjectFiles detaches the history of a
// checkout being removed after planting, in the checkout's objects, the
// files of the pack that holds an object the history names (named) or the
// fork-point commit (fork point): its pack is a FIFO or a link to /dev/zero,
// or its index is a link to a file outside the checkout, or it moved outside,
// into a repository that an alternates file, written right before git first
// reads the objects, names. The detach ends within its deadline with both
// locks free, opens nothing outside, names neither the outside file's size
// nor its content in its error, and leaves the history holding nothing from
// outside.
func TestDetachingAHistoryReadsOnlyItsObjectFiles(t *testing.T) {
	for _, at := range []string{"named", "fork point"} {
		for _, plant := range []string{"fifo", "devzero", "index", "alternates"} {
			t.Run(at+"/"+plant, func(t *testing.T) {
				detachWithPlant(t, at, plant)
			})
		}
	}
}

func detachWithPlant(t *testing.T, at, plant string) {
	c := newHistoryCase(t)
	c.snapshot(t)
	outside := t.TempDir()
	secret := []byte("\xfftOcABCDmade-up outside content ")
	secret = append(secret, make([]byte, outsideSize-len(secret))...)
	if err := os.WriteFile(filepath.Join(outside, "file"), secret, 0o644); err != nil {
		t.Fatal(err)
	}
	lender := filepath.Join(outside, "lender")
	runCheckoutGit(t, outside, "init", "-q", "--bare", lender)
	objects := filepath.Join(c.checkout, ".git", "objects")
	var id, content, pack string
	if at == "named" {
		id, content = heldOnlyByTheRepository(t, lender)
		packing := exec.Command("git", "--git-dir", lender, "pack-objects", "-q", filepath.Join(lender, "objects", "pack", "pack"))
		packing.Stdin = strings.NewReader(id + "\n")
		if out, err := packing.CombinedOutput(); err != nil {
			t.Fatalf("git pack-objects: %v: %s", err, out)
		}
		runCheckoutGit(t, lender, "--git-dir", lender, "prune-packed")
		c.refTo(t, id)
		pack = onlyPack(t, filepath.Join(lender, "objects"))
		if plant != "alternates" {
			copyPack(t, pack, filepath.Join(objects, "pack"))
			pack = filepath.Join(objects, "pack", filepath.Base(pack))
		}
	} else {
		runCheckoutGit(t, c.checkout, "repack", "-adq")
		pack = onlyPack(t, objects)
		if plant == "alternates" {
			copyPack(t, pack, filepath.Join(lender, "objects", "pack"))
			if err := errors.Join(os.Remove(pack+".pack"), os.Remove(pack+".idx")); err != nil {
				t.Fatal(err)
			}
		}
	}
	var err error
	switch plant {
	case "fifo":
		if err = os.Remove(pack + ".pack"); err == nil {
			err = makeFIFO(pack + ".pack")
		}
	case "devzero":
		if err = os.Remove(pack + ".pack"); err == nil {
			err = os.Symlink("/dev/zero", pack+".pack")
		}
	case "index":
		if err = os.Remove(pack + ".idx"); err == nil {
			err = os.Symlink(filepath.Join(outside, "file"), pack+".idx")
		}
	case "alternates":
		pattern := "*rev-list*"
		if at == "fork point" {
			pattern = "*'^{tree}'*"
		}
		gitBefore(t, c.e, pattern, "printf '%s\\n' "+q(filepath.Join(lender, "objects"))+" > "+q(filepath.Join(objects, "info", "alternates")))
	}
	if err != nil {
		t.Fatal(err)
	}
	opened := watchOpens(t, outside)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	start := time.Now()
	release, err := c.e.detachSnapshotStore(ctx, c.run, c.checkout)
	release()
	took := time.Since(start)
	t.Logf("detach after %v: %v", took, err)
	if got := opened(); len(got) > 0 {
		t.Errorf("the detach opened outside the checkout: %s", strings.Join(got, ", "))
	}
	if errors.Is(err, context.DeadlineExceeded) || took >= 20*time.Second {
		t.Errorf("the detach ran for %v: %v", took, err)
	}
	if !c.e.repoMaintenanceMu.TryLock() {
		t.Fatal("repoMaintenanceMu is held after the detach")
	}
	c.e.repoMaintenanceMu.Unlock()
	if !c.e.snapshotLock(c.run).TryLock() {
		t.Fatal("the snapshot lock is held after the detach")
	}
	c.e.snapshotLock(c.run).Unlock()
	if err != nil {
		for _, shown := range []string{strconv.Itoa(outsideSize), "1094861636", "made-up outside"} {
			if strings.Contains(err.Error(), shown) {
				t.Errorf("the detach's error shows %q of the file outside: %v", shown, err)
			}
		}
	}
	if err = os.Remove(filepath.Join(objects, "info", "alternates")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if id != "" {
		readsNot(t, c.store, id, content)
	}
}

// onlyPack is the path, without its extension, of the one pack in objects.
func onlyPack(t *testing.T, objects string) string {
	t.Helper()
	packs, err := filepath.Glob(filepath.Join(objects, "pack", "*.pack"))
	if err != nil || len(packs) != 1 {
		t.Fatalf("the packs of %s: %v, %v", objects, packs, err)
	}
	return strings.TrimSuffix(packs[0], ".pack")
}

// copyPack copies the pack and index of pack, a path without its extension,
// into dir.
func copyPack(t *testing.T, pack, dir string) {
	t.Helper()
	for _, ext := range []string{".pack", ".idx"} {
		data, err := os.ReadFile(pack + ext)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, filepath.Base(pack)+ext), data, 0o444)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestARemovalCopiesWhatItCannotLink repacks a checkout after its snapshot
// and removes it where no object file can be hard-linked, with more to copy
// than the cap on copies that take no free disk: the removal finishes and
// the history reads in full.
func TestARemovalCopiesWhatItCannotLink(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	runCheckoutGit(t, c.checkout, "repack", "-adq")
	refused := refuseObjectLinks(t)
	c.removed(t)
	c.reads(t)
	if refused.Load() == 0 || c.borrows(t) != c.repo || !c.pinned(t) {
		t.Fatalf("links refused %d, the history borrows %q, pinned %v", refused.Load(), c.borrows(t), c.pinned(t))
	}
}

// TestARemovalWithoutDiskForItsCopiesKeepsTheCheckout detaches the same
// history while other writes hold all the free disk: the detach fails
// naming the free disk and changes nothing, and once the disk is free the
// next removal finishes. A refused copy leaves the checkout reader short
// until its next update (checkoutReader), so the history is read after it.
func TestARemovalWithoutDiskForItsCopiesKeepsTheCheckout(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	runCheckoutGit(t, c.checkout, "repack", "-adq")
	alternates, packs := c.alternates(t), c.packs(t)
	refuseObjectLinks(t)
	leaveFree(t, c.e, c.store, 0)
	release, err := c.e.detachSnapshotStore(t.Context(), c.run, c.checkout)
	release()
	t.Logf("detach: %v", err)
	if !errors.Is(err, ErrSnapshotStorageLimit) || !strings.Contains(err.Error(), "bytes free") {
		t.Fatalf("detach: %v", err)
	}
	if c.alternates(t) != alternates || c.pinned(t) || !slices.Equal(c.packs(t), packs) {
		t.Fatalf("a failed detach changed the history: alternates %q, pinned %v, packs %v", c.alternates(t), c.pinned(t), c.packs(t))
	}
	c.noScratch(t)
	c.e.vmReceiveReserved = 0
	c.removed(t)
	c.reads(t)
}

// TestServerStartRemovesAShareScratch leaves a share's scratch folder, as a
// server stopped during a removal does: the next start removes it and keeps
// the history.
func TestServerStartRemovesAShareScratch(t *testing.T) {
	c := newHistoryCase(t)
	c.snapshot(t)
	scratch, err := c.e.scratchBeside(c.run, "share")
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(scratch, "check", "objects", "pack", "pack-made-up.pack"), "made-up pack\n")
	again, err := New(c.e.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if _, err = os.Lstat(scratch); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the share scratch after a start: %v", err)
	}
	c.readsNew(t)
}
