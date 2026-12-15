package credscan

import (
	"io/fs"
	"syscall"
)

// OtherNames reports whether the file behind info has a second name.
func OtherNames(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
