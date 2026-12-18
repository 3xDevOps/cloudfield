package helper

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// A slot's root directories (engineering/vm-guest.md#one-helper) are where
// a process it runs as root, such as an agent keeper, listens: the slot's
// user can neither enter nor replace one, and PID 1 dials a socket in one
// by the directory it keeps for the slot.
const maxRootPrivate = 4

// rootPrivate is the slot's own directory for the i-th of its record's
// RootPrivate.
func (s *slot) rootPrivate(i int) string {
	return filepath.Join(slotRecordsDir, s.rec.Run+".root", strconv.Itoa(i))
}

// recordRoot checks the root directories a start request names against the
// rest of rec and adds them. Each lies beneath /run, where nothing of the
// VM is the slot's to write, and overlaps no other directory the slot gets
// one of its own over.
func (t *slots) recordRoot(rec *slotRecord, req *guestpb.StartHelperRequest) error {
	taken := slices.Concat(rec.Private, rec.Overlay, t.socketDirs(*rec), []string{"/tmp", "/dev/shm"})
	for _, m := range t.checkouts {
		taken = append(taken, m.Target)
	}
	for _, dir := range req.GetRootPrivate() {
		switch {
		case !viewPath(dir) || !strings.HasPrefix(dir, "/run/") || len(rec.RootPrivate) == maxRootPrivate:
			return fmt.Errorf("%w: root directory %q", errInvalid, dir)
		case slices.ContainsFunc(taken, overlaps(dir)) || slices.ContainsFunc(rec.RootPrivate, overlaps(dir)):
			return fmt.Errorf("%w: root directory %q holds or lies in another directory of the helper", errInvalid, dir)
		}
		rec.RootPrivate = append(rec.RootPrivate, dir)
	}
	return nil
}

// overlaps reports whether a directory is dir, holds it or lies in it.
func overlaps(dir string) func(string) bool {
	return func(o string) bool { return beneath(dir, o) || beneath(o, dir) }
}

// checkRoot refuses a root directory whose parent the VM lacks, or that the
// VM has as anything but a directory.
func checkRoot(rec slotRecord) error {
	for _, dir := range rec.RootPrivate {
		if info, err := os.Lstat(filepath.Dir(dir)); err != nil || !info.IsDir() {
			return fmt.Errorf("%w: root directory %q: the VM has no directory %s", errInvalid, dir, filepath.Dir(dir))
		}
		if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
			return fmt.Errorf("%w: root directory %q: the VM has it as %v", errInvalid, dir, info.Mode().Type())
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// placeRoot makes the slot's root directories, root's with mode 0700, and
// each the VM lacks with the same owner and mode: a slot's process would
// make it 0755, and an agent keeper of the session refuses a socket root
// others can enter.
func (s *slot) placeRoot() error {
	for i, dir := range s.rec.RootPrivate {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("root directory %s: %w", dir, err)
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("root directory %s: the VM has no such directory", dir)
		}
		own := s.rootPrivate(i)
		for _, path := range []string{filepath.Dir(own), own} {
			err := os.MkdirAll(path, 0o700)
			if err == nil {
				err = os.Chown(path, 0, 0)
			}
			if err == nil {
				err = os.Chmod(path, 0o700)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// connectHelper dials the socket at path as the slot ref names sees it.
// The path lies inside one of the slot's root directories; PID 1 resolves
// the rest beneath the directory it keeps for the slot, following no link,
// and enters none of the slot's mount namespaces, so nothing a process of
// the slot mounts in its own changes what is dialled.
func (t *slots) connectHelper(ref *guestpb.HelperRef, id, path string) error {
	s, err := t.held(ref)
	if err != nil {
		if errors.Is(err, errUnknown) {
			// NOT_FOUND from Connect is a socket nobody listens on.
			err = fmt.Errorf("%w: %v", errStale, err)
		}
		return err
	}
	s.op.RLock()
	defer s.op.RUnlock()
	if s.gone || s.state == slotRemoving {
		return fmt.Errorf("%w: helper %s was removed", errStale, s.rec.Run)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return fmt.Errorf("%w: socket path %q", errInvalid, path)
	}
	i := slices.IndexFunc(s.rec.RootPrivate, func(dir string) bool { return path != dir && beneath(path, dir) })
	if i < 0 {
		return fmt.Errorf("%w: %q is in no root directory of helper %s", errInvalid, path, s.rec.Run)
	}
	fd, err := openBeneath(t.system.root(s, i), strings.TrimPrefix(path, s.rec.RootPrivate[i]+"/"))
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return t.procs.connect(id, path, "/proc/self/fd/"+strconv.Itoa(fd))
}

// openBeneath opens rel beneath dir as a path only, refusing a link in any
// component and anything that would leave dir.
func openBeneath(dir, rel string) (int, error) {
	dirFD, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = unix.Close(dirFD) }()
	fd, err := unix.Openat2(dirFD, rel, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV,
	})
	switch {
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV):
		return -1, fmt.Errorf("%w: %s holds a link or leaves its directory: %w", errInvalid, rel, err)
	case err != nil:
		return -1, fmt.Errorf("open %s: %w", rel, err)
	}
	return fd, nil
}
