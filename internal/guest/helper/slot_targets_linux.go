package helper

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

type slotTarget struct {
	dev, ino uint64
	users    map[*slot]bool
}

// A target under a bind or mask belongs to that mount. Only the outer
// targets must exist in the VM before the process makes it read-only.
func (t *slots) placeTargets(s *slot, run string, view slotView) error {
	sockets := t.socketDirs(s.rec)
	for i, b := range view.Binds {
		if slices.ContainsFunc(view.Binds[:i], func(o viewBind) bool { return strings.HasPrefix(b.Target, o.Target+"/") }) ||
			slices.ContainsFunc(view.Masks, func(mask string) bool { return strings.HasPrefix(b.Target, mask+"/") }) {
			continue
		}
		path := b.Target
		var mode uint32
		switch {
		case slices.Contains(s.rec.RootPrivate, path):
			mode = 0o700
		case slices.Contains(sockets, path):
			mode = 0o755
		default:
			// A private directory can name a target another slot made
			// through an alias such as /var/run.
			path = resolved(path)
		}
		if strings.HasPrefix(path, run+"/") {
			err := t.takeTarget(s, run, path, mode)
			if err == nil {
				continue
			}
			// The session directory may itself be a mount.
			if !errors.Is(err, unix.EXDEV) {
				return err
			}
		}
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("helper mount target %s: %w", b.Target, err)
		}
	}
	return nil
}

// takeTarget walks path on run's mount. A zero mode requires an existing
// directory. A repeat holds a directory only once, even after a partial walk.
func (t *slots) takeTarget(s *slot, run, path string, mode uint32) error {
	fd, err := unix.Open(run, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", run, err)
	}
	defer func() { _ = unix.Close(fd) }()
	t.mu.Lock()
	defer t.mu.Unlock()
	dir := run
	for _, name := range strings.Split(strings.TrimPrefix(path, run+"/"), "/") {
		dir = filepath.Join(dir, name)
		target := t.targets[dir]
		if mode != 0 {
			err = unix.Mkdirat(fd, name, mode)
			switch {
			case err == nil:
				var st unix.Stat_t
				if err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
					return fmt.Errorf("stat helper mount target %s: %w", dir, err)
				}
				if t.targets == nil {
					t.targets = make(map[string]*slotTarget)
				}
				if target == nil {
					target = &slotTarget{users: make(map[*slot]bool)}
					t.targets[dir] = target
				}
				target.dev, target.ino = st.Dev, st.Ino
			case !errors.Is(err, unix.EEXIST):
				return fmt.Errorf("make helper mount target %s: %w", dir, err)
			}
		}
		if target != nil {
			target.users[s] = true
		}
		next, openErr := openOnMount(fd, name, unix.O_DIRECTORY)
		if notADirectory(openErr) {
			return fmt.Errorf("%w: helper mount target %s is a link or no directory", errInvalid, dir)
		}
		if openErr != nil {
			return fmt.Errorf("open helper mount target %s: %w", dir, openErr)
		}
		_ = unix.Close(fd)
		fd = next
	}
	return nil
}

func (t *slots) releaseTargets(s *slot, run string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Reverse path order puts every child before its parent.
	paths := slices.Sorted(maps.Keys(t.targets))
	for _, path := range slices.Backward(paths) {
		target := t.targets[path]
		if !target.users[s] {
			continue
		}
		if len(target.users) > 1 {
			delete(target.users, s)
			continue
		}
		rel := strings.TrimPrefix(path, run+"/")
		fd, err := openBeneath(run, filepath.Dir(rel))
		if notADirectory(err) || errors.Is(err, unix.EXDEV) {
			// A parent has been replaced.
			err = nil
		} else if err == nil {
			name := filepath.Base(rel)
			var st unix.Stat_t
			err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
			if err == nil && st.Dev == target.dev && st.Ino == target.ino {
				err = unix.Unlinkat(fd, name, unix.AT_REMOVEDIR)
			}
			_ = unix.Close(fd)
		}
		if err != nil && !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ENOTEMPTY) {
			return fmt.Errorf("remove helper mount target %s: %w", path, err)
		}
		delete(t.targets, path)
	}
	return nil
}
