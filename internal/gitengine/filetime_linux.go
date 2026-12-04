package gitengine

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// setFileTime sets the access and modification times of the open file f to
// the nanosecond.
func setFileTime(f *os.File, t time.Time) error {
	ts := unix.NsecToTimespec(t.UnixNano())
	if err := unix.UtimesNanoAt(int(f.Fd()), "", []unix.Timespec{ts, ts}, unix.AT_EMPTY_PATH); err != nil {
		return &os.PathError{Op: "utimensat", Path: f.Name(), Err: err}
	}
	return nil
}
