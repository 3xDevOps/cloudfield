package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestScratchHeldOldHandle(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	dir := t.TempDir()
	share, mnt, socket := filepath.Join(dir, "home"), filepath.Join(dir, "mnt"), filepath.Join(dir, "s")
	for _, d := range []string{share, mnt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(share, "a.json")
	if err := os.WriteFile(p, scratchVersion(0), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() { _ = Serve(l, Config{Shares: []Share{{Source: share}}}, Reserve{MinFree: -1}) }()
	if err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
	held, err := os.Open(filepath.Join(mnt, "0", "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := os.WriteFile(p+".new", scratchVersion(1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
	data, size, err := scratchRead(filepath.Join(mnt, "0", "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fstat %d read %d version %d", size, len(data), scratchOf(data))
	if scratchOf(data) != 1 {
		t.Errorf("torn or stale: began %q", data[:min(len(data), 30)])
	}
}
