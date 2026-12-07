package gitengine

import (
	"errors"
	"fmt"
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

// linkCount is how many names info's file has.
func linkCount(info fs.FileInfo) uint64 {
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(sys.Nlink) //nolint:unconvert // Nlink is narrower on some architectures.
	}
	return 0
}

// copyKey names the file info describes among the files a copies folder
// holds: its device, inode, size and modification time.
func copyKey(info fs.FileInfo) (string, error) {
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.ErrUnsupported
	}
	return fmt.Sprintf("%x-%x-%x-%x", sys.Dev, sys.Ino, info.Size(), info.ModTime().UnixNano()), nil
}
