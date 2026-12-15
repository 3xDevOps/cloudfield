package scheduler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// errInstallUnlinkable is an install linkTree cannot link: one on another
// filesystem, or one reached through a symlink.
var errInstallUnlinkable = errors.New("the install cannot be linked")

// linkFunc is linkat(2).
type linkFunc func(oldDirFD int, oldName string, newDirFD int, newName string, flags int) error

func (s *Scheduler) link() linkFunc {
	if s.linkat != nil {
		return s.linkat
	}
	return unix.Linkat
}

// linkTree makes dst, which must not exist, hold each of rels of the home at
// homePath, home-relative, as the home holds it: directories made afresh
// with the home's owner and mode, regular files hard-linked and symlinks
// copied as symlinks. Sockets, FIFOs and devices are left out. Nothing is
// followed through a symlink, on the way to a path or within it; a symlink
// on the way, or a link across filesystems, is errInstallUnlinkable.
func linkTree(homePath, dst string, rels []string, link linkFunc) error {
	src, err := os.OpenFile(homePath, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open the home: %w", err)
	}
	defer func() { _ = src.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	for _, rel := range rels {
		if err := linkPath(src, out, strings.Split(rel, "/"), link); err != nil {
			return fmt.Errorf("~/%s: %w", rel, err)
		}
	}
	return nil
}

func linkPath(src, dst *os.File, parts []string, link linkFunc) error {
	var st unix.Stat_t
	err := unix.Fstatat(int(src.Fd()), parts[0], &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(parts) == 1 {
		return linkEntry(src, dst, parts[0], &st, link)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("%w: %s is not a directory", errInstallUnlinkable, parts[0])
	}
	from, to, err := openDirPair(src, dst, parts[0], &st)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close(); _ = to.Close() }()
	return linkPath(from, to, parts[1:], link)
}

func linkEntry(src, dst *os.File, name string, st *unix.Stat_t, link linkFunc) error {
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		err := link(int(src.Fd()), name, int(dst.Fd()), name, 0)
		if errors.Is(err, unix.EXDEV) {
			return fmt.Errorf("%w: %w", errInstallUnlinkable, err)
		}
		return err
	case unix.S_IFLNK:
		target, err := readlinkAt(src, name)
		if err != nil {
			return err
		}
		return unix.Symlinkat(target, int(dst.Fd()), name)
	case unix.S_IFDIR:
		from, to, err := openDirPair(src, dst, name, st)
		if err != nil {
			return err
		}
		defer func() { _ = from.Close(); _ = to.Close() }()
		names, err := from.Readdirnames(-1)
		if err != nil {
			return err
		}
		for _, n := range names {
			var sub unix.Stat_t
			if err := unix.Fstatat(int(from.Fd()), n, &sub, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				return err
			}
			if err := linkEntry(from, to, n, &sub, link); err != nil {
				return err
			}
		}
	}
	return nil
}

// openDirPair opens the directory name in src, without following a
// symlink, and makes and opens its counterpart in dst with its owner and
// mode.
func openDirPair(src, dst *os.File, name string, st *unix.Stat_t) (from, to *os.File, err error) {
	fd, err := unix.Openat(int(src.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	from = os.NewFile(uintptr(fd), name)
	if err = unix.Mkdirat(int(dst.Fd()), name, st.Mode&0o7777); err != nil && !errors.Is(err, unix.EEXIST) {
		_ = from.Close()
		return nil, nil, err
	}
	fd, err = unix.Openat(int(dst.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = from.Close()
		return nil, nil, err
	}
	to = os.NewFile(uintptr(fd), name)
	if err = unix.Fchown(fd, int(st.Uid), int(st.Gid)); err == nil {
		err = unix.Fchmod(fd, st.Mode&0o7777)
	}
	if err != nil {
		_ = from.Close()
		_ = to.Close()
		return nil, nil, err
	}
	return from, to, nil
}

func readlinkAt(dir *os.File, name string) (string, error) {
	for size := 256; ; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Readlinkat(int(dir.Fd()), name, buf)
		if err != nil {
			return "", err
		}
		if n < size {
			return string(buf[:n]), nil
		}
	}
}
