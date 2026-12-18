//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package carry

import (
	"io/fs"
	"syscall"
)

const openNoFollow = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func hasOtherNames(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
