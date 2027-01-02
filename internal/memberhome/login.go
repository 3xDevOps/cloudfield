package memberhome

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// LoginPathIsDir reports whether the home-relative login path rel in
// member's home is a directory (true) or a regular file (false). A missing
// path, or an empty file, returns an error matching fs.ErrNotExist: an empty
// file is a mountpoint Cloudfield created, not a login. A symlink at any
// component, a file with another hard link, or a final entry of any other
// type makes the path unshareable. The runtime enforces the symlink rule when
// it mounts the path; this is the early refusal.
func (m *Manager) LoginPathIsDir(member domain.MemberID, rel string) (bool, error) {
	home, err := m.openHome(member)
	if err != nil {
		return false, err
	}
	defer func() { _ = home.Close() }()
	parent, leaf, err := openLoginParent(home, rel)
	if err != nil {
		return false, fmt.Errorf("memberhome: login path %s in %q: %w", rel, member, err)
	}
	defer func() { _ = parent.Close() }()
	info, err := parent.Lstat(leaf)
	if err != nil {
		return false, fmt.Errorf("memberhome: login path %s in %q: %w", rel, member, err)
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return false, fmt.Errorf("memberhome: login path %s in %q is a symlink and cannot be shared", rel, member)
	case info.IsDir():
		return true, nil
	case info.Mode().IsRegular() && hasMultipleLinks(info):
		return false, fmt.Errorf("memberhome: login path %s in %q has another hard link and cannot be shared", rel, member)
	case info.Mode().IsRegular() && info.Size() == 0:
		return false, fmt.Errorf("memberhome: login path %s in %q is empty: %w", rel, member, fs.ErrNotExist)
	case info.Mode().IsRegular():
		return false, nil
	}
	return false, fmt.Errorf("memberhome: login path %s in %q is neither a regular file nor a directory and cannot be shared", rel, member)
}

// PrepareLoginMountpoint makes rel in member's home a directory (dir) or a
// regular file, creating missing parents and an empty 0600 file, so the
// runtime never creates the mountpoint as root inside a home a non-root run
// user must write. Nothing is followed through a symlink, and an entry of
// the other type is refused, never replaced.
func (m *Manager) PrepareLoginMountpoint(member domain.MemberID, rel string, dir bool) error {
	home, err := m.openHome(member)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	if dir {
		err = ensureDir(home, rel)
	} else {
		err = prepareLoginFile(home, rel)
	}
	if err != nil {
		return fmt.Errorf("memberhome: prepare login mountpoint %s in %q: %w", rel, member, err)
	}
	return nil
}

// prepareLoginFile creates rel as an empty 0600 file with its parents, or
// accepts the regular file already there.
func prepareLoginFile(home *os.Root, rel string) error {
	if err := ensureDir(home, path.Dir(rel)); err != nil {
		return err
	}
	err := writeNew(home, rel, nil, 0o600)
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	parent, leaf, err := openLoginParent(home, rel)
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	info, err := parent.Lstat(leaf)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("it is not a regular file, and a file is mounted over it")
	}
	return nil
}

// openLoginParent pins the parent directory of rel beneath home, refusing a
// symlink at any directory component, and returns it with rel's last name.
func openLoginParent(home *os.Root, rel string) (*os.Root, string, error) {
	if rel == "." || path.Clean(rel) != rel || !filepath.IsLocal(rel) {
		return nil, "", fmt.Errorf("%q is not a path below the home", rel)
	}
	current, err := rootfs.OpenRoot(home, ".")
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		info, err := current.Lstat(part)
		if err != nil {
			_ = current.Close()
			return nil, "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			_ = current.Close()
			return nil, "", fmt.Errorf("%s is a symlink, so the path cannot be shared", part)
		}
		next, err := rootfs.OpenRoot(current, part)
		_ = current.Close()
		if err != nil {
			return nil, "", err
		}
		current = next
	}
	return current, parts[len(parts)-1], nil
}

// maxStateBytes bounds the CLI state file StateWithout reads. Claude Code's
// ~/.claude.json grows with every project it has opened.
const maxStateBytes = 64 << 20

// StateWithout returns rel, a JSON object file in member's home, without
// the keys drop and with each value in set, and whether the file holds
// anything. A missing or empty file gives set alone. A symlink at any component, a
// file of another type or with another hard link, one over maxStateBytes,
// or one that is not a JSON object is an error.
func (m *Manager) StateWithout(member domain.MemberID, rel string, drop []string, set map[string]any) ([]byte, bool, error) {
	home, err := m.openHome(member)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = home.Close() }()
	data, err := readState(home, rel)
	if err != nil {
		return nil, false, fmt.Errorf("memberhome: read %s in %q: %w", rel, member, err)
	}
	state := map[string]json.RawMessage{}
	if len(data) > 0 {
		if err = json.Unmarshal(data, &state); err != nil {
			return nil, false, fmt.Errorf("memberhome: read %s in %q: %w", rel, member, err)
		}
		if state == nil {
			return nil, false, fmt.Errorf("memberhome: read %s in %q: not a JSON object", rel, member)
		}
	}
	for _, key := range drop {
		delete(state, key)
	}
	for key, value := range set {
		if state[key], err = json.Marshal(value); err != nil {
			return nil, false, fmt.Errorf("memberhome: copy %s in %q: %w", rel, member, err)
		}
	}
	out, err := json.Marshal(state)
	if err != nil {
		return nil, false, fmt.Errorf("memberhome: copy %s in %q: %w", rel, member, err)
	}
	return out, len(data) > 0, nil
}

func readState(home *os.Root, rel string) ([]byte, error) {
	return readStateUpTo(home, rel, maxStateBytes)
}

type stateTooLarge struct{ size, limit int64 }

func (e stateTooLarge) Error() string {
	return fmt.Sprintf("it is %d bytes, over the %d MiB Cloudfield copies; remove old entries from it (Claude Code's grows with its \"projects\" history)", e.size, e.limit>>20)
}

// readStateUpTo is readState with its own size limit.
func readStateUpTo(home *os.Root, rel string, limit int64) ([]byte, error) {
	parent, leaf, err := openLoginParent(home, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	f, err := rootfs.Open(parent, leaf)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	switch {
	case err != nil:
		return nil, err
	case hasMultipleLinks(info):
		return nil, errors.New("it has another hard link")
	case info.Size() > limit:
		return nil, stateTooLarge{size: info.Size(), limit: limit}
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

// piLogin is pi's login file.
const piLogin = ".pi/agent/auth.json"

// LoginFound reports whether any of the home-relative login paths rels
// exists in member's home as a non-empty directory or file. An empty one is
// a mountpoint Cloudfield created, not a login, and pi's holds {} from its
// first start on. Only presence is checked: a
// path that is there may still hold an expired login.
func (m *Manager) LoginFound(member domain.MemberID, rels []string) (bool, error) {
	home, err := m.openExistingHome(member)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = home.Close() }()
	for _, rel := range rels {
		info, err := home.Stat(rel)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("memberhome: login path %s in %q: %w", rel, member, err)
		}
		if !info.IsDir() {
			empty := info.Size() == 0
			if rel == piLogin && info.Size() == int64(len("{}")) {
				data, readErr := readStateUpTo(home, rel, info.Size())
				empty = readErr == nil && string(data) == "{}"
			}
			if !empty {
				return true, nil
			}
			continue
		}
		if found, err := dirHasEntry(home, rel); err != nil || found {
			return found, err
		}
	}
	return false, nil
}

// LoginStamp changes when any of the home-relative login paths rels in
// member's home is written, replaced, added or removed. A login directory
// is stamped by the files directly in it: writing one of them leaves the
// directory's own times alone.
func (m *Manager) LoginStamp(member domain.MemberID, rels []string) (string, error) {
	home, err := m.openExistingHome(member)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = home.Close() }()
	stamp, err := stampIn(home, rels)
	if err != nil {
		return "", fmt.Errorf("memberhome: %q: %w", member, err)
	}
	return stamp, nil
}

// stampIn is LoginStamp for the paths rels below root.
func stampIn(root *os.Root, rels []string) (string, error) {
	var stamp strings.Builder
	for _, rel := range rels {
		info, err := root.Stat(rel)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("login path %s: %w", rel, err)
		}
		fmt.Fprintf(&stamp, "%s %d %d\n", rel, info.Size(), info.ModTime().UnixNano())
		if !info.IsDir() {
			continue
		}
		dir, err := root.Open(rel)
		if err != nil {
			return "", fmt.Errorf("open login directory %s: %w", rel, err)
		}
		entries, err := dir.ReadDir(-1)
		_ = dir.Close()
		if err != nil {
			return "", fmt.Errorf("read login directory %s: %w", rel, err)
		}
		for _, entry := range entries {
			// An entry removed since the listing is one the next stamp omits.
			if in, infoErr := entry.Info(); infoErr == nil {
				fmt.Fprintf(&stamp, "%s/%s %d %d\n", rel, entry.Name(), in.Size(), in.ModTime().UnixNano())
			}
		}
	}
	return stamp.String(), nil
}

// LoginPresent reports whether any of the home-relative login paths rels
// is a non-empty regular file or a directory in member's home, looking at
// each step of the path with Lstat alone: nothing is opened, and a
// symlink, FIFO, socket or device on the way is no login, nor is the
// empty file a borrowed login is mounted on.
func (m *Manager) LoginPresent(member domain.MemberID, rels []string) (bool, error) {
	home, err := m.openExistingHome(member)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = home.Close() }()
	for _, rel := range rels {
		found, err := plainPath(home, rel)
		if err != nil {
			return false, fmt.Errorf("memberhome: login path %s in %q: %w", rel, member, err)
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// plainPath reports whether rel in home is a non-empty regular file or a
// directory reached through directories only.
func plainPath(home *os.Root, rel string) (bool, error) {
	parts := strings.Split(path.Clean(rel), "/")
	for i := range parts {
		info, err := home.Lstat(strings.Join(parts[:i+1], "/"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() && (i < len(parts)-1 || !info.Mode().IsRegular() || info.Size() == 0) {
			return false, nil
		}
	}
	return true, nil
}

func dirHasEntry(home *os.Root, rel string) (bool, error) {
	dir, err := home.Open(rel)
	if err != nil {
		return false, fmt.Errorf("memberhome: open login directory %s: %w", rel, err)
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("memberhome: read login directory %s: %w", rel, err)
	}
	return len(entries) > 0, nil
}
