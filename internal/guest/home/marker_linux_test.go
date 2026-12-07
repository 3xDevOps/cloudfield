package home

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// markedVM is lockVM over dir keeping its marker at path, written at once.
func markedVM(t *testing.T) (s *server, dir, path string) {
	t.Helper()
	dir, _ = lockDir(t)
	s = lockVM(t, dir)
	s.markerGap = 0
	path = filepath.Join(dir, "home-locks")
	s.mark(path)
	return s, dir, path
}

func expectMarker(t *testing.T, path, after, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("after %s the marker reads %q, want %q", after, data, want)
	}
}

func TestTheMarkerSaysWhetherTheVMHoldsALock(t *testing.T) {
	s, _, path := markedVM(t)
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode != unix.S_IFREG|0o600 || int(st.Uid) != os.Geteuid() {
		t.Fatalf("the marker has mode %o and owner %d; want a regular file of mode 600 of the service's own user %d", st.Mode, st.Uid, os.Geteuid())
	}
	expectMarker(t, path, "the start", "0")
	a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	b := openToLock(t, s, 2, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, a.span(1, unix.F_WRLCK, 0, 9)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "a range lock", "1")
	var held unix.Stat_t
	if err := unix.Lstat(path, &held); err != nil {
		t.Fatal(err)
	}
	if held.Ino == st.Ino {
		t.Fatalf("the marker kept inode %d from none to held; want it replaced by a rename, not written in place", st.Ino)
	}
	if errno := lock(t, s, a.span(2, unix.F_WRLCK, 20, 29)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lock(t, s, a.span(1, unix.F_UNLCK, 0, 9)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "one of two range locks dropped", "1")
	if errno := lock(t, s, b.flock(unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lock(t, s, a.span(2, unix.F_UNLCK, 20, 29)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "the last range lock dropped with a flock held", "1")
	release(t, s, b)
	expectMarker(t, path, "the flock's handle released", "0")
	if errno := lock(t, s, a.flock(unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lock(t, s, a.flock(unix.F_UNLCK)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "a flock taken and dropped", "0")
	if errno := lock(t, s, a.span(1, unix.F_RDLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	expectMarker(t, path, "an open that gave the lock's handle id another file", "0")
}

// A guest silent for the lease loses its locks, and the marker says so.
func TestTheMarkerFollowsALapseOfTheLease(t *testing.T) {
	s, _, path := markedVM(t)
	a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, a.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "a lock", "1")
	leaseTicks(s, lapseTicks)
	expectMarker(t, path, "the lapse", "0")
}

// A service that died holding a lock leaves its marker; the next one starts
// it at none, and a service that ends removes it.
func TestAStartingServiceMarksNoLockAndAnEndingOneRemovesTheMarker(t *testing.T) {
	s, dir, path := markedVM(t)
	a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, a.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "a lock", "1")
	next := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1})
	next.mark(path)
	expectMarker(t, path, "a new service started", "0")
	next.close()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("after the service ended its marker = %v, want it gone", err)
	}
}

// A failed write of the marker is logged once and tried again at each tick
// of the lease until one succeeds.
func TestAFailedMarkerWriteIsRetriedEachTick(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s, _, path := markedVM(t)
	blocker := path + ".next"
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, a.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "a lock whose write failed", "0")
	leaseTicks(s, 2)
	expectMarker(t, path, "two ticks with the write failing", "0")
	if n := strings.Count(logs.String(), "home: write whether the VM holds a lock"); n != 1 {
		t.Fatalf("three failed writes were logged %d times, want once:\n%s", n, logs.String())
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if errno := lock(t, s, a.flock(unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "a lock call while the write is failing", "0")
	leaseTicks(s, 1)
	expectMarker(t, path, "a tick once the write can succeed", "1")
}

// That the VM holds a lock is written at once; that it holds none only
// markerGap after the last write, so the marker is written at most twice
// per markerGap.
func TestTheMarkerSaysNoneOnlyAGapAfterItsLastWrite(t *testing.T) {
	s, _, path := markedVM(t)
	const gap = 2 * time.Second
	s.mu.Lock()
	s.markerGap = gap
	s.mu.Unlock()
	a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	inode := func() uint64 {
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			t.Fatal(err)
		}
		return st.Ino
	}
	if errno := lock(t, s, a.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	written := inode()
	for range 100 {
		if errno := lock(t, s, a.whole(1, unix.F_UNLCK)); errno != 0 {
			t.Fatal(errno)
		}
		if errno := lock(t, s, a.whole(1, unix.F_WRLCK)); errno != 0 {
			t.Fatal(errno)
		}
	}
	if errno := lock(t, s, a.whole(1, unix.F_UNLCK)); errno != 0 {
		t.Fatal(errno)
	}
	expectMarker(t, path, "100 unlocks and locks within the gap", "1")
	if inode() != written {
		t.Fatal("the marker was written again within the gap")
	}
	deadline := time.Now().Add(gap + 5*time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil && string(data) == "0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the marker still reads %q a gap after the last unlock (%v)", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
