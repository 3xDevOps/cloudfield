package memberhome

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Not parallel: it sets the package's file system type seam.
func TestHomeLockTargetRefusesFileSystemsThatRepeatInodes(t *testing.T) {
	manager, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	home, err := manager.Path("member-a")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, "db"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	statfs := fileSystemType
	t.Cleanup(func() { fileSystemType = statfs })
	for _, c := range []struct {
		kind int64
		want string
	}{
		{unix.XFS_SUPER_MAGIC, ""},
		{unix.BTRFS_SUPER_MAGIC, "db is on Btrfs: locks cannot be told apart on this file system"},
		{unix.OVERLAYFS_SUPER_MAGIC, "db is on overlayfs: locks cannot be told apart on this file system"},
	} {
		fileSystemType = func(*os.File) (int64, error) { return c.kind, nil }
		f, err := manager.HomeLockTarget("member-a", "db")
		if c.want == "" {
			if err != nil {
				t.Fatalf("HomeLockTarget on file system %#x = %v, want the file", c.kind, err)
			}
			_ = f.Close()
			continue
		}
		var refused *HomeError
		if f != nil || !errors.As(err, &refused) || !errors.Is(err, ErrConfigDenied) || refused.Reason != c.want || strings.Contains(err.Error(), home) {
			t.Fatalf("HomeLockTarget on file system %#x = %v, %v; want refused with %q and no host path", c.kind, f, err, c.want)
		}
	}
}
