package gitengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
