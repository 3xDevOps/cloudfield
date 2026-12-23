package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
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
	// placesSuffix ends the name of the file beside such a folder that says
	// where each path is that could not come back to its own place: its name
	// and that place, each ended by a NUL. It outlasts the folder until the
	// session runs, so that a later setup script is kept from that place too.
	placesSuffix = ".places"
	// besideSuffix ends the name of a kept path whose place a tracked file
	// took.
	besideSuffix = ".cloudfield-kept"
)

// TrackedFiles answers with what git tracks at or beneath names in a
// checkout, each ended by a NUL (TrackedArgs).
type TrackedFiles func(names ...string) (string, error)

// SetIgnoredAside moves the paths ignored of checkout, wherever an earlier
// ReturnIgnored put them, into aside, on the same disk and outside what the
// session sees, so that no setup script can reach them. A path that git
// tracks by now is not one of them. Each move is one rename. ReturnIgnored
// puts them back, and must have after an earlier call.
func SetIgnoredAside(checkout, aside string, ignored []string, tracked TrackedFiles) error {
	places, err := readPlaces(aside)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(aside, 0o700); err != nil {
		return err
	}
	if err = syncDir(filepath.Dir(aside)); err != nil {
		return err
	}
	// First: a stop between two renames leaves what is there named.
	if err = writeDurable(filepath.Join(aside, asideNames), joinNames(ignored)); err != nil {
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
		name = strings.TrimSuffix(name, "/")
		at, moved := places[name]
		if !moved {
			at = name
			if listed := "\x00" + files; strings.Contains(listed, "\x00"+name+"\x00") || strings.Contains(listed, "\x00"+name+"/") {
				continue
			}
		}
		dir, base := path.Split(at)
		parent, err := rootfs.OpenRoot(from, path.Clean(dir))
		if err == nil {
			err = movePath(parent, base, to, strconv.Itoa(i+1))
			_ = parent.Close()
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, rootfs.ErrWrongType) {
			return fmt.Errorf("set %q aside: %w", at, err)
		}
	}
	return nil
}

func joinNames(names []string) []byte { return []byte(strings.Join(names, "\x00") + "\x00") }

func splitNames(data []byte) []string {
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

func readPlaces(aside string) (map[string]string, error) {
	data, err := os.ReadFile(aside + placesSuffix)
	places := map[string]string{}
	if errors.Is(err, fs.ErrNotExist) {
		return places, nil
	}
	if err != nil {
		return nil, err
	}
	for pair := range slices.Chunk(splitNames(data), 2) {
		if len(pair) == 2 {
			places[pair[0]] = pair[1]
		}
	}
	return places, nil
}

func writePlaces(aside string, places map[string]string) error {
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(places)) {
		pairs = append(pairs, name, places[name])
	}
	return writeDurable(aside+placesSuffix, joinNames(pairs))
}

// ForgetPlaces forgets what ReturnIgnored recorded beside aside, once the
// session runs or its checkout goes.
func ForgetPlaces(aside string) error {
	if err := os.Remove(aside + placesSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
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
	b := returning{aside: aside, tracked: tracked}
	if b.places, err = readPlaces(aside); err != nil {
		return nil, err
	}
	if b.from, err = os.OpenRoot(aside); err != nil {
		return nil, err
	}
	defer func() { _ = b.from.Close() }()
	if b.to, err = os.OpenRoot(checkout); err != nil {
		return nil, err
	}
	defer func() { _ = b.to.Close() }()
	for _, name := range splitNames(names) {
		b.names = append(b.names, strings.TrimSuffix(name, "/"))
	}
	for i, name := range b.names {
		number := strconv.Itoa(i + 1)
		if _, err = b.from.Lstat(number); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = b.put(number, name)
		}
		if err != nil {
			return nil, fmt.Errorf("put %q back: %w", name, err)
		}
	}
	for _, name := range b.names {
		if at, ok := b.places[name]; ok {
			moved = append(moved, fmt.Sprintf("%q is at %q", name, at))
		}
	}
	// The names go last, once every move back is on disk.
	if err = syncDir(aside); err != nil {
		return moved, err
	}
	if err = os.Remove(filepath.Join(aside, asideNames)); err != nil {
		return moved, err
	}
	if err = os.RemoveAll(aside); err != nil {
		slog.Warn("gitengine: remove what a setup script made in place of kept files", "path", aside, "error", err)
	}
	return moved, nil
}

// returning is one ReturnIgnored: names are all the kept paths, and places
// where those are that did not come back to their own.
type returning struct {
	aside    string
	from, to *os.Root
	names    []string
	places   map[string]string
	tracked  TrackedFiles
}

// put moves the numbered kept path to name, or beside it when something git
// tracks, or a file in the way of its folder, is there. The place is on disk
// before the move, so a stop after it cannot lose track of the path.
func (b *returning) put(number, name string) error {
	dir, base := path.Split(name)
	parent, err := makeParents(b.to, path.Clean(dir))
	beside := errors.Is(err, rootfs.ErrWrongType)
	if beside {
		// Something other than a directory is where the path led.
		dir = ""
		parent, err = rootfs.OpenRoot(b.to, ".")
	}
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	if _, err = parent.Lstat(base); err == nil && !beside {
		// A setup script can leave no repository to ask.
		if _, gitErr := b.to.Lstat(".git"); gitErr == nil {
			var files string
			files, err = b.tracked(name)
			beside = files != ""
		}
		if err != nil {
			return err
		}
		if !beside {
			if err = b.from.RemoveAll("made-" + number); err != nil {
				return err
			}
			if err = movePath(parent, base, b.from, "made-"+number); err != nil {
				return err
			}
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !beside {
		if _, was := b.places[name]; was {
			delete(b.places, name)
			if err = writePlaces(b.aside, b.places); err != nil {
				return err
			}
		}
		if err = movePath(b.from, number, parent, base); err != nil {
			return err
		}
		return syncRootDir(parent, ".", (*os.File).Sync)
	}
	for n := 1; ; n++ {
		free := base + besideSuffix
		if n > 1 {
			free += "-" + strconv.Itoa(n)
		}
		if b.taken(name, dir+free) {
			continue
		}
		if _, err = parent.Lstat(free); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		b.places[name] = dir + free
		if err = writePlaces(b.aside, b.places); err != nil {
			return err
		}
		if err = movePath(b.from, number, parent, free); err == nil {
			return syncRootDir(parent, ".", (*os.File).Sync)
		} else if !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
}

// taken reports whether at is, holds or lies in a kept path other than
// name, at its own place or where it was put, also while that one is not
// back yet.
func (b *returning) taken(name, at string) bool {
	in := func(a, b string) bool { return a == b || strings.HasPrefix(a, b+"/") }
	for _, other := range b.names {
		if in(other, at) || in(at, other) {
			return true
		}
	}
	for of, place := range b.places {
		if of != name && (in(place, at) || in(at, place)) {
			return true
		}
	}
	return false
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
	made := ""
	for part := range strings.SplitSeq(dir, "/") {
		made = path.Join(made, part)
		mkErr := at.Mkdir(part, 0o755)
		next, err := rootfs.OpenRoot(at, part)
		_ = at.Close()
		if err == nil && mkErr == nil {
			err = errors.Join(chownCheckoutDir(next, owner), syncRootDir(root, path.Dir(made), (*os.File).Sync))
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
	if _, err := e.ReturnIgnored(ctx, key); err != nil {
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
	if err = SetIgnoredAside(checkout, filepath.Join(store, ignoredAsideDir), ignored, e.trackedFiles(ctx, key, checkout)); err != nil {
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
