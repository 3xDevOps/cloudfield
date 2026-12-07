//go:build linux

package memberhome

import (
	"os"

	"golang.org/x/sys/unix"
)

var fileSystemType = func(f *os.File) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &st); err != nil {
		return 0, err
	}
	return st.Type, nil
}

// repeatsInodes names the file system f is on when a device and inode
// number, which is all /proc/locks says of a lock's file, can name another
// file on it too: Btrfs subvolumes share one device and a snapshot keeps
// its original's inode numbers, and an overlay without xino can show files
// of different layers under one device and inode number.
func repeatsInodes(f *os.File) (string, error) {
	kind, err := fileSystemType(f)
	switch {
	case err != nil:
		return "", err
	case kind == unix.BTRFS_SUPER_MAGIC:
		return "Btrfs", nil
	case kind == unix.OVERLAYFS_SUPER_MAGIC:
		return "overlayfs", nil
	}
	return "", nil
}
