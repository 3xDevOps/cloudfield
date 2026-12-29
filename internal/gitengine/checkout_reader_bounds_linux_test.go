package gitengine

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // git names sha1 objects by their SHA-1.
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// refuseCheckoutLinks makes every link of a file under a checkout's
// .git/objects fail, as when the server's user may not hard-link a file the
// session owns, and lowers the cap on copies that take no free disk to one
// byte, until the test ends.
func refuseCheckoutLinks(t *testing.T, err error) {
	t.Helper()
	linkObject = func(f *os.File, dst string) error {
		if path, readErr := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd()))); readErr == nil && strings.Contains(path, "/.git/objects/") {
			return &os.LinkError{Op: "linkat", Old: path, New: dst, Err: err}
		}
		return linkOpenFile(f, dst)
	}
	maxObjectCopyBytes = 1
	t.Cleanup(func() { linkObject, maxObjectCopyBytes = linkOpenFile, MaxSnapshotInputBytes })
}

func refreshReader(ctx context.Context, e *Engine, checkout string) (string, error) {
	locks := e.storeLocksOf(readerRun)
	locks.alternates.Lock()
	defer locks.alternates.Unlock()
	return e.checkoutReader(ctx, readerRun, checkout)
}

// treeBytes is the size of the distinct files under dir.
func treeBytes(t *testing.T, dir string) int64 {
	t.Helper()
	seen := map[uint64]bool{}
	var total int64
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if ino := statOf(info).ino; !seen[ino] {
			seen[ino] = true
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

func randomFile(t *testing.T, path string, size int) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(path, data, 0o444); err != nil {
		t.Fatal(err)
	}
}

func TestRangeOfAStoreNamingItsCheckoutReadsThroughTheReader(t *testing.T) {
	for _, plant := range readerPlants {
		if plant.refusable {
			continue
		}
		t.Run(plant.name, func(t *testing.T) {
			h := newReaderHost(t)
			e, checkout := writeCheckout(t, readerWS, readerRun)
			runCheckoutGit(t, checkout, "repack", "-adq")
			from, to := snapshotRange(t, e, readerRun, checkout)
			store, err := e.snapshotStorePath(readerRun)
			if err != nil {
				t.Fatal(err)
			}
			putFile(t, filepath.Join(store, "objects", "info", "alternates"), filepath.Join(checkout, ".git", "objects")+"\n")
			// Watch the files themselves so another process listing the
			// temporary directory cannot be mistaken for a file read.
			if watched := plant.plant(t, e, checkout, "", h); watched != h.dir {
				t.Fatalf("the plant names %s, want the host files in %s", watched, h.dir)
			}
			textOpens, packOpens := watchOpens(t, h.text), watchOpens(t, h.pack)
			ctx, cancel := context.WithTimeout(t.Context(), readerDeadline)
			defer cancel()
			start := time.Now()
			patch, err := e.RunPatch(ctx, readerRun, PatchRequest{From: from, To: to})
			if took := time.Since(start); err != nil || took >= readerDeadline || !strings.Contains(patch.Text, "+two") {
				t.Fatalf("range after %s = %q, %v; want the second edit", took.Round(time.Millisecond), patch.Text, err)
			}
			if got := append(textOpens(), packOpens()...); len(got) > 0 {
				t.Fatalf("the range opened %s", strings.Join(got, ", "))
			}
		})
	}
}

func TestServerStartPointsStoresNamingTheirCheckoutAtTheReader(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	alternates := filepath.Join(store, "objects", "info", "alternates")
	putFile(t, alternates, filepath.Join(checkout, ".git", "objects")+"\n")
	again, err := New(e.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if data, readErr := os.ReadFile(alternates); readErr != nil || strings.TrimSpace(string(data)) != filepath.Join(store, checkoutReaderDir, "objects") {
		t.Fatalf("the store's alternates after a start = %q, %v; want its checkout reader", data, readErr)
	}
	if patch, patchErr := again.RunPatch(t.Context(), readerRun, PatchRequest{}); patchErr != nil || !strings.Contains(patch.Text, "+new") {
		t.Fatalf("RunPatch = %q, %v", patch.Text, patchErr)
	}
}

// TestServerStartsPastAStoreItCannotPointAtTheReader leaves a file where a
// store's checkout reader would go, so its alternates cannot name it.
func TestServerStartsPastAStoreItCannotPointAtTheReader(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	alternates := filepath.Join(store, "objects", "info", "alternates")
	putFile(t, alternates, filepath.Join(checkout, ".git", "objects")+"\n")
	if err = os.RemoveAll(filepath.Join(store, checkoutReaderDir)); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(store, checkoutReaderDir), "not a folder\n")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	again, err := New(e.cfg)
	slog.SetDefault(previous)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if !strings.Contains(logs.String(), "run="+string(readerRun)) || !strings.Contains(logs.String(), "checkout reader") {
		t.Fatalf("the start logged %q, want a line naming %s", logs.String(), readerRun)
	}
	if _, statErr := os.Lstat(alternates); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the store's alternates are still there: %v", statErr)
	}
	if out, gitErr := exec.Command("git", "--git-dir", store, "cat-file", "-e", head).CombinedOutput(); gitErr == nil {
		t.Fatalf("git found the checkout's %s through the store: %s", head, out)
	}
}

// linkScratch links the checkout's objects into a new scratch folder, as a
// fetch or a commit does, and returns the folder.
func linkScratch(t *testing.T, checkout string) (string, error) {
	t.Helper()
	objects, err := os.OpenRoot(filepath.Join(checkout, ".git", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = objects.Close() }()
	scratch := t.TempDir()
	return scratch, linkCheckoutObjects(t.Context(), objects, filepath.Join(scratch, "objects"), &objectCopies{dir: filepath.Join(scratch, "copies")})
}

// TestLinkingObjectsCopiesAFileOnceWhateverItsNames gives one file ten pack
// names, each with its own index.
func TestLinkingObjectsCopiesAFileOnceWhateverItsNames(t *testing.T) {
	const size = 8 << 20
	_, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	_, idx, dir := readerPack(t, checkout)
	randomFile(t, filepath.Join(dir, "pack-a0.pack"), size)
	name := func(i int) {
		if i > 0 {
			if err := os.Link(filepath.Join(dir, "pack-a0.pack"), filepath.Join(dir, fmt.Sprintf("pack-a%d.pack", i))); err != nil {
				t.Fatal(err)
			}
		}
		readerCopy(t, idx, filepath.Join(dir, fmt.Sprintf("pack-a%d.idx", i)))
	}
	for i := range 10 {
		name(i)
	}
	refuseCheckoutLinks(t, syscall.EPERM)
	maxObjectCopyBytes = 2 * size
	scratch, err := linkScratch(t, checkout)
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if got := treeBytes(t, scratch); got > 2*size {
		t.Fatalf("the scratch folder holds %d bytes for one %d-byte file", got, size)
	}
}

func TestLinkingObjectsRefusesAFileAtTheLinkLimit(t *testing.T) {
	const size = 8 << 20
	_, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	_, idx, dir := readerPack(t, checkout)
	randomFile(t, filepath.Join(dir, "pack-a0.pack"), size)
	readerCopy(t, idx, filepath.Join(dir, "pack-a0.idx"))
	refuseCheckoutLinks(t, syscall.EMLINK)
	scratch, err := linkScratch(t, checkout)
	if !errors.Is(err, syscall.EMLINK) {
		t.Fatalf("link = %v, want %v", err, syscall.EMLINK)
	}
	if got := treeBytes(t, scratch); got >= size {
		t.Fatalf("the reader copied %d bytes of a file it may not link", got)
	}
}

// writeLooseBlobs writes files distinct blobs as loose objects under objects.
func writeLooseBlobs(t *testing.T, objects string, files int) {
	t.Helper()
	var data bytes.Buffer
	z := zlib.NewWriter(&data)
	for i := range files {
		body := fmt.Sprintf("made-up blob %d\n", i)
		data.Reset()
		z.Reset(&data)
		_, _ = fmt.Fprintf(z, "blob %d\x00%s", len(body), body)
		_ = z.Close()
		sum := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body))) //nolint:gosec // git's object id.
		id := hex.EncodeToString(sum[:])
		if err := os.MkdirAll(filepath.Join(objects, id[:2]), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(objects, id[:2], id[2:]), data.Bytes(), 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCheckoutReaderStopsAtItsDeadline gives a refresh a checkout with many
// loose objects, many other entries in its objects folder, then a reader
// with many objects the checkout no longer holds, and each a short deadline;
// later refreshes go on from where it stopped. Each must stop at its
// deadline but for the file operation under way, and hold no list of the
// folder in memory.
func TestCheckoutReaderStopsAtItsDeadline(t *testing.T) {
	const files, deadline, slack, maxAlloc = 300000, 200 * time.Millisecond, 5 * time.Second, 1 << 20
	plant := func(t *testing.T, dir string, files int) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range files {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%038x", i)), nil, 0o444); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name  string
		plant func(t *testing.T, e *Engine, checkout string)
	}{
		{"loose objects", func(t *testing.T, _ *Engine, checkout string) {
			writeLooseBlobs(t, filepath.Join(checkout, ".git", "objects"), files/6)
		}},
		{"entries beside the object folders", func(t *testing.T, _ *Engine, checkout string) {
			plant(t, filepath.Join(checkout, ".git", "objects"), files)
		}},
		{"obsolete links", func(t *testing.T, e *Engine, _ string) {
			store, err := e.snapshotStorePath(readerRun)
			if err != nil {
				t.Fatal(err)
			}
			plant(t, filepath.Join(store, checkoutReaderDir, "objects", "ee"), files)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := writeCheckout(t, readerWS, readerRun)
			putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
			readerSnapshot(t, e, checkout)
			c.plant(t, e, checkout)
			ctx, cancel := context.WithTimeout(t.Context(), deadline)
			defer cancel()
			start := time.Now()
			_, err := e.RunPatch(ctx, readerRun, PatchRequest{})
			if took := time.Since(start); took > deadline+slack {
				t.Fatalf("RunPatch with a %s deadline took %s: %v", deadline, took.Round(time.Millisecond), err)
			}
			store, storeErr := e.snapshotStorePath(readerRun)
			if storeErr != nil {
				t.Fatal(storeErr)
			}
			if left, _ := os.ReadDir(filepath.Join(store, checkoutReaderDir, "objects", "ee")); c.name == "obsolete links" && len(left) == 0 {
				t.Fatalf("RunPatch with a %s deadline removed all %d obsolete links", deadline, files)
			}
			expired, expire := context.WithCancel(t.Context())
			expire()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, _ = refreshReader(expired, e, checkout)
			runtime.ReadMemStats(&after)
			if alloc := after.TotalAlloc - before.TotalAlloc; alloc > maxAlloc {
				t.Fatalf("a refresh past its deadline allocated %d bytes for %d files", alloc, files)
			}
			for name, free := range map[string]func() bool{
				"snapshot":   e.snapshotLock(readerRun).TryLock,
				"alternates": e.storeLocksOf(readerRun).alternates.TryLock,
			} {
				if !free() {
					t.Fatalf("the %s lock is still held", name)
				}
			}
			e.snapshotLock(readerRun).Unlock()
			e.storeLocksOf(readerRun).alternates.Unlock()
			for i := range 10 {
				ctx, cancel := context.WithTimeout(t.Context(), readerDeadline)
				_, err = refreshReader(ctx, e, checkout)
				cancel()
				if err == nil {
					return
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("refresh %d: %v", i+1, err)
				}
				t.Logf("refresh %d: %v", i+1, err)
			}
			t.Fatalf("10 refreshes of %s each after the cut-short one never finished", readerDeadline)
		})
	}
}

// TestCheckoutReaderKeepsWhatItCheckedPastItsDeadline gives a checkout loose
// objects that take several deadlines to check: each refresh cut short keeps
// what it checked, so the refreshes after it finish.
func TestCheckoutReaderKeepsWhatItCheckedPastItsDeadline(t *testing.T) {
	const blobs, perObject, deadline, refreshes = 40, 25 * time.Millisecond, 300 * time.Millisecond, 40
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	writeLooseBlobs(t, filepath.Join(checkout, ".git", "objects"), blobs)
	objectLinked = func(string) { time.Sleep(perObject) }
	t.Cleanup(func() { objectLinked = nil })
	cut := 0
	for range refreshes {
		ctx, cancel := context.WithTimeout(t.Context(), deadline)
		_, err := refreshReader(ctx, e, checkout)
		cancel()
		if err == nil {
			if cut < 2 {
				t.Fatalf("the refreshes finished after %d cut short, want a walk longer than one deadline", cut)
			}
			return
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("refresh %d: %v", cut+1, err)
		}
		cut++
	}
	t.Fatalf("%d refreshes, each cut short at %s, never finished checking %d loose objects", refreshes, deadline, blobs)
}

// TestCheckoutReaderKeepsWhatItCheckedWhenItsDeadlineEndsTheCheckIn holds
// the one check turn until the refresh's deadline has passed: the refresh
// still checks in what it checked, and the next checks none of it again.
func TestCheckoutReaderKeepsWhatItCheckedWhenItsDeadlineEndsTheCheckIn(t *testing.T) {
	const blobs, deadline = 5, 300 * time.Millisecond
	saved := maxObjectChecks
	maxObjectChecks = 1
	t.Cleanup(func() { maxObjectChecks = saved })
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	writeLooseBlobs(t, filepath.Join(checkout, ".git", "objects"), blobs)
	linked := 0
	objectLinked = func(string) { linked++ }
	t.Cleanup(func() { objectLinked = nil })
	holder := e.objectCheckOf("run-holder")
	if err := e.checkTurns.take(t.Context(), holder); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(2*deadline, func() { e.checkTurns.release(holder) })
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	_, err := refreshReader(ctx, e, checkout)
	cancel()
	if linked != blobs {
		t.Fatalf("first refresh checked %d loose objects (err %v), want %d", linked, err, blobs)
	}
	linked = 0
	if _, err = refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatal(err)
	}
	if linked != 0 {
		t.Fatalf("the refresh after the deadline checked %d loose objects again, want 0", linked)
	}
}

// TestCheckoutReaderFreesWhatItNoLongerNeedsFirst leaves an obsolete copy
// and crash-left files in the reader, then refreshes with no free disk.
func TestCheckoutReaderFreesWhatItNoLongerNeedsFirst(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	dst, err := refreshReader(t.Context(), e, checkout)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	old, err := filepath.Glob(filepath.Join(dst, "pack", "*.pack"))
	if err != nil || len(old) != 1 {
		t.Fatalf("the reader holds packs %v, %v", old, err)
	}
	crashed := []string{filepath.Join(dst, "pack", ".copy-123")}
	for _, path := range crashed {
		putFile(t, path, "left by a crash\n")
	}
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	runCheckoutGit(t, checkout, "add", "new.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "new")
	runCheckoutGit(t, checkout, "repack", "-adq")
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	e.vmReceiveReserved = int64(free)
	if _, err = refreshReader(t.Context(), e, checkout); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("refresh with no free disk = %v, want %v", err, ErrSnapshotStorageLimit)
	}
	for _, path := range append(old, crashed...) {
		if _, statErr := os.Stat(path); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("%s is still in the reader: %v", path, statErr)
		}
	}
}

func TestOwnershipCheckLinksFromTheCheckoutReader(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "own.txt"), "own content\n")
	runCheckoutGit(t, checkout, "add", "own.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	runCheckoutGit(t, checkout, "repack", "-adq")
	refuseCheckoutLinks(t, syscall.EPERM)
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	held, err := e.sessionHolds(t.Context(), readerRun, store, checkout, []string{head})
	if err != nil || !held[head] {
		t.Fatalf("sessionHolds = %v, %v; want %s held", held, err, head)
	}
}
