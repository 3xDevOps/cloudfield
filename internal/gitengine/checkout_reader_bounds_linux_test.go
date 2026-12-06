package gitengine

import (
	"bytes"
	"context"
	"crypto/rand"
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

	"github.com/3xDevOps/cloudfield/internal/disk"
	"golang.org/x/sys/unix"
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

// readerBytes is the size of the distinct files under the run's checkout
// reader.
func readerBytes(t *testing.T, e *Engine) int64 {
	t.Helper()
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint64]bool{}
	var total int64
	err = filepath.WalkDir(filepath.Join(store, checkoutReaderDir), func(path string, d fs.DirEntry, err error) error {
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
			opens := watchOpens(t, plant.plant(t, e, checkout, "", h))
			ctx, cancel := context.WithTimeout(t.Context(), readerDeadline)
			defer cancel()
			start := time.Now()
			patch, err := e.RunPatch(ctx, readerRun, PatchRequest{From: from, To: to})
			if took := time.Since(start); err != nil || took >= readerDeadline || !strings.Contains(patch.Text, "+two") {
				t.Fatalf("range after %s = %q, %v; want the second edit", took.Round(time.Millisecond), patch.Text, err)
			}
			if got := opens(); len(got) > 0 {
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

// TestCheckoutReaderCopiesAFileOnceWhateverItsNames gives one file ten pack
// names, each with its own index, and then an eleventh.
func TestCheckoutReaderCopiesAFileOnceWhateverItsNames(t *testing.T) {
	const size = 8 << 20
	e, checkout := writeCheckout(t, readerWS, readerRun)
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
	if _, err := refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := readerBytes(t, e); got > 2*size {
		t.Fatalf("the reader holds %d bytes for one %d-byte file", got, size)
	}
	name(10)
	if _, err := refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := readerBytes(t, e); got > 2*size {
		t.Fatalf("the reader holds %d bytes for one %d-byte file after another name", got, size)
	}
}

func TestCheckoutReaderRefusesAFileAtTheLinkLimit(t *testing.T) {
	const size = 8 << 20
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	_, idx, dir := readerPack(t, checkout)
	randomFile(t, filepath.Join(dir, "pack-a0.pack"), size)
	readerCopy(t, idx, filepath.Join(dir, "pack-a0.idx"))
	refuseCheckoutLinks(t, syscall.EMLINK)
	if _, err := refreshReader(t.Context(), e, checkout); !errors.Is(err, syscall.EMLINK) {
		t.Fatalf("refresh = %v, want %v", err, syscall.EMLINK)
	}
	if got := readerBytes(t, e); got >= size {
		t.Fatalf("the reader copied %d bytes of a file it may not link", got)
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
			plant(t, filepath.Join(checkout, ".git", "objects", "ee"), files/6)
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
			for range 10 {
				ctx, cancel := context.WithTimeout(t.Context(), readerDeadline)
				_, err = refreshReader(ctx, e, checkout)
				cancel()
				if err == nil {
					return
				}
			}
			t.Fatalf("10 refreshes after the cut-short one never finished: %v", err)
		})
	}
}

// TestCheckoutReaderFreesWhatItNoLongerNeedsFirst leaves an obsolete copy
// and crash-left files in the reader, then refreshes with no free disk.
func TestCheckoutReaderFreesWhatItNoLongerNeedsFirst(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	refuseCheckoutLinks(t, syscall.EPERM)
	dst, err := refreshReader(t.Context(), e, checkout)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	old, err := filepath.Glob(filepath.Join(dst, "pack", "*.pack"))
	if err != nil || len(old) != 1 {
		t.Fatalf("the reader holds packs %v, %v", old, err)
	}
	crashed := []string{
		filepath.Join(dst, "pack", ".copy-123"),
		filepath.Join(filepath.Dir(dst), "copies", "pack.pack-x.pack.1-2-3-4.part"),
	}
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

// TestCheckoutReaderFinishesACopyLongerThanItsDeadline gives each refresh
// a deadline shorter than one copy of a large pack.
func TestCheckoutReaderFinishesACopyLongerThanItsDeadline(t *testing.T) {
	const size, deadline, attempts = 256 << 20, 20 * time.Millisecond, 200
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	_, idx, dir := readerPack(t, checkout)
	randomFile(t, filepath.Join(dir, "pack-big.pack"), size)
	readerCopy(t, idx, filepath.Join(dir, "pack-big.idx"))
	refuseCheckoutLinks(t, syscall.EPERM)
	for i := range attempts {
		ctx, cancel := context.WithTimeout(t.Context(), deadline)
		dst, err := refreshReader(ctx, e, checkout)
		cancel()
		if err == nil {
			if i == 0 {
				t.Fatalf("one refresh copied %d bytes within %s", size, deadline)
			}
			packs, globErr := filepath.Glob(filepath.Join(dst, "pack", "*.pack"))
			for _, pack := range packs {
				if info, statErr := os.Stat(pack); globErr != nil || statErr != nil || info.Size() == size && !sameBytes(t, pack, filepath.Join(dir, "pack-big.pack")) {
					t.Fatalf("%s is not a copy of the checkout's pack: %v, %v", pack, globErr, statErr)
				}
			}
			return
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("refresh: %v", err)
		}
	}
	t.Fatalf("%d refreshes with a %s deadline never finished copying %d bytes", attempts, deadline, size)
}

func sameBytes(t *testing.T, a, b string) bool {
	t.Helper()
	x, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(x, y)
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

// leaseBound is how long a session's lease may hold up an operation that
// holds the engine's locks.
const leaseBound = 10 * time.Second

// takeLease tries to take a write lease on path, as a session that owns the
// file can, and keeps it until the test ends.
func takeLease(t *testing.T, path string) bool {
	t.Helper()
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = unix.FcntlInt(uintptr(fd), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		_ = unix.Close(fd)
		if !errors.Is(err, unix.EAGAIN) {
			t.Fatalf("lease %s: %v", path, err)
		}
		return false
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return true
}

// keepTakingLease tries to take a write lease on path until it holds one
// or the test ends.
func keepTakingLease(t *testing.T, path string) {
	t.Helper()
	done := make(chan struct{})
	stopped := make(chan struct{})
	t.Cleanup(func() { close(done); <-stopped })
	go func() {
		defer close(stopped)
		for !takeLease(t, path) {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
}

// TestASessionsLeaseLeavesTheLocksAlone takes a write lease on one of the
// checkout's object files, a pack's index or a loose object, before an
// evidence capture or as soon as the capture has linked the file, measures
// how long the capture holds the engine's locks, and checks that no loose
// object of the reader is the checkout's own file.
func TestASessionsLeaseLeavesTheLocksAlone(t *testing.T) {
	for _, file := range []string{"pack index", "loose object"} {
		for _, when := range []string{"before", "during"} {
			t.Run(file+"/"+when, func(t *testing.T) {
				e, checkout := writeCheckout(t, readerWS, readerRun)
				runCheckoutGit(t, checkout, "repack", "-adq")
				var target, name string
				if file == "pack index" {
					_, target, _ = readerPack(t, checkout)
				} else {
					putFile(t, filepath.Join(checkout, "own.txt"), "own content\n")
					runCheckoutGit(t, checkout, "add", "own.txt")
					runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
					blob := runCheckoutGit(t, checkout, "rev-parse", "HEAD:own.txt")
					target = filepath.Join(checkout, ".git", "objects", blob[:2], blob[2:])
					putFile(t, filepath.Join(checkout, "own.txt"), "own content, changed\n")
				}
				name = filepath.Base(target)
				putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
				if when == "before" {
					if !takeLease(t, target) {
						t.Fatal("no lease on the checkout's file before the capture")
					}
				} else {
					objectLinked = func(linked string) {
						if linked == name {
							objectLinked = nil
							keepTakingLease(t, target)
						}
					}
					t.Cleanup(func() { objectLinked = nil })
				}
				ctx, cancel := context.WithTimeout(t.Context(), 2*leaseBound)
				defer cancel()
				start := time.Now()
				_, err := e.CaptureEvidence(ctx, readerRun, "packet-a")
				if took := time.Since(start); took > leaseBound {
					t.Fatalf("the capture held the locks for %s: %v", took.Round(time.Millisecond), err)
				}
				t.Logf("capture: %v", err)
				if when == "before" {
					rel, relErr := filepath.Rel(filepath.Join(checkout, ".git", "objects"), target)
					if relErr != nil {
						t.Fatal(relErr)
					}
					want := "the session holds a file lease on " + rel + "; it was left out of the server's copy for this pass"
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Fatalf("the capture = %v, want an error saying %q", err, want)
					}
				}
				store, err := e.snapshotStorePath(readerRun)
				if err != nil {
					t.Fatal(err)
				}
				mine, err := os.Stat(target)
				if err != nil {
					t.Fatal(err)
				}
				err = filepath.WalkDir(filepath.Join(store, checkoutReaderDir, "objects"), func(path string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() || !isHex(filepath.Base(filepath.Dir(path)), 2) {
						return err
					}
					if info, statErr := d.Info(); statErr == nil && os.SameFile(info, mine) {
						t.Errorf("the reader's %s is the checkout's own file", path)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
