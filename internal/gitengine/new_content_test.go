package gitengine

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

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
