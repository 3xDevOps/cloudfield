//go:build linux

package rootfs

import (
	"os"

	"golang.org/x/sys/unix"
)

// RenameNoReplace moves name in source to destination in target, unless
// destination exists there. Only the leaves move between pinned parents, so
// no path component is resolved again.
func RenameNoReplace(source *os.Root, name string, target *os.Root, destination string) error {
	from, err := source.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	to, err := target.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = to.Close() }()
	return unix.Renameat2(int(from.Fd()), name, int(to.Fd()), destination, unix.RENAME_NOREPLACE)
}
