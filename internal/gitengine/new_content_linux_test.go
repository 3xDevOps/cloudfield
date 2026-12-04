package gitengine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func randomTestFile(t *testing.T, path string, size int) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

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
	_, err := e.stageSnapshotTreeLocked(ctx, run, checkout, 1<<20, ErrEvidenceStorageLimit)
	return err
}

// keptNothing fails when store grew past before or kept a quarantine.
func keptNothing(t *testing.T, store string, before int64) {
	t.Helper()
	if after := objectBytes(t, store); after != before {
		t.Errorf("the failed capture changed the store's objects from %d to %d bytes", before, after)
	}
	if left, _ := filepath.Glob(filepath.Join(store, quarantinePrefix+"*")); len(left) > 0 {
		t.Errorf("the failed capture left %v", left)
	}
}

func TestRefusedCaptureLeavesNoObjects(t *testing.T) {
	for _, name := range []string{"new.bin", "link"} {
		t.Run(name, func(t *testing.T) {
			e, checkout, store := linkSession(t, "ws-refuse", "run-refuse")
			path := filepath.Join(checkout, name)
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			randomTestFile(t, path, 2<<20)
			before := objectBytes(t, store)
			err := e.stage(t.Context(), "run-refuse", checkout)
			if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), `"`+name+`"`) ||
				!strings.Contains(err.Error(), "holds at least") {
				t.Fatalf("capture of %s over the limit = %v, want the preflight's refusal naming it", name, err)
			}
			keptNothing(t, store, before)
		})
	}
}

// TestCaptureOfASymlinkToANewFileCountsTheFile replaces the tracked
// file.txt with a symlink to a new file. The preflight and the staged tree
// count the same regular files: a file of exactly the limit passes both, and
// one byte more is refused before staging.
func TestCaptureOfASymlinkToANewFileCountsTheFile(t *testing.T) {
	for _, size := range []int{1 << 20, 1<<20 + 1} {
		e, checkout, store := linkSession(t, "ws-artifact", "run-artifact")
		randomTestFile(t, filepath.Join(checkout, "artifact.bin"), size)
		if err := os.Remove(filepath.Join(checkout, "file.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("artifact.bin", filepath.Join(checkout, "file.txt")); err != nil {
			t.Fatal(err)
		}
		before := objectBytes(t, store)
		err := e.stage(t.Context(), "run-artifact", checkout)
		if size == 1<<20 {
			if err != nil {
				t.Fatalf("capture of a %d-byte artifact at a 1 MiB limit = %v", size, err)
			}
			continue
		}
		if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), "holds at least") {
			t.Fatalf("capture of a %d-byte artifact at a 1 MiB limit = %v, want the preflight's refusal", size, err)
		}
		keptNothing(t, store, before)
	}
}

// preflight runs the capture preflight of run with a 1 MiB limit.
func (e *Engine) preflight(t *testing.T, ctx context.Context, run domain.RunID, checkout, index string) error {
	t.Helper()
	held, err := e.heldRepo(run)
	if err != nil {
		t.Fatal(err)
	}
	return e.checkNewContent(ctx, run, checkout, index, held, 1<<20, ErrEvidenceStorageLimit)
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

func TestAcceptedCaptureKeepsItsObjects(t *testing.T) {
	e, checkout, store := linkSession(t, "ws-accept", "run-accept")
	path := filepath.Join(checkout, "new.bin")
	randomTestFile(t, path, 4096)
	id := gitOutput(t, checkout, "hash-object", path)
	if err := e.stage(t.Context(), "run-accept", checkout); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "--git-dir", store, "cat-file", "-e", id)
	keptNothing(t, store, objectBytes(t, store))
}

func TestCancelledCaptureLeavesNoObjects(t *testing.T) {
	e, checkout, store := linkSession(t, "ws-cancel", "run-cancel")
	randomTestFile(t, filepath.Join(checkout, "new.bin"), 512<<10)
	dir := t.TempDir()
	staged := filepath.Join(dir, "staged")
	wrapper := filepath.Join(dir, "git")
	// git add runs whole, then the wrapper waits to be killed.
	script := "#!/bin/sh\ncase \"$*\" in *' add -A'*) " + e.cfg.GitPath + " \"$@\"; : > " + staged + "; exec sleep 60;; esac\nexec " + e.cfg.GitPath + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = wrapper
	before := objectBytes(t, store)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.stage(ctx, "run-cancel", checkout) }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(staged); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("git add did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if left, _ := filepath.Glob(filepath.Join(store, quarantinePrefix+"*", "??")); len(left) == 0 {
		t.Fatal("git add wrote no objects into a quarantine")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a cancelled capture succeeded")
	}
	keptNothing(t, store, before)
}

func TestMigrateObjectsMovesPacksAndLooseObjects(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	gitOutput(t, from, "init", "-q", "--bare")
	gitOutput(t, to, "init", "-q", "--bare")
	path := filepath.Join(t.TempDir(), "blob")
	randomTestFile(t, path, 1024)
	loose := gitOutput(t, from, "hash-object", "-w", path)
	randomTestFile(t, path, 1024)
	packed := gitOutput(t, from, "hash-object", "-w", path)
	pack := exec.Command("git", "-C", from, "pack-objects", "-q", "objects/pack/pack")
	pack.Stdin = strings.NewReader(packed + "\n")
	if out, err := pack.CombinedOutput(); err != nil {
		t.Fatalf("pack-objects: %v\n%s", err, out)
	}
	gitOutput(t, from, "prune-packed")
	if fileExists(filepath.Join(from, "objects", packed[:2], packed[2:])) {
		t.Fatalf("%s is still loose", packed)
	}
	if err := migrateObjects(filepath.Join(from, "objects"), filepath.Join(to, "objects")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{loose, packed} {
		gitOutput(t, to, "cat-file", "-e", id)
	}
}

func TestCapturePreflightRefusesWhatTheDiskCannotStage(t *testing.T) {
	e, checkout, _ := linkSession(t, "ws-disk", "run-disk")
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	// Sparse: it takes no disk, but git add would write all of it.
	path := filepath.Join(checkout, "new.bin")
	if err = os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(path, int64(free)+(1<<30)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err = e.stage(ctx, "run-disk", checkout)
	if !errors.Is(err, ErrEvidenceStorageLimit) || !strings.Contains(err.Error(), "insufficient free disk") {
		t.Fatalf("capture of more than the free disk = %v, want the free-disk refusal", err)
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

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
