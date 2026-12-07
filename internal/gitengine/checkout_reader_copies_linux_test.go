package gitengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// leaveFree makes the engine count all but free bytes of the disk of path
// as held for other writes.
func leaveFree(t *testing.T, e *Engine, path string, free int64) {
	t.Helper()
	have, err := disk.Free(path)
	if err != nil {
		t.Fatal(err)
	}
	e.vmReceiveReserved = int64(have) - free
}

func TestCheckoutReaderCopiesALooseObjectWithLittleFreeDisk(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "own.txt"), "own content\n")
	runCheckoutGit(t, checkout, "add", "own.txt")
	refuseCheckoutLinks(t, syscall.EPERM)
	leaveFree(t, e, checkout, 200<<20)
	if _, err := refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh with 200 MiB free: %v", err)
	}
}

func TestCheckoutReaderFinishesATailUnderTheFloor(t *testing.T) {
	const size, tail = 64 << 20, 4 << 10
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	_, idx, dir := readerPack(t, checkout)
	big := filepath.Join(dir, "pack-big.pack")
	randomFile(t, big, size)
	readerCopy(t, idx, filepath.Join(dir, "pack-big.idx"))
	refuseCheckoutLinks(t, syscall.EPERM)
	if _, err := refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(store, checkoutReaderDir)
	sum := sha256.Sum256([]byte("pack-big"))
	dst := filepath.Join(reader, "objects", "pack", "pack-"+hex.EncodeToString(sum[:])+".pack")
	info, err := os.Stat(big)
	if err != nil {
		t.Fatal(err)
	}
	key, err := copyKey(info)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(big)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dst, filepath.Join(reader, "copies", key)} {
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, filepath.Join(reader, "copies", partName(dst, key)), string(data[:size-tail]))
	leaveFree(t, e, checkout, 200<<20)
	if _, err = refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh with 200 MiB free and %d bytes left to copy: %v", tail, err)
	}
	if !sameBytes(t, dst, big) {
		t.Fatal("the finished copy differs from the checkout's pack")
	}
}

func TestServerStartLeavesAlternatesItCannotRead(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(e.cfg.CheckoutsDir, "run-detached"+snapshotStoreSuffix)
	alternates := filepath.Join(store, "objects", "info", "alternates")
	putFile(t, alternates, filepath.Join(repo, "objects")+"\n")
	if err = os.Chmod(alternates, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(alternates, 0o600) })
	again, err := New(e.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if _, err = os.Lstat(alternates); err != nil {
		t.Fatalf("the detached store's alternates after a start: %v", err)
	}
}

// TestAmendedPublishAfterTheStartPassSeesTheSessionsTip publishes once,
// takes the store back to what an earlier server left, starts again and
// publishes an amended HEAD.
func TestAmendedPublishAfterTheStartPassSeesTheSessionsTip(t *testing.T) {
	h := newReaderHost(t)
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "own.txt"), "own content\n")
	runCheckoutGit(t, checkout, "add", "own.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "own")
	if _, err := e.PublishRunBranch(t.Context(), readerRun); err != nil {
		t.Fatalf("first publish: %v", err)
	}
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{publishedTipRef, publishingTipRef} {
		if out, gitErr := exec.Command("git", "--git-dir", store, "update-ref", "-d", ref).CombinedOutput(); gitErr != nil {
			t.Fatalf("%v: %s", gitErr, out)
		}
	}
	if err = os.RemoveAll(filepath.Join(store, checkoutReaderDir)); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(store, "objects", "info", "alternates"), filepath.Join(checkout, ".git", "objects")+"\n")
	again, err := New(e.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "--amend", "-m", "own, amended")
	runCheckoutGit(t, checkout, "repack", "-adq")
	opens := watchOpens(t, readerPlants[3].plant(t, again, checkout, "", h))
	if _, err = again.PublishRunBranch(t.Context(), readerRun); err != nil {
		t.Fatalf("amended publish: %v", err)
	}
	if got := opens(); len(got) > 0 {
		t.Fatalf("the publish opened %s", strings.Join(got, ", "))
	}
}

// TestCheckoutReaderKeepsOnePartialCopyPerFile gives one large file four
// pack names and cuts every update short after 5 ms of copying.
func TestCheckoutReaderKeepsOnePartialCopyPerFile(t *testing.T) {
	const size, deadline, bound = 128 << 20, 5 * time.Millisecond, 2 * time.Minute
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	_, idx, dir := readerPack(t, checkout)
	randomFile(t, filepath.Join(dir, "pack-a0.pack"), size)
	for i := range 4 {
		if i > 0 {
			if err := os.Link(filepath.Join(dir, "pack-a0.pack"), filepath.Join(dir, fmt.Sprintf("pack-a%d.pack", i))); err != nil {
				t.Fatal(err)
			}
		}
		readerCopy(t, idx, filepath.Join(dir, fmt.Sprintf("pack-a%d.idx", i)))
	}
	contexts := copyContexts(t, size, deadline)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "pack-a0.pack"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := copyKey(info)
	if err != nil {
		t.Fatal(err)
	}
	var copied int64
	for start := time.Now(); time.Since(start) < bound; {
		ctx, cancel := contexts()
		_, err = refreshReader(ctx, e, checkout)
		cancel()
		parts, _ := filepath.Glob(filepath.Join(store, checkoutReaderDir, "copies", "*."+key+".part"))
		if len(parts) > 1 {
			t.Fatalf("the reader keeps %d partial copies of one file: %v", len(parts), parts)
		}
		if err == nil {
			return
		}
		if len(parts) == 1 {
			part, statErr := os.Stat(parts[0])
			if statErr != nil {
				t.Fatal(statErr)
			}
			if part.Size() < copied {
				t.Fatalf("an update took the partial copy back from %d to %d bytes", copied, part.Size())
			}
			copied = part.Size()
		}
	}
	t.Fatalf("updates with %s of copying each never finished in %s: %v", deadline, bound, err)
}

func TestReadQueuedBehindTheReaderStopsAtItsDeadline(t *testing.T) {
	const deadline, slack = 300 * time.Millisecond, 2 * time.Second
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	locks := e.storeLocksOf(readerRun)
	locks.alternates.Lock()
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()
		_, err := e.RunPatch(ctx, readerRun, PatchRequest{})
		done <- err
	}()
	select {
	case err := <-done:
		locks.alternates.Unlock()
		if err == nil {
			t.Fatal("RunPatch behind a held reader lock succeeded")
		}
	case <-time.After(deadline + slack):
		locks.alternates.Unlock()
		<-done
		t.Fatalf("RunPatch with a %s deadline still waited for the reader after %s", deadline, time.Since(start).Round(time.Millisecond))
	}
}

func TestReadWaitingForItsIndexCopyStopsAtItsDeadline(t *testing.T) {
	const deadline, slack = 2 * time.Second, 2 * time.Second
	e, checkout := writeCheckout(t, readerWS, readerRun)
	readerSnapshot(t, e, checkout)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	runCheckoutGit(t, checkout, "add", "new.txt")
	locks := e.storeLocksOf(readerRun)
	held := make(chan struct{})
	objectLinked = func(string) {
		objectLinked = nil
		go func() {
			locks.alternates.Lock()
			close(held)
		}()
		// A goroutine queued on a full channel takes it at the next
		// release, ahead of any later Lock.
		time.Sleep(100 * time.Millisecond)
	}
	t.Cleanup(func() { objectLinked = nil })
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := e.gitCheckout(ctx, readerRun, checkout, "rev-parse", "HEAD")
		done <- err
	}()
	select {
	case err := <-done:
		<-held
		locks.alternates.Unlock()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a read behind a held index copy lock = %v, want its deadline", err)
		}
	case <-time.After(deadline + slack):
		<-held
		locks.alternates.Unlock()
		<-done
		t.Fatalf("a read with a %s deadline still waited for its index copy after %s", deadline, time.Since(start).Round(time.Millisecond))
	}
}

// TestRemovingACheckoutFinishesAnExtrasReader has a removal give up on an
// extra checkout's reader after the checkout went, then removes again.
func TestRemovingACheckoutFinishesAnExtrasReader(t *testing.T) {
	e, _ := writeCheckout(t, readerWS, readerRun)
	key := domain.RepoKey(readerRun, 1)
	extra, _, err := e.CreateRunCheckout(t.Context(), readerWS, key, "main", "extra", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, extra, "repack", "-adq")
	putFile(t, filepath.Join(extra, "new.txt"), "new\n")
	if err = e.writeSnapshotTreeOnce(t, key, extra); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(store, checkoutReaderDir)
	if _, err = os.Lstat(reader); err != nil {
		t.Fatalf("the extra's reader before the removal: %v", err)
	}
	locks := e.storeLocksOf(key)
	remove := e.cfg.RemoveCheckout
	held := false
	e.cfg.RemoveCheckout = func(ctx context.Context, path string) error {
		removeErr := remove(ctx, path)
		if path == extra {
			locks.alternates.Lock()
			held = true
		}
		return removeErr
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	err = e.RemoveRunCheckout(ctx, readerRun)
	cancel()
	e.cfg.RemoveCheckout = remove
	if held {
		locks.alternates.Unlock()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the first removal = %v, want its deadline", err)
	}
	if _, err = os.Stat(extra); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the extra checkout is still there after the first removal: %v", err)
	}
	if err = e.RemoveRunCheckout(t.Context(), readerRun); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(reader); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the extra's reader is still there after the next removal: %v", err)
	}
}
