package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

const (
	// ignoredAsideDir, in a session's store, holds the ignored files of its
	// kept checkout while the setup script of its next sandbox runs.
	ignoredAsideDir = "ignored-aside"
	// asideNames, in such a folder, holds the path of each file or
	// directory there, in the order of their numbers, each ended by a NUL.
	asideNames = "names"
	// asideMoved, there, holds what an earlier ReturnIgnored answered that
	// no one was told, each ended by a NUL.
	asideMoved = "moved"
	// besideSuffix ends the name of a kept path whose place a tracked file
	// took.
	besideSuffix = ".cloudfield-kept"
)

// TrackedFiles answers with what git tracks at or beneath names in a
// checkout, each ended by a NUL (TrackedArgs).
type TrackedFiles func(names ...string) (string, error)

// SetIgnoredAside moves the paths ignored of checkout into aside, on the
// same disk and outside what the session sees, so that no setup script can
// reach them. A path that git tracks by now is not one of them. Each move is one rename. ReturnIgnored puts them back, and
// must have after an earlier call; moved is what that answered, for the
// next one to answer again.
func SetIgnoredAside(checkout, aside string, ignored, moved []string, tracked TrackedFiles) error {
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return err
	}
	if len(moved) > 0 {
		if err := writeDurable(filepath.Join(aside, asideMoved), []byte(strings.Join(moved, "\x00")+"\x00")); err != nil {
			return err
		}
	}
	// First: a stop between two renames leaves what is there named.
	if err := writeDurable(filepath.Join(aside, asideNames), []byte(strings.Join(ignored, "\x00")+"\x00")); err != nil {
		return err
	}
	from, err := os.OpenRoot(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenRoot(aside)
	if err != nil {
		return err
	}
	defer func() { _ = to.Close() }()
	files := ""
	if _, err = from.Lstat(".git"); err == nil {
		files, err = tracked(ignored...)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for i, name := range ignored {
		file := strings.TrimSuffix(name, "/")
		if at := "\x00" + files; strings.Contains(at, "\x00"+file+"\x00") || strings.Contains(at, "\x00"+file+"/") {
			continue
		}
		dir, base := path.Split(strings.TrimSuffix(name, "/"))
		parent, err := rootfs.OpenRoot(from, path.Clean(dir))
		if err == nil {
			err = movePath(parent, base, to, strconv.Itoa(i+1))
			_ = parent.Close()
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, rootfs.ErrWrongType) {
			return fmt.Errorf("set %q aside: %w", name, err)
		}
	}
	return nil
}

// ReturnIgnored puts what SetIgnoredAside moved into aside back into
// checkout, over what a setup script made there. What tracked says git
// tracks is not written over: the kept path then gets a name beside it,
// which moved says in words. It does nothing once all of it is back.
func ReturnIgnored(checkout, aside string, tracked TrackedFiles) (moved []string, err error) {
	names, err := os.ReadFile(filepath.Join(aside, asideNames))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if earlier, readErr := os.ReadFile(filepath.Join(aside, asideMoved)); readErr == nil {
		moved = strings.Split(strings.TrimSuffix(string(earlier), "\x00"), "\x00")
	} else if !errors.Is(readErr, fs.ErrNotExist) {
		return nil, readErr
	}
	from, err := os.OpenRoot(aside)
	if err != nil {
		return moved, err
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenRoot(checkout)
	if err != nil {
		return moved, err
	}
	defer func() { _ = to.Close() }()
	for i, name := range strings.Split(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		number := strconv.Itoa(i + 1)
		if _, err = from.Lstat(number); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		name = strings.TrimSuffix(name, "/")
		at := ""
		if err == nil {
			at, err = returnPath(from, number, to, name, tracked)
		}
		if err != nil {
			return moved, fmt.Errorf("put %q back: %w", name, err)
		}
		if at != name {
			moved = append(moved, fmt.Sprintf("%q is at %q", name, at))
		}
	}
	if err = os.Remove(filepath.Join(aside, asideNames)); err != nil {
		return moved, err
	}
	if err = os.RemoveAll(aside); err != nil {
		slog.Warn("gitengine: remove what a setup script made in place of kept files", "path", aside, "error", err)
	}
	return moved, nil
}

// returnPath answers with the path it put the numbered one of from at.
func returnPath(from *os.Root, number string, to *os.Root, name string, tracked TrackedFiles) (string, error) {
	dir, base := path.Split(name)
	parent, err := makeParents(to, path.Clean(dir))
	beside := errors.Is(err, rootfs.ErrWrongType)
	if beside {
		// Something other than a directory is where the path led.
		dir = ""
		parent, err = rootfs.OpenRoot(to, ".")
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = parent.Close() }()
	if _, err = parent.Lstat(base); err == nil && !beside {
		// A setup script can leave no repository to ask.
		if _, gitErr := to.Lstat(".git"); gitErr == nil {
			var files string
			files, err = tracked(name)
			beside = files != ""
		}
		if err != nil {
			return "", err
		}
		if !beside {
			if err = from.RemoveAll("made-" + number); err != nil {
				return "", err
			}
			if err = movePath(parent, base, from, "made-"+number); err != nil {
				return "", err
			}
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if !beside {
		return name, movePath(from, number, parent, base)
	}
	for n := 1; ; n++ {
		free := base + besideSuffix
		if n > 1 {
			free += "-" + strconv.Itoa(n)
		}
		if err = movePath(from, number, parent, free); !errors.Is(err, fs.ErrExist) {
			return dir + free, err
		}
	}
}

// makeParents opens directory dir beneath root and makes what is missing of
// it, as root's own user's.
func makeParents(root *os.Root, dir string) (*os.Root, error) {
	owner, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	at, err := rootfs.OpenRoot(root, ".")
	if err != nil || dir == "." {
		return at, err
	}
	for part := range strings.SplitSeq(dir, "/") {
		mkErr := at.Mkdir(part, 0o755)
		next, err := rootfs.OpenRoot(at, part)
		_ = at.Close()
		if err == nil && mkErr == nil {
			err = chownCheckoutDir(next, owner)
		}
		if err != nil {
			if next != nil {
				_ = next.Close()
			}
			return nil, err
		}
		at = next
	}
	return at, nil
}

// movePath renames name in from to as in to, which must be free. A
// directory without write permission moves too, and keeps its mode.
func movePath(from *os.Root, name string, to *os.Root, as string) error {
	err := rootfs.RenameNoReplace(from, name, to, as)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	info, statErr := from.Lstat(name)
	if statErr != nil || !info.IsDir() || info.Mode().Perm()&0o200 != 0 {
		return err
	}
	if err = from.Chmod(name, info.Mode().Perm()|0o200); err != nil {
		return err
	}
	if err = rootfs.RenameNoReplace(from, name, to, as); err != nil {
		return errors.Join(err, from.Chmod(name, info.Mode().Perm()))
	}
	return to.Chmod(as, info.Mode().Perm())
}

// SetIgnoredAside moves what KeepIgnored recorded for key out of its
// checkout on the server's disk, before a setup script runs there. A
// checkout on a VM's disk has its guest do that (guest.Checkout.Ignored).
func (e *Engine) SetIgnoredAside(ctx context.Context, key domain.RunID) error {
	moved, err := e.ReturnIgnored(ctx, key)
	if err != nil {
		return err
	}
	ignored, err := e.IgnoredKept(key)
	if err != nil || len(ignored) == 0 || e.IsVMCheckout(key) {
		return err
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	if err = SetIgnoredAside(checkout, filepath.Join(store, ignoredAsideDir), ignored, moved, e.trackedFiles(ctx, key, checkout)); err != nil {
		return fmt.Errorf("gitengine: the ignored files session %s keeps: %w", key, err)
	}
	return nil
}

// ReturnIgnored puts back what SetIgnoredAside moved out of key's
// checkout, and names what came back under another name.
func (e *Engine) ReturnIgnored(ctx context.Context, key domain.RunID) (moved []string, err error) {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return nil, err
	}
	aside := filepath.Join(store, ignoredAsideDir)
	if _, err = os.Lstat(filepath.Join(aside, asideNames)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return nil, err
	}
	moved, err = ReturnIgnored(checkout, aside, e.trackedFiles(ctx, key, checkout))
	if err != nil {
		return moved, fmt.Errorf("gitengine: the ignored files session %s keeps: %w", key, err)
	}
	return moved, nil
}

func (e *Engine) trackedFiles(ctx context.Context, key domain.RunID, checkout string) TrackedFiles {
	return func(names ...string) (string, error) {
		call, release, err := e.checkoutGit(ctx, key, checkout)
		if err != nil {
			return "", err
		}
		defer release()
		out, over, err := e.runGitWith(ctx, call, nil, maxIgnoredListing, TrackedArgs(names...)...)
		if err == nil && over {
			err = fmt.Errorf("git tracks more than %d bytes of names there", maxIgnoredListing)
		}
		return out, err
	}
}

// TrackedArgs are the git arguments that list what the index tracks at or
// beneath names.
func TrackedArgs(names ...string) []string {
	args := []string{"ls-files", "-z", "--"}
	for _, name := range names {
		args = append(args, ":(top,literal)"+strings.TrimSuffix(name, "/"))
	}
	return args
}
