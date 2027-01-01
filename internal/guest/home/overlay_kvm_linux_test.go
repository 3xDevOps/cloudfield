//go:build kvm

package home

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// An Isolated session serves the member home read-only and lays a writable
// overlay, backed by the VM disk, over it, as the helper's overlay does
// (same mount options, no redirect_dir). A rename of a directory that holds a
// login must leave the real home untouched, so the pin the login share keeps
// on the host is never moved. Overlayfs without redirect_dir either copies the
// directory up or rejects the rename with EXDEV depending on the kernel; both
// keep the real home intact, so the test accepts either outcome. It needs root
// for the FUSE and overlay mounts, so it runs in make test-kvm.
func TestKVMIsolatedHomeDirectoryCopiesUp(t *testing.T) {
	dir := t.TempDir()
	home, mnt, socket := filepath.Join(dir, "home"), filepath.Join(dir, "mnt"), filepath.Join(dir, "home.sock")
	upper, work, merged := filepath.Join(dir, "disk/upper"), filepath.Join(dir, "disk/work"), filepath.Join(dir, "merged")
	for _, d := range []string{filepath.Join(home, "dir"), mnt, upper, work, merged} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "dir/login.json"), []byte("token-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		_ = Serve(l, Config{Shares: []Share{{Source: home, ReadOnly: true}, {Source: home, Subpath: "dir/login.json"}}}, Reserve{MinFree: -1}, "")
	}()
	if err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })

	options := "lowerdir=" + filepath.Join(mnt, "0") + ",upperdir=" + upper + ",workdir=" + work
	if err = unix.Mount("overlay", merged, "overlay", unix.MS_NOSUID|unix.MS_NODEV, options); err != nil {
		t.Fatalf("mount the isolated overlay: %v", err)
	}
	t.Cleanup(func() { _ = unix.Unmount(merged, unix.MNT_DETACH) })

	// Without redirect_dir, overlayfs may copy the directory up or reject the
	// rename with EXDEV; the security invariant below holds either way.
	renameErr := os.Rename(filepath.Join(merged, "dir"), filepath.Join(merged, "dir-old"))
	if renameErr != nil && !errors.Is(renameErr, unix.EXDEV) {
		t.Fatalf("rename a directory in the overlaid home: %v", renameErr)
	}

	// The invariant: the real lower home and its login file are untouched.
	if data, err := os.ReadFile(filepath.Join(home, "dir/login.json")); err != nil || string(data) != "token-1" {
		t.Errorf("the real home was changed through an isolated session: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(home, "dir-old")); !os.IsNotExist(err) {
		t.Errorf("the rename reached the real home: %v", err)
	}

	// When the rename copies up instead of failing with EXDEV, the copy must
	// carry the login through the overlay, not the real home.
	if renameErr == nil {
		if data, err := os.ReadFile(filepath.Join(merged, "dir-old/login.json")); err != nil || string(data) != "token-1" {
			t.Errorf("the overlay did not copy the directory up: %q, %v", data, err)
		}
	}
}
