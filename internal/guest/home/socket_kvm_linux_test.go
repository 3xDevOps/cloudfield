//go:build kvm

package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A socket bound over the host's socket in a read-only share, as the helper
// binds one it forwards, is reached by every connection after the host
// replaced its own, as a server restart does. It needs no VM, only root for
// the FUSE mount, so it runs in make test-kvm.
func TestKVMSocketOverAReadOnlyShareOutlivesTheHostsOne(t *testing.T) {
	dir := t.TempDir()
	share, mnt, socket := filepath.Join(dir, "share"), filepath.Join(dir, "mnt"), filepath.Join(dir, "home.sock")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	listen := func(path string) net.Listener {
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	l := listen(socket)
	go func() {
		_ = Serve(l, Config{Shares: []Share{{Source: share, ReadOnly: true}}}, Reserve{MinFree: -1}, "")
	}()
	host := listen(filepath.Join(share, "coord3.sock"))
	err := Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}, nil, []int{0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
	own, path := filepath.Join(dir, "own.sock"), filepath.Join(mnt, "0", "coord3.sock")
	listen(own)
	if err = unix.Mount(own, path, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(path, unix.MNT_DETACH) })

	for i := range 3 {
		if err = host.Close(); err != nil {
			t.Fatal(err)
		}
		host = listen(filepath.Join(share, "coord3.sock"))
		time.Sleep(cacheTTL + 200*time.Millisecond)
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("after the host replaced its socket %d times: %v", i+1, err)
		}
		_ = c.Close()
	}
}
