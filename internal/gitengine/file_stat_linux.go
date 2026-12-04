package gitengine

import (
	"io/fs"
	"syscall"
)

// statOf is the part of info that changes when a file's content may have:
// its size, modification and change times and inode.
func statOf(info fs.FileInfo) fileStat {
	stat := fileStat{mtime: info.ModTime().UnixNano(), size: uint64(info.Size())}
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		stat.ctime = sys.Ctim.Nano()
		stat.ino = sys.Ino
	}
	return stat
}
