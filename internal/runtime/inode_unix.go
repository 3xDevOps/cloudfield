//go:build unix

package runtime

import (
	"io/fs"
	"syscall"
)

func fileInode(info fs.FileInfo) (uint64, error) {
	return info.Sys().(*syscall.Stat_t).Ino, nil
}

func fileOwner(info fs.FileInfo) (uid, gid int, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}
