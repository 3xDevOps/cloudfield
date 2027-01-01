//go:build kvm

package home

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The mount's device descriptor is close-on-exec, so a spawned program does
// not inherit it. The child starts while nothing on the mount is open. It
// needs no VM, only root for the FUSE mount, so it runs in make test-kvm.
func TestKVMMountDeviceIsCloseOnExec(t *testing.T) {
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
	go func() { _ = Serve(l, Config{Shares: []Share{{Source: share}}}, Reserve{MinFree: -1}, "") }()
	err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })

	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	devices := 0
	for _, e := range entries {
		if link, _ := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); link != "/dev/fuse" {
			continue
		}
		devices++
		fd, _ := strconv.Atoi(e.Name())
		flags, getErr := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("the mount's device descriptor %d is not close-on-exec", fd)
		}
	}
	if devices == 0 {
		t.Fatal("this process has no descriptor on /dev/fuse after the mount")
	}

	out, err := combinedOutput(t, exec.Command("ls", "-l", "/proc/self/fd"))
	if err != nil {
		t.Fatalf("list a spawned program's descriptors: %v: %s", err, out)
	}
	if strings.Contains(string(out), "/dev/fuse") {
		t.Errorf("a spawned program inherits the mount's device descriptor:\n%s", out)
	}
}
