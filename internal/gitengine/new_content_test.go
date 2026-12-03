package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestBlobIDStopsWhenCancelled(t *testing.T) {
	dir := t.TempDir()
	bigFile(t, filepath.Join(dir, "results.bin"), 1, 4*hashChunk)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if id, err := blobID(ctx, root, "results.bin", 4*hashChunk, "sha1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("blobID with a cancelled capture = %q, %v; want context.Canceled", id, err)
	}
}

func TestNewFileBytesStopsAtTheLimitLargestFirst(t *testing.T) {
	e := newUnitEngine(t)
	repo := t.TempDir()
	gitOutput(t, repo, "init", "-q", "--bare")
	dir := t.TempDir()
	files := []treeEntry{{path: "small-0.bin", size: 1 << 20}, {path: "big.bin", size: 3 << 20}, {path: "small-1.bin", size: 1 << 20}}
	for i, file := range files {
		bigFile(t, filepath.Join(dir, file.path), i, int(file.size))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	need, found, err := e.newFileBytes(t.Context(), root, repo, files, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	if need != 3<<20 || len(found) != 1 || found[0].path != "big.bin" {
		t.Fatalf("newFileBytes = %d, %+v; want only big.bin's %d bytes", need, found, 3<<20)
	}
}

func TestCopyObjectsReturnsIndexPackError(t *testing.T) {
	e := newUnitEngine(t)
	from := t.TempDir()
	gitOutput(t, from, "init", "-q", "--bare")
	var names strings.Builder
	// Random content does not compress, so the pack outgrows a pipe's
	// buffer and pack-objects blocks unless index-pack's end is closed.
	for range 8 {
		data := make([]byte, 1<<20)
		_, _ = rand.Read(data)
		path := filepath.Join(t.TempDir(), "blob")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		names.WriteString(gitOutput(t, from, "hash-object", "-w", path) + "\n")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err := e.copyObjects(ctx, from, filepath.Join(t.TempDir(), "missing"), names.String())
	if err == nil || ctx.Err() != nil || !strings.Contains(err.Error(), "retain evidence objects") {
		t.Fatalf("copyObjects into a missing repository = %v (context %v), want index-pack's error at once", err, ctx.Err())
	}
}

func TestCapturePreflightKeepsItsRefusal(t *testing.T) {
	e, _, checkout := newContentSession(t, "ws-again", "run-again", 0)
	bigFile(t, filepath.Join(checkout, "results.bin"), 1, MaxSnapshotInputBytes+8)
	first := e.writeSnapshotTreeOnce(t, "run-again", checkout)
	if !errors.Is(first, ErrSnapshotStorageLimit) {
		t.Fatalf("snapshot of a new file over the limit = %v, want ErrSnapshotStorageLimit", first)
	}
	if again := e.writeSnapshotTreeOnce(t, "run-again", checkout); again != first {
		t.Fatalf("second snapshot of the same files = %v, want the kept refusal", again)
	}
	bigFile(t, filepath.Join(checkout, "results.bin"), 2, 8)
	if err := e.writeSnapshotTreeOnce(t, "run-again", checkout); err != nil {
		t.Fatalf("snapshot after shrinking the file = %v", err)
	}
}

func (e *Engine) writeSnapshotTreeOnce(t *testing.T, run domain.RunID, checkout string) error {
	t.Helper()
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	_, err := e.writeSnapshotTreeLocked(t.Context(), run, checkout)
	return err
}

// TestFilesWriteWaitsOnlyForItsOwnSession holds one session's snapshot
// lock, as a long capture does, and checks that another session's write
// still goes through.
func TestFilesWriteWaitsOnlyForItsOwnSession(t *testing.T) {
	e, _, _ := newContentSession(t, "ws-locks", "run-busy", 0)
	if _, _, err := e.CreateRunCheckout(t.Context(), "ws-locks", "run-free", "main", "a task", ""); err != nil {
		t.Fatal(err)
	}
	lock := e.snapshotLock("run-busy")
	lock.Lock()
	busy := make(chan error, 1)
	go func() {
		_, err := e.FilesWrite(t.Context(), "ws-locks", "run-busy", "", "busy.txt", []byte("busy\n"), "", domain.GitIdentity{}, nil)
		busy <- err
	}()
	time.Sleep(200 * time.Millisecond)
	free := make(chan error, 1)
	go func() {
		_, err := e.FilesWrite(t.Context(), "ws-locks", "run-free", "", "free.txt", []byte("free\n"), "", domain.GitIdentity{}, nil)
		free <- err
	}()
	select {
	case err := <-free:
		if err != nil {
			t.Fatalf("write to the free session = %v", err)
		}
	case <-time.After(10 * time.Second):
		lock.Unlock()
		t.Fatal("a write to one session waited on another session's capture")
	}
	lock.Unlock()
	if err := <-busy; err != nil {
		t.Fatalf("write to the busy session = %v", err)
	}
}
