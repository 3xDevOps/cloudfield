package home

import (
	"errors"
	"path"
	"strings"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// noOpenat2 is set once the kernel answered that it has no openat2, which
// is also what a unit with RestrictSUIDSGID, and so DynamicUser, is
// answered.
var noOpenat2 atomic.Bool

// openBeneath opens rel, a clean relative path, beneath the directory root
// as O_PATH with flags. It follows no symlink where noSymlinks is set, and
// none that leads out of root.
func openBeneath(root int, rel string, flags int, noSymlinks bool) (int, error) {
	if !noOpenat2.Load() {
		resolve := uint64(unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS)
		if noSymlinks {
			resolve |= unix.RESOLVE_NO_SYMLINKS
		}
		fd, err := unix.Openat2(root, rel, &unix.OpenHow{Flags: uint64(unix.O_PATH | unix.O_CLOEXEC | flags), Resolve: resolve})
		if !errors.Is(err, unix.ENOSYS) {
			return fd, err
		}
		noOpenat2.Store(true)
	}
	return walkBeneath(root, rel, flags, noSymlinks)
}

// maxLinks is how many symlinks one path may follow, as in the kernel.
const maxLinks = 40

// walkBeneath is openBeneath without openat2. It opens one name at a time in
// a directory it holds open and never follows a symlink by the kernel: the
// target is walked like the rest. ".." goes back to the directory held
// before, so nothing above root is ever opened.
func walkBeneath(root int, rel string, flags int, noSymlinks bool) (int, error) {
	var held []int
	defer func() {
		for _, fd := range held {
			_ = unix.Close(fd)
		}
	}()
	at := func() int {
		if len(held) == 0 {
			return root
		}
		return held[len(held)-1]
	}
	names, links := strings.Split(rel, "/"), 0
	for len(names) > 0 {
		name := names[0]
		names = names[1:]
		last := len(names) == 0
		switch name {
		case "", ".":
			if last {
				return unix.Openat(at(), ".", unix.O_PATH|unix.O_CLOEXEC|flags, 0)
			}
			continue
		case "..":
			if len(held) == 0 {
				return -1, unix.EXDEV
			}
			_ = unix.Close(held[len(held)-1])
			held = held[:len(held)-1]
			if last {
				return unix.Openat(at(), ".", unix.O_PATH|unix.O_CLOEXEC|flags, 0)
			}
			continue
		}
		fd, err := unix.Openat(at(), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return -1, err
		}
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil {
			_ = unix.Close(fd)
			return -1, err
		}
		switch kind := st.Mode & unix.S_IFMT; {
		case kind == unix.S_IFLNK:
			target, linkErr := readLink(fd)
			_ = unix.Close(fd)
			links++
			switch {
			case noSymlinks || links > maxLinks:
				return -1, unix.ELOOP
			case linkErr != nil:
				return -1, linkErr
			case path.IsAbs(target):
				return -1, unix.EXDEV
			}
			names = append(strings.Split(target, "/"), names...)
		case kind != unix.S_IFDIR && (!last || flags&unix.O_DIRECTORY != 0):
			_ = unix.Close(fd)
			return -1, unix.ENOTDIR
		case last:
			return fd, nil
		default:
			held = append(held, fd)
		}
	}
	return -1, unix.ENOENT
}

// readLink is the target of the symlink fd is open on.
func readLink(fd int) (string, error) {
	buf := make([]byte, unix.PathMax)
	n, err := unix.Readlinkat(fd, "", buf)
	switch {
	case err != nil:
		return "", err
	case n == len(buf):
		return "", unix.ENAMETOOLONG
	}
	return string(buf[:n]), nil
}
