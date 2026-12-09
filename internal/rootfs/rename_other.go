//go:build !linux

package rootfs

import (
	"errors"
	"os"
)

// RenameNoReplace needs Linux's renameat2. Other development platforms get
// an error rather than a symlink-racy path-based rename.
func RenameNoReplace(*os.Root, string, *os.Root, string) error {
	return errors.New("rootfs: a no-replace rename between pinned directories requires Linux")
}
