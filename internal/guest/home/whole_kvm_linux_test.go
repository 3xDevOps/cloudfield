//go:build kvm

package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

var (
	oldLogin = `{"version":1}`
	newLogin = `{"version":2,"pad":"` + strings.Repeat("x", 6000) + `"}`
)

// replaceable serves and mounts a share holding oldLogin, and returns the
// file's path through the mount and a function that replaces it on the host
// by rename with newLogin, as another session does.
func replaceable(t *testing.T) (string, func()) {
	dir := t.TempDir()
	share, mnt, socket := filepath.Join(dir, "home"), filepath.Join(dir, "mnt"), filepath.Join(dir, "home.sock")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() { _ = Serve(l, Config{Shares: []Share{{Source: share}}}, Reserve{MinFree: -1}) }()
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
	err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	})
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(share, "auth.json")
	if err = os.WriteFile(host, []byte(oldLogin), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(mnt, "0", "auth.json"), func() {
		if err := os.WriteFile(host+".tmp", []byte(newLogin), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Rename(host+".tmp", host); err != nil {
			t.Error(err)
		}
	}
}

func open(t *testing.T, p string) int {
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return fd
}

// readSized reads fd as Node's readFileSync does: as many bytes as fstat
// gives.
func readSized(t *testing.T, fd int) string {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, st.Size)
	n, err := unix.Pread(fd, data, 0)
	if err != nil {
		t.Fatal(err)
	}
	return string(data[:n])
}

// A program closes a file and, after another session replaced it by rename,
// opens it again through the same node: it reads the new file whole. The
// open and close run on one thread and fstat on another, as a goroutine
// moves between threads. The old file's handle stays open through a dup,
// which is what the guest sees while the kernel has yet to send a closed
// file's RELEASE. The second open goes through /proc/self/fd, so it reaches
// the old node whatever the name's cache holds. It needs no VM, only root
// for the FUSE mount.
func TestKVMReaderAfterItsOwnCloseGetsTheNewFileWhole(t *testing.T) {
	p, replace := replaceable(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	opened, err := unix.Open(p, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := unix.Dup(opened)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(kept) })

	again := make(chan int)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := unix.Close(opened); err != nil {
			t.Error(err)
		}
		replace()
		fd, err := unix.Open("/proc/self/fd/"+strconv.Itoa(kept), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Error(err)
		}
		again <- fd
	}()
	fd := <-again
	if fd < 0 {
		t.FailNow()
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if got := readSized(t, fd); got != newLogin {
		t.Fatalf("the new file read as %d bytes: %.40q, want %d bytes", len(got), got, len(newLogin))
	}
}

// A process that holds the old file open on one descriptor, and opens the
// new file on another after closing a third, gets the old file's size on the
// holding descriptor, as on main: with two files open the guest cannot tell
// which one fstat is for, so it does not guess.
func TestKVMHolderInTheReadersProcessKeepsItsSize(t *testing.T) {
	p, replace := replaceable(t)
	opened, err := unix.Open(p, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := unix.Dup(opened)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(kept) })
	if err = unix.Close(opened); err != nil {
		t.Fatal(err)
	}
	holder := open(t, p)
	replace()
	open(t, "/proc/self/fd/"+strconv.Itoa(kept))
	var st unix.Stat_t
	if err = unix.Fstat(holder, &st); err != nil {
		t.Fatal(err)
	}
	if st.Size != int64(len(oldLogin)) {
		t.Fatalf("fstat gave the holder %d bytes, want its file's %d", st.Size, len(oldLogin))
	}
}
