package gitengine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// preflightSession is a session whose workspace main holds data.bin, staged
// once into its snapshot store, with an untracked new.bin the workspace
// lacks. It returns the session's checkout and staging index.
func preflightSession(t *testing.T, ws domain.WorkspaceID, run domain.RunID) (*Engine, string, string, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, ws)
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	randomTestFile(t, filepath.Join(src, "data.bin"), 3<<20)
	gitOutput(t, src, "add", "data.bin")
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "data")
	gitOutput(t, src, "push", "-q", "origin", "main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), ws, run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.writeSnapshotTreeOnce(t, run, checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	index, err := e.scratchIndex(store, checkout, run)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err = os.Chtimes(filepath.Join(checkout, "data.bin"), later, later); err != nil {
		t.Fatal(err)
	}
	randomTestFile(t, filepath.Join(checkout, "new.bin"), 2<<20)
	return e, repo, checkout, index
}

func randomTestFile(t *testing.T, path string, size int) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// preflight runs the capture preflight of run with a 1 MiB limit.
func (e *Engine) preflight(t *testing.T, ctx context.Context, run domain.RunID, checkout, index string) error {
	t.Helper()
	held, err := e.heldRepo(run)
	if err != nil {
		t.Fatal(err)
	}
	return e.checkCaptureBounds(ctx, run, checkout, index, held, 1<<20, ErrEvidenceStorageLimit)
}

func TestCapturePreflightAsksTheWorkspaceAgain(t *testing.T) {
	e, repo, checkout, index := preflightSession(t, "ws-again", "run-again")
	err := e.preflight(t, t.Context(), "run-again", checkout, index)
	if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), `"new.bin"`) {
		t.Fatalf("preflight with new.bin = %v, want a refusal naming it", err)
	}
	gitOutput(t, repo, "hash-object", "-w", filepath.Join(checkout, "new.bin"))
	if err = e.preflight(t, t.Context(), "run-again", checkout, index); err != nil {
		t.Fatalf("preflight once the workspace holds new.bin = %v", err)
	}
}

// readsOf counts the reads of the files at paths until stop is called.
func readsOf(t *testing.T, paths ...string) (stop func() int) {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Skipf("inotify: %v", err)
	}
	for _, path := range paths {
		if _, err = unix.InotifyAddWatch(fd, path, unix.IN_ACCESS); err != nil {
			t.Fatal(err)
		}
	}
	return func() int {
		defer func() { _ = unix.Close(fd) }()
		events := 0
		buf := make([]byte, 64<<10)
		for {
			n, readErr := unix.Read(fd, buf)
			if n <= 0 || readErr != nil {
				return events
			}
			for offset := 0; offset+unix.SizeofInotifyEvent <= n; events++ {
				offset += unix.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(buf[offset+12:]))
			}
		}
	}
}

// TestCapturePreflightDoesNotRereadUnchangedFiles retries a refused
// preflight of a touched held file and a new one. Neither is read again: not
// by the preflight, and not by a git command that compares a file's content
// with the index, which reads it through mmap, where inotify sees no read.
func TestCapturePreflightDoesNotRereadUnchangedFiles(t *testing.T) {
	e, _, checkout, index := preflightSession(t, "ws-reread", "run-reread")
	if err := e.preflight(t, t.Context(), "run-reread", checkout, index); !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("first preflight = %v, want ErrEvidenceStorageLimit", err)
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + calls + "\nexec " + e.cfg.GitPath + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = wrapper
	stop := readsOf(t, filepath.Join(checkout, "data.bin"), filepath.Join(checkout, "new.bin"))
	err := e.preflight(t, t.Context(), "run-reread", checkout, index)
	if reads := stop(); reads != 0 {
		t.Fatalf("the second preflight of unchanged files read them %d times", reads)
	}
	if !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("second preflight = %v, want ErrEvidenceStorageLimit", err)
	}
	log, readErr := os.ReadFile(calls)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(log), "--modified") {
		t.Fatalf("the second preflight asked git to compare file contents:\n%s", log)
	}
}

func TestCapturePreflightRefusesWhatTheDiskCannotStage(t *testing.T) {
	e, _, checkout, index := preflightSession(t, "ws-disk", "run-disk")
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	// Sparse: it takes no disk, but git add would write all of it.
	if err = os.Truncate(filepath.Join(checkout, "new.bin"), int64(free)+(1<<30)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err = e.preflight(t, ctx, "run-disk", checkout, index)
	if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), "insufficient free disk") {
		t.Fatalf("preflight of more than the free disk = %v, want the free-disk refusal", err)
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

func TestCaptureCountsAFileThatReplacedASymlink(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-link")
	repo, err := e.existingRepoPath("ws-link")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	if err = os.Symlink("file.txt", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, src, "add", "link")
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "link")
	gitOutput(t, src, "push", "-q", "origin", "main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-link", "run-link", "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.writeSnapshotTreeOnce(t, "run-link", checkout); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(checkout, "link")
	if err = os.Remove(link); err != nil {
		t.Fatal(err)
	}
	randomTestFile(t, link, 2<<20)
	store, err := e.snapshotStorePath("run-link")
	if err != nil {
		t.Fatal(err)
	}
	before := objectBytes(t, store)
	lock := e.snapshotLock("run-link")
	lock.Lock()
	_, err = e.stageSnapshotTreeLocked(t.Context(), "run-link", checkout, 1<<20, ErrEvidenceStorageLimit)
	lock.Unlock()
	if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), `"link"`) {
		t.Fatalf("capture of a file over the limit where a symlink was = %v, want a refusal naming it", err)
	}
	if after := objectBytes(t, store); after-before > 1<<20 {
		t.Fatalf("the refused capture wrote %d bytes into the snapshot store", after-before)
	}
}
