package acphost

import (
	"os"

	"golang.org/x/sys/unix"
)

// publishNew renames staged to path unless path exists, which fails with
// fs.ErrExist and leaves staged where it was.
func publishNew(staged, path string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "renameat2", Old: staged, New: path, Err: err}
	}
	return nil
}
