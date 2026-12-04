//go:build !linux

package gitengine

import "io/fs"

// statOf is the part of info that changes when a file's content may have.
// Without a change time and inode, every tracked file reads as changed
// since its index entry.
func statOf(info fs.FileInfo) fileStat {
	return fileStat{mtime: info.ModTime().UnixNano(), size: uint64(info.Size())}
}
