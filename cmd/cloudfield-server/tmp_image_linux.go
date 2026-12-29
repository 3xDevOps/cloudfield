package main

import (
	"errors"
	"io"
	"os"
	"strconv"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"golang.org/x/sys/unix"
)

// writeTmpImage runs only in the staged helper, as the session user.
func writeTmpImage(handle string, out io.Writer) error {
	name, err := scheduler.TmpImagePath(handle)
	if err != nil {
		return err
	}
	root, err := unix.Open("/tmp", unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(root) }()
	// Pin the inode without opening a device or waiting on a FIFO. Resolve
	// the entire relative path in one lookup, including any mount crossings.
	fd, err := unix.Openat2(root, name, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 {
		return errors.New("expected a regular image file without links")
	}
	if stat.Size <= 0 || stat.Size > domain.MaxImageBytes {
		return errors.New("image is empty or exceeds the 8 MiB limit")
	}
	f, err := os.Open("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, stat.Size+1)
	n, err := io.ReadFull(f, data)
	if err != io.ErrUnexpectedEOF || int64(n) != stat.Size {
		return errors.New("session image changed or unreadable")
	}
	if _, _, err = memberhome.ValidateImage(data[:n]); err != nil {
		return err
	}
	_, err = out.Write(data[:n])
	return err
}
