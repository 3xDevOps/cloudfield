package gitengine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	index, err := e.scratchIndex(t.Context(), store, checkout, run)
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
	_, err = e.checkCaptureBounds(ctx, run, checkout, index, held, 1<<20, ErrEvidenceStorageLimit, true)
	return err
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
	gitBin, err := exec.LookPath(e.cfg.GitPath)
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + calls + "\nexec " + gitBin + " \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = wrapper
	stop := readsOf(t, filepath.Join(checkout, "data.bin"), filepath.Join(checkout, "new.bin"))
	err = e.preflight(t, t.Context(), "run-reread", checkout, index)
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

// TestSnapshotLeavesOutUnreadUntrackedFilesOverTheLimit gives a snapshot
// untracked files alone over the limit, within the free disk and then one
// past it: each is left out without being read.
func TestSnapshotLeavesOutUnreadUntrackedFilesOverTheLimit(t *testing.T) {
	e, _, checkout, _ := preflightSession(t, "ws-unread", "run-unread")
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := range 3 {
		paths = append(paths, filepath.Join(checkout, fmt.Sprintf("big%d.bin", i)))
		sparseFile(t, paths[i], MaxSnapshotInputBytes+1)
	}
	for _, size := range []int64{MaxSnapshotInputBytes + 1, int64(free) + (1 << 30)} {
		if err = os.Truncate(paths[0], size); err != nil {
			t.Fatal(err)
		}
		stop := readsOf(t, paths...)
		lock := e.snapshotLock("run-unread")
		lock.Lock()
		_, _, leftOut, stageErr := e.stageSnapshotTreeLocked(t.Context(), "run-unread", checkout, MaxSnapshotInputBytes, ErrSnapshotStorageLimit)
		lock.Unlock()
		if reads := stop(); reads != 0 {
			t.Fatalf("with big0.bin of %d bytes the snapshot read the files it left out %d times", size, reads)
		}
		if stageErr != nil || len(leftOut) != len(paths) {
			t.Fatalf("with big0.bin of %d bytes the snapshot = %+v, %v; want every big file left out", size, leftOut, stageErr)
		}
	}
}

// linkSession is a session whose workspace main holds a symlink, link,
// snapshotted once. It returns the session's checkout and snapshot store.
func linkSession(t *testing.T, ws domain.WorkspaceID, run domain.RunID) (*Engine, string, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, ws)
	repo, err := e.existingRepoPath(ws)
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
	return e, checkout, store
}

// stage runs a capture of run with a 1 MiB limit.
func (e *Engine) stage(ctx context.Context, run domain.RunID, checkout string) error {
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	_, _, _, err := e.stageSnapshotTreeLocked(ctx, run, checkout, 1<<20, ErrEvidenceStorageLimit)
	return err
}

func TestCaptureCountsAFileThatReplacedASymlink(t *testing.T) {
	e, checkout, store := linkSession(t, "ws-link", "run-link")
	link := filepath.Join(checkout, "link")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	randomTestFile(t, link, 2<<20)
	before := objectBytes(t, store)
	err := e.stage(t.Context(), "run-link", checkout)
	if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), `"link"`) {
		t.Fatalf("capture of a file over the limit where a symlink was = %v, want a refusal naming it", err)
	}
	if after := objectBytes(t, store); after-before > 1<<20 {
		t.Fatalf("the refused capture wrote %d bytes into the snapshot store", after-before)
	}
}

// TestCaptureOfASymlinkToANewFileCountsTheFile replaces the tracked
// file.txt with a symlink to a new file of exactly the limit. A snapshot's
// preflight and staged tree count the same regular files: the file passes
// both, and one new byte beside it is refused before staging.
func TestCaptureOfASymlinkToANewFileCountsTheFile(t *testing.T) {
	for _, extra := range []int{0, 1} {
		e, checkout, store := linkSession(t, "ws-artifact", "run-artifact")
		randomTestFile(t, filepath.Join(checkout, "artifact.bin"), 1<<20)
		if extra > 0 {
			randomTestFile(t, filepath.Join(checkout, "extra.bin"), extra)
		}
		if err := os.Remove(filepath.Join(checkout, "file.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("artifact.bin", filepath.Join(checkout, "file.txt")); err != nil {
			t.Fatal(err)
		}
		before := objectBytes(t, store)
		lock := e.snapshotLock("run-artifact")
		lock.Lock()
		_, _, _, err := e.stageSnapshotTreeLocked(t.Context(), "run-artifact", checkout, 1<<20, ErrSnapshotStorageLimit)
		lock.Unlock()
		if extra == 0 {
			if err != nil {
				t.Fatalf("capture of a 1 MiB artifact at a 1 MiB limit = %v", err)
			}
			continue
		}
		if !errors.Is(err, ErrSnapshotStorageLimit) || !strings.Contains(err.Error(), "holds at least") {
			t.Fatalf("capture of a 1 MiB artifact and %d new bytes at a 1 MiB limit = %v, want the preflight's refusal", extra, err)
		}
		if after := objectBytes(t, store); after != before {
			t.Fatalf("the refused capture changed the store's objects from %d to %d bytes", before, after)
		}
	}
}

// TestFileDiffKeepsNoBlobIDs refuses a Files diff whose new content is over
// the limit. The diff holds no snapshot lock, so it keeps no blob ids that a
// concurrent checkout removal could miss.
func TestFileDiffKeepsNoBlobIDs(t *testing.T) {
	e, checkout, _ := linkSession(t, "ws-filediff", "run-filediff")
	path := filepath.Join(checkout, "new.bin")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Sparse: hashing reads zeros, and nothing is staged.
	if err := os.Truncate(path, MaxSnapshotInputBytes+1); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, checkout, "add", "new.bin")
	if _, err := e.FileDiff(t.Context(), "run-filediff", "new.bin"); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("Files diff over the limit = %v, want ErrSnapshotStorageLimit", err)
	}
	e.mu.Lock()
	kept, ok := e.captureIDs["run-filediff"]
	e.mu.Unlock()
	if ok {
		t.Fatalf("the Files diff kept %d blob ids", len(kept))
	}
}

func TestCaptureSkipsAFileBehindADirectoryThatBecameASymlink(t *testing.T) {
	e, checkout, _ := linkSession(t, "ws-dirlink", "run-dirlink")
	if err := os.Mkdir(filepath.Join(checkout, "current"), 0o755); err != nil {
		t.Fatal(err)
	}
	randomTestFile(t, filepath.Join(checkout, "current", "config"), 4096)
	gitOutput(t, checkout, "add", "current/config")
	gitOutput(t, checkout, "-c", "user.name=Agent", "-c", "user.email=agent@example.test", "commit", "-q", "-m", "config")
	if err := e.writeSnapshotTreeOnce(t, "run-dirlink", checkout); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(checkout, "current"), filepath.Join(checkout, "v2")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("v2", filepath.Join(checkout, "current")); err != nil {
		t.Fatal(err)
	}
	if err := e.stage(t.Context(), "run-dirlink", checkout); err != nil {
		t.Fatalf("capture with current/config behind the symlink current = %v", err)
	}
}
