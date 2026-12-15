package runtime

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func validateHidden(m Mount) error {
	if m.Hidden == "" {
		return nil
	}
	if m.Overlay == "" {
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
// overlay's own copy-up would, so the session can still write in it.
func WriteHidden(m Mount) error {
	if m.Hidden == "" {
		return nil
	}
	upper, err := os.OpenRoot(filepath.Join(m.Overlay, "upper"))
	if err != nil {
		return fmt.Errorf("runtime: hide paths of %s: %w", m.ContainerPath, err)
	}
	defer func() { _ = upper.Close() }()
	lower, err := os.OpenRoot(m.HostPath)
	if err != nil {
		return fmt.Errorf("runtime: hide paths of %s: %w", m.ContainerPath, err)
	}
	defer func() { _ = lower.Close() }()
	for _, h := range m.HiddenPaths() {
		if err := hideIn(upper, lower, h); err != nil {
			return fmt.Errorf("runtime: hide %s from the carried session: %w", h, err)
		}
	}
	return nil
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
			if err := upper.Remove(dir); err != nil {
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
