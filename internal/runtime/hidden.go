package runtime

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

func validateHidden(m Mount, anywhere bool) error {
	if m.Hidden == "" {
		return nil
	}
	if m.Overlay == "" && !anywhere {
		return errors.New("hidden paths need an overlay mount")
	}
	for _, h := range m.HiddenPaths() {
		if !filepath.IsLocal(h) || path.Clean(h) != h {
			return fmt.Errorf("hidden path %q must be a clean path inside the mount", h)
		}
	}
	return nil
}

// WriteHidden puts HiddenPlaceholder at each of m.Hidden in the overlay's
// upper layer, so the overlay shows it and never the lower file. Whatever
// the sandbox left on the way there, a symlink, a file or a whiteout, is
// replaced by a directory first; no symlink in upper is followed. A
// directory made in upper takes the owner and mode of the lower one, as an
// overlay's own copy-up would, so the session can still write in it. The
// paths are recorded beside the layers: a path an earlier start hid and
// this one does not loses its placeholder, or the whiteout left where the
// session removed it, so the lower file shows again.
func WriteHidden(m Mount) error {
	if m.Overlay == "" {
		return nil
	}
	record := filepath.Join(m.Overlay, hiddenRecord)
	before, err := os.ReadFile(record)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("runtime: read the hidden paths of %s: %w", m.ContainerPath, err)
	}
	now := m.HiddenPaths()
	var shown []string
	for _, h := range strings.Split(string(before), "\n") {
		if h != "" && !slices.Contains(now, h) && filepath.IsLocal(h) {
			shown = append(shown, h)
		}
	}
	if len(now) == 0 && len(shown) == 0 {
		return nil
	}
	upper, err := os.OpenRoot(filepath.Join(m.Overlay, "upper"))
	if err != nil {
		return fmt.Errorf("runtime: hide paths of %s: %w", m.ContainerPath, err)
	}
	defer func() { _ = upper.Close() }()
	for _, h := range shown {
		if err = unhide(upper, h); err != nil {
			return fmt.Errorf("runtime: show %s again: %w", h, err)
		}
	}
	if len(now) > 0 {
		lower, openErr := os.OpenRoot(m.HostPath)
		if openErr != nil {
			return fmt.Errorf("runtime: hide paths of %s: %w", m.ContainerPath, openErr)
		}
		defer func() { _ = lower.Close() }()
		for _, h := range now {
			if err = hideIn(upper, lower, h); err != nil {
				return fmt.Errorf("runtime: hide %s from the carried session: %w", h, err)
			}
		}
	}
	if len(now) == 0 {
		err = os.Remove(record)
	} else {
		err = os.WriteFile(record, []byte(m.Hidden), 0o600)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("runtime: record the hidden paths of %s: %w", m.ContainerPath, err)
	}
	return nil
}

// hiddenRecord, beside an overlay's upper and work directories, names the
// paths the overlay's last start hid.
const hiddenRecord = "hidden"

// HiddenLeftovers lists the paths the last start of the overlay at overlay
// hid whose upper layer still holds what that start left: the placeholder,
// or the whiteout left where the session removed it. Under each, the
// overlay's own file is the lower one.
func HiddenLeftovers(overlay string) ([]string, error) {
	before, err := os.ReadFile(filepath.Join(overlay, hiddenRecord))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("runtime: read the hidden paths of %s: %w", overlay, err)
	}
	upper, err := os.OpenRoot(filepath.Join(overlay, "upper"))
	if err != nil {
		return nil, fmt.Errorf("runtime: open the upper layer of %s: %w", overlay, err)
	}
	defer func() { _ = upper.Close() }()
	var left []string
	for _, h := range strings.Split(string(before), "\n") {
		if h == "" || !filepath.IsLocal(h) {
			continue
		}
		ok, err := leftover(upper, h)
		if err != nil {
			return nil, fmt.Errorf("runtime: read %s in the upper layer of %s: %w", h, overlay, err)
		}
		if ok {
			left = append(left, h)
		}
	}
	return left, nil
}

// unhide removes from upper the placeholder at rel, or the whiteout the
// session left by removing it; anything else the session put there stays.
func unhide(upper *os.Root, rel string) error {
	ok, err := leftover(upper, rel)
	if err != nil || !ok {
		return err
	}
	return upper.Remove(rel)
}

func leftover(upper *os.Root, rel string) (bool, error) {
	info, err := upper.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return false, err
	case info.Mode()&fs.ModeCharDevice != 0:
		return true, nil
	case info.Mode().IsRegular() && info.Size() == int64(len(HiddenPlaceholder)):
		data, err := upper.ReadFile(rel)
		return err == nil && string(data) == HiddenPlaceholder, err
	}
	return false, nil
}

func hideIn(upper, lower *os.Root, rel string) error {
	parts := strings.Split(rel, "/")
	dir := ""
	for _, part := range parts[:len(parts)-1] {
		dir = path.Join(dir, part)
		info, err := upper.Lstat(dir)
		switch {
		case err == nil && info.IsDir():
			continue
		case err == nil:
			if err = upper.Remove(dir); err != nil {
				return err
			}
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		if err := mkdirLike(upper, lower, dir); err != nil {
			return err
		}
	}
	if err := upper.RemoveAll(rel); err != nil {
		return err
	}
	return upper.WriteFile(rel, []byte(HiddenPlaceholder), 0o444)
}

// mkdirLike makes dir in upper with the mode and owner of dir in lower, or
// of lower's root when lower has no such directory.
func mkdirLike(upper, lower *os.Root, dir string) error {
	like, err := lower.Lstat(dir)
	if err != nil || !like.IsDir() {
		if like, err = lower.Lstat("."); err != nil {
			return err
		}
	}
	mode := like.Mode().Perm()
	if err := upper.Mkdir(dir, mode); err != nil {
		return err
	}
	if err := upper.Chmod(dir, mode); err != nil {
		return err
	}
	uid, gid, ok := fileOwner(like)
	if !ok || os.Geteuid() != 0 {
		return nil
	}
	return upper.Lchown(dir, uid, gid)
}
