//go:build linux

package memberhome

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// bornBefore reports whether name in dir, not followed if a symlink, was
// made before t by its birth time, which no process can set. A file system
// that keeps no birth time answers true, so that what cannot be shown to be
// newer is kept. A name that is gone answers true too.
func bornBefore(dir *os.Root, name string, t time.Time) (bool, error) {
	d, err := dir.Open(".")
	if err != nil {
		return false, err
	}
	defer func() { _ = d.Close() }()
	var st unix.Statx_t
	err = unix.Statx(int(d.Fd()), name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &st)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return st.Mask&unix.STATX_BTIME == 0 || time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)).Before(t), nil
}
