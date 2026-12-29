package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	need, found, _, err := e.newFileBytes(t.Context(), root, heldContent{repo: repo}, "sha1", files, 2<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	if need != 3<<20 || len(found) != 1 || found[0].path != "big.bin" {
		t.Fatalf("newFileBytes = %d, %+v; want only big.bin's %d bytes", need, found, 3<<20)
	}
}

func TestNewContentErrorShellQuotesTheBaseBranchInCommands(t *testing.T) {
	for _, tc := range []struct{ branch, push, mirror string }{
		{"main", "`git push cloudfield main`", "--branch main --auth github`"},
		{"rel$1", "`git push cloudfield 'rel$1'`", "--branch 'rel$1' --auth github`"},
		{"a;b", "`git push cloudfield 'a;b'`", "--branch 'a;b' --auth github`"},
		{"", "`git push cloudfield <base-branch>`", "--branch <base-branch> --auth github`"},
	} {
		err := newContentError(ErrEvidenceStorageLimit, heldContent{workspace: "ws-1", branch: tc.branch}, 2, 1, nil, false)
		for _, want := range []string{tc.push, tc.mirror} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal for branch %q = %q, want %q", tc.branch, err, want)
			}
		}
	}
}

// TestNewFileBytesHashesChangedKnownFilesInBatches gives newFileBytes ids
// read at an older stat of every file: each file is read again, so each
// counts against the batch, and the first lookup in the workspace
// repository comes after two 8 MiB files, not after all four.
func TestNewFileBytesHashesChangedKnownFilesInBatches(t *testing.T) {
	e := newUnitEngine(t)
	repo := t.TempDir()
	gitOutput(t, repo, "init", "-q", "--bare")
	dir := t.TempDir()
	var files []treeEntry
	known := make(map[string]treeEntry)
	for i := range 4 {
		path := fmt.Sprintf("data-%d.bin", i)
		bigFile(t, filepath.Join(dir, path), i, 8<<20)
		info, err := os.Stat(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, treeEntry{path: path, size: 8 << 20, stat: statOf(info)})
		known[path] = treeEntry{id: strings.Repeat("0", 40), path: path, size: 8 << 20}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	need, _, read, err := e.newFileBytes(t.Context(), root, heldContent{repo: repo}, "sha1", files, 1<<20, known)
	if err != nil {
		t.Fatal(err)
	}
	if need != 8<<20 || len(read) != 2 {
		t.Fatalf("newFileBytes = %d bytes after reading %d files, want %d after 2", need, len(read), 8<<20)
	}
}

// TestNewFileBytesKeepsOnlyLargeFileIDs hashes one file of hashChunk bytes
// and many small ones: only the large file's id is kept for the next capture.
func TestNewFileBytesKeepsOnlyLargeFileIDs(t *testing.T) {
	e := newUnitEngine(t)
	repo := t.TempDir()
	gitOutput(t, repo, "init", "-q", "--bare")
	dir := t.TempDir()
	files := []treeEntry{{path: "big.bin", size: hashChunk}}
	for i := range 100 {
		files = append(files, treeEntry{path: fmt.Sprintf("small-%d.txt", i), size: 64})
	}
	for i, file := range files {
		bigFile(t, filepath.Join(dir, file.path), i, int(file.size))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	_, _, kept, err := e.newFileBytes(t.Context(), root, heldContent{repo: repo}, "sha1", files, 1<<30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := kept["big.bin"]; !ok || len(kept) != 1 {
		t.Fatalf("newFileBytes kept %d ids, want only big.bin's", len(kept))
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

// objectBytes sums the sizes of the files under a store's objects directory.
func objectBytes(t *testing.T, store string) int64 {
	t.Helper()
	var total int64
	err := filepath.WalkDir(filepath.Join(store, "objects"), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}
