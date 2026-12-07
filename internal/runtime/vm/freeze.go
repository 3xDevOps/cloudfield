package vm

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func (r *Runtime) Freeze(id runtime.ID) (bool, error) {
	if v, ok := r.onHost(id); ok {
		return false, v.notHere("freeze")
	}
	key, ok := vmKey(id)
	if !ok {
		return false, errors.New("vm runtime: only a VM can be frozen")
	}
	return r.vms.freeze(key)
}

func (r *Runtime) Frozen() []runtime.ID { return r.vms.frozenVMs() }

func (r *Runtime) HoldsHomeLock(id runtime.ID) (bool, error) {
	key, ok := vmKey(id)
	if _, remote := r.onHost(id); remote || !ok {
		return false, nil
	}
	return r.vms.holdsHomeLock(key)
}

func (r *Runtime) Thaw(id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("thaw")
	}
	key, ok := vmKey(id)
	if !ok {
		return nil
	}
	return r.vms.thaw(key)
}

// freezeFile is the cgroup v2 freezer of key's unit. Writing it is all a
// freeze takes: no process starts and neither systemd, the monitor nor the
// guest has to answer, so it works on a host with no memory left. A frozen
// monitor runs no vCPU, so the guest touches no new memory.
func (e *engine) freezeFile(key string) string {
	return filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key), "cgroup.freeze")
}

// frozen is false for a VM whose unit does not run.
func (e *engine) frozen(key string) bool {
	data, err := os.ReadFile(e.freezeFile(key))
	return err == nil && strings.TrimSpace(string(data)) == "1"
}

// freeze reports whether it froze key's VM; one already frozen stays so. It
// never waits: a VM whose lock is held is in the middle of a start, stop,
// save or restore that needs its monitor to answer, and is refused, as is
// one that does not run, or that boots or commits for capture.
func (e *engine) freeze(key string) (bool, error) {
	if e.flag(e.captured, key) {
		return false, fmt.Errorf("vm runtime: freeze VM %s: it commits its session's work", key)
	}
	l := e.keyLock(key)
	select {
	case l <- struct{}{}:
	default:
		return false, fmt.Errorf("vm runtime: freeze VM %s: it is starting, stopping, saving or restoring", key)
	}
	defer func() { <-l }()
	if e.frozen(key) {
		return false, nil
	}
	if err := writeCgroup(e.freezeFile(key), "1"); err != nil {
		return false, fmt.Errorf("vm runtime: freeze VM %s: %w", key, err)
	}
	e.mu.Lock()
	e.frozenAt[key] = time.Now()
	e.mu.Unlock()
	return true, nil
}

// frozenVMs reads the units, so it also finds the VMs a server that has
// since stopped froze; those count as the longest frozen.
func (e *engine) frozenVMs() []runtime.ID {
	keys, err := e.keys()
	if err != nil {
		slog.Warn("vm runtime: list the frozen VMs", "error", err)
	}
	keys = slices.DeleteFunc(keys, func(key string) bool { return !e.frozen(key) })
	e.mu.Lock()
	slices.SortStableFunc(keys, func(a, b string) int { return e.frozenAt[a].Compare(e.frozenAt[b]) })
	e.mu.Unlock()
	ids := make([]runtime.ID, len(keys))
	for i, key := range keys {
		ids[i] = runtime.ID(idPrefix + key)
	}
	return ids
}

// holdsHomeLock reads the marker key's file service keeps, and then whether
// the VM is frozen: one that is not may have ended since, its monitor
// leaving the marker as it stood. A VM that serves no home, with no socket
// for it, holds none.
func (e *engine) holdsHomeLock(key string) (bool, error) {
	rec, err := e.load(key)
	var data string
	if err == nil {
		data, err = readMarker(e.dir(key), rec.UnitID)
	}
	switch {
	case !e.frozen(key):
		return false, nil
	case errors.Is(err, fs.ErrNotExist):
		if _, statErr := os.Lstat(e.path(key, homeSocket)); errors.Is(statErr, fs.ErrNotExist) {
			return false, nil
		}
	case err == nil && data == "1":
		return true, nil
	case err == nil && data == "0":
		return false, nil
	case err == nil:
		err = fmt.Errorf("it reads %q", data)
	}
	return false, fmt.Errorf("vm runtime: read whether VM %s holds a home file lock: %w", key, err)
}

// readMarker reads dir's homeLocksFile, which only the VM's monitor writes,
// as uid unit: dir must be a directory of this server's user, reached
// through no symlink, that no other user can write, and the marker a
// regular file of unit's, reached through no symlink, that no other user
// can read or write.
func readMarker(dir string, unit int) (string, error) {
	check := func(fd int, what string, typ uint32, owner int, refused uint32) error {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return fmt.Errorf("stat %s: %w", what, err)
		}
		if mode := st.Mode; mode&unix.S_IFMT != typ || int(st.Uid) != owner || mode&refused != 0 {
			return fmt.Errorf("%s has mode %o and owner %d, want owner %d and none of %o", what, mode, st.Uid, owner, refused)
		}
		return nil
	}
	d, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	defer func() { _ = unix.Close(d) }()
	if err = check(d, dir, unix.S_IFDIR, os.Geteuid(), 0o022); err != nil {
		return "", err
	}
	f, err := unix.Openat(d, homeLocksFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: filepath.Join(dir, homeLocksFile), Err: err}
	}
	defer func() { _ = unix.Close(f) }()
	if err = check(f, homeLocksFile, unix.S_IFREG, unit, 0o077); err != nil {
		return "", err
	}
	buf := make([]byte, 2)
	n, err := unix.Read(f, buf)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", homeLocksFile, err)
	}
	return string(buf[:n]), nil
}

// thaw lets key's VM run on; one that is not frozen, or no longer runs, is
// left as it is.
func (e *engine) thaw(key string) error {
	if err := writeCgroup(e.freezeFile(key), "0"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: thaw VM %s: %w", key, err)
	}
	e.mu.Lock()
	delete(e.frozenAt, key)
	e.mu.Unlock()
	return nil
}

func writeCgroup(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}
