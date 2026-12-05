package gitengine

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// linkOpenFile hard-links the open file f to dst through its descriptor, so
// no name the file had is looked up again.
func linkOpenFile(f *os.File, dst string) error {
	err := unix.Linkat(unix.AT_FDCWD, "/proc/self/fd/"+strconv.Itoa(int(f.Fd())), unix.AT_FDCWD, dst, unix.AT_SYMLINK_FOLLOW)
	if err == nil {
		return nil
	}
	var st unix.Stat_t
	if errors.Is(err, unix.ENOENT) && unix.Fstat(int(f.Fd()), &st) == nil && st.Nlink == 0 {
		return errDeletedFile
	}
	return &os.LinkError{Op: "linkat", Old: f.Name(), New: dst, Err: err}
}
