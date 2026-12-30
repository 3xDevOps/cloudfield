//go:build kvm

package workersample

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

func TestKVMWorkerDiskTotals(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	root := t.TempDir()
	data := filepath.Join(root, "data")
	teams := filepath.Join(data, "teams")
	a := filepath.Join(teams, teamA.String())
	b := filepath.Join(teams, teamB.String())
	other := filepath.Join(root, "other")
	storeFile(t, filepath.Join(a, "disk"), 4096)
	storeFile(t, filepath.Join(b, "disk"), 8192)
	storeFile(t, filepath.Join(other, "disk"), 16384)

	// Retire the thread with its private mount namespace when the test ends.
	runtime.LockOSThread()
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("", "/", "", unix.MS_PRIVATE|unix.MS_REC, ""); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ source, target string }{
		{data, data},
		{a, filepath.Join(data, "view")},
		{other, filepath.Join(b, "view")},
	} {
		if err := os.MkdirAll(m.target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mount(m.source, m.target, "", unix.MS_BIND, ""); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := unix.Unmount(m.target, unix.MNT_DETACH); err != nil {
				t.Error(err)
			}
		}()
	}
	base, err := fileSystemRoot(teams, unix.Statx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = base.Close() }()
	if base.Name() != data {
		t.Fatalf("measurement root = %s, want %s", base.Name(), data)
	}
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err := unix.InotifyAddWatch(fd, other, unix.IN_OPEN); err != nil {
		t.Fatal(err)
	}
	want := blocksOf(t, data, teams)
	sizes := map[teamkey.Key]uint64{
		teamA: blocksOf(t, filepath.Join(a, "disk")),
		teamB: blocksOf(t, filepath.Join(b, "disk")),
	}
	read := DiskOf(data)
	for range 2 {
		files := &disk.FileSet{}
		got, err := reserveDisk(t.Context(), data, teams, []teamkey.Key{teamA, teamB}, files)
		if err != nil || got != want {
			t.Fatalf("reserve = %d, %v, want %d", got, err, want)
		}
		for key, size := range sizes {
			if n, err := read(t.Context(), key, files); err != nil || n != size {
				t.Fatalf("team %s = %d, %v, want %d", key, n, err, size)
			}
		}
	}
	var events [4096]byte
	if n, err := unix.Read(fd, events[:]); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("read %d bytes, %v, want no opens", n, err)
	}
	if _, err := os.ReadDir(filepath.Join(b, "view")); err != nil {
		t.Fatal(err)
	}
	if n, err := unix.Read(fd, events[:]); err != nil || n <= 0 {
		t.Fatalf("control read %d bytes, %v, want an open", n, err)
	}
}
