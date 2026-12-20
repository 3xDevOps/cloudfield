package credscan

import (
	"io/fs"
	"syscall"
)

// otherNames reports whether the file behind info has a second name.
func otherNames(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
