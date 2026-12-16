package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// keepAssistantDir creates dir, or takes the one there, and keeps it to the
// server's user, whatever the data directory's own mode. A symlink, or a
// directory another user owns, is refused and left as it is.
func keepAssistantDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("server: create the Assistant's directory: %w", err)
	}
	// O_PATH needs no read access, so a directory left without it is still
	// repaired; chmod goes through the same pinned handle.
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("server: open the Assistant's directory %s, which must be a directory and not a symlink: %w", dir, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("server: read the Assistant's directory %s: %w", dir, err)
	}
	if uid := os.Geteuid(); int(st.Uid) != uid {
		return fmt.Errorf("server: the Assistant's directory %s is owned by uid %d, not the server's uid %d; remove it or give it to the server's user", dir, st.Uid, uid)
	}
	if err = os.Chmod(fmt.Sprintf("/proc/self/fd/%d", fd), 0o700); err != nil {
		return fmt.Errorf("server: keep the Assistant's directory to the server: %w", err)
	}
	return nil
}
