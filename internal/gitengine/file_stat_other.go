//go:build !linux

package gitengine

import (
	"errors"
	"io/fs"
)

// statOf is the part of info that changes when a file's content may have.
// Without a change time and inode, every tracked file reads as changed
// since its index entry.
func statOf(info fs.FileInfo) fileStat {
	return fileStat{mtime: info.ModTime().UnixNano(), size: uint64(info.Size())}
}

// linkCount is how many names info's file has; 0 when the system does not
// say.
func linkCount(fs.FileInfo) uint64 { return 0 }

func copyKey(fs.FileInfo) (string, error) { return "", errors.ErrUnsupported }
