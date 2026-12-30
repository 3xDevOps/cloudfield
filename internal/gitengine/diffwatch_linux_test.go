package gitengine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func TestVMWatchRecoversAfterIgnoredFoldersFillTheWatchBudget(t *testing.T) {
	e, checkout := checkedCheckout(t)
	putFile(t, filepath.Join(checkout, ".gitignore"), "deps/\n")
	for i := range 16 {
		putFile(t, filepath.Join(checkout, "deps", fmt.Sprint(i), "library"), "ignored\n")
	}
	// Enough for the visible tree, not for deps, which sorts before dir.
	addDirectoryWatch = func(watcher *fsnotify.Watcher, path string) error {
		if len(watcher.WatchList()) >= 8 {
			return syscall.ENOSPC
		}
		return watcher.Add(path)
	}
	defer func() { addDirectoryWatch = (*fsnotify.Watcher).Add }()
	relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod, e.cfg.MinInterval, e.cfg.MaxInterval = 50*time.Millisecond, 100*time.Millisecond, time.Hour
	if err := e.WatchCheckout(t.Context(), readerWS, readerRun); err != nil {
		t.Fatal(err)
	}
	defer e.stopDiffWatch(readerRun, false)
	await := func(text string) {
		t.Helper()
		select {
		case p := <-relay.diffs:
			if got := runCheckoutGit(t, checkout+snapshotStoreSuffix, "show", p.Tree+":dir/inner.txt"); got != text {
				t.Fatalf("snapshot held %q, want %q", got, text)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no snapshot of %q before the next poll", text)
		}
	}
	await("inner")
	putFile(t, filepath.Join(checkout, "dir", "inner.txt"), "visible edit\n")
	await("visible edit")
}

func TestDiffWatchRemoveDuringInotifyError(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws1", "run1")
	dir := filepath.Join(checkout, "notes")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	backend, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	// Gate both handoffs so the loop receives the parent's rename first.
	// Reading the real error before the loop accepts it would free the lock.
	events, pending := backend.Events, backend.Errors
	backend.Events, backend.Errors = make(chan fsnotify.Event), make(chan error)
	newWatcher = func() (*fsnotify.Watcher, error) { return backend, nil }
	defer func() {
		newWatcher = fsnotify.NewWatcher
		// Close needs the same mutex as Remove on a failed assertion.
		var drain sync.WaitGroup
		drain.Go(func() {
			for range pending {
			}
		})
		_ = backend.Close()
		drain.Wait()
		close(backend.Errors)
	}()
	next := runDiffs(t, e)
	if err := e.StartDiffWatch(t.Context(), "ws1", "run1"); err != nil {
		t.Fatal(err)
	}

	// With the reader stopped at IN_MOVED_FROM, delete the moved inode.
	// IN_MOVE_SELF now gets EINVAL removing the already invalid watch.
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	var rename fsnotify.Event
	select {
	case rename = <-events:
		if rename.Name != dir || !rename.Has(fsnotify.Rename) {
			t.Fatalf("want rename of %s, got %v", dir, rename)
		}
	case <-time.After(time.Second):
		t.Fatal("no parent rename")
	}
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(time.Second); ; runtime.Gosched() {
		stack := buf[:runtime.Stack(buf, true)]
		if bytes.Contains(stack, []byte("fsnotify.(*shared).sendError(")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("inotify never held the watch lock sending an error\n%s", stack)
		}
	}

	select {
	case backend.Events <- rename:
	case <-time.After(time.Second):
		t.Fatal("diff watch did not accept the rename")
	}
	select {
	case backend.Errors <- syscall.EINVAL:
	case <-time.After(time.Second):
		t.Fatal("diff watch blocked removing the renamed directory while inotify held its lock sending EINVAL")
	}
	select {
	case err := <-pending:
		if !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("inotify error = %v, want EINVAL", err)
		}
	case <-time.After(time.Second):
		t.Fatal("inotify error missing")
	}
	select {
	case ev := <-events:
		if ev.Name != dir || !ev.Has(fsnotify.Rename) {
			t.Fatalf("want self rename, got %v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no self rename")
	}
	e.SnapshotNow(t.Context(), "run1")

	path := filepath.Join(checkout, "later.txt")
	if err := os.WriteFile(path, []byte("later edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if ev.Name != path {
			t.Fatalf("want change to %s, got %v", path, ev)
		}
		select {
		case backend.Events <- ev:
		case <-time.After(time.Second):
			t.Fatal("diff watch did not accept the later edit")
		}
	case <-time.After(time.Second):
		t.Fatal("no event for later edit")
	}
	e.SnapshotNow(t.Context(), "run1")
	if diff, ok := next(time.Second); !ok || !slices.Contains(treeFiles(t, e, "run1", diff.Tree), "later.txt") {
		t.Fatalf("later edit missing from snapshot: %+v", diff)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- e.Close() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("diff watch did not stop")
	}
}
