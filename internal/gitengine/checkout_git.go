package gitengine

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// openCheckoutGit opens a run checkout's .git through rootfs, so no component
// is a symlink leading out of the checkout, and checks the parts of it git
// reads: .git, .git/info, .git/objects, .git/objects/info, .git/objects/pack
// and every two-hex object folder must be real directories, and .git/commondir
// and .git/objects/info/alternates must not exist (git follows both to another
// repository; a run checkout is a clone --local and has neither). It returns
// the open .git root, which the caller closes, and the object-store path.
func (e *Engine) openCheckoutGit(checkout string) (_ *os.Root, objects string, err error) {
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = root.Close() }()
	gitRoot, err := rootfs.OpenRoot(root, ".git")
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: open %s/.git: %w", checkout, err)
	}
	defer func() {
		if err != nil {
			_ = gitRoot.Close()
		}
	}()
	if info, lerr := gitRoot.Lstat("info"); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, "", fmt.Errorf("%w: %s/.git/info is not a directory", ErrInvalidPath, checkout)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return nil, "", fmt.Errorf("gitengine: inspect %s/.git/info: %w", checkout, lerr)
	}
	objectsRoot, err := rootfs.OpenRoot(gitRoot, "objects")
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: open %s/.git/objects: %w", checkout, err)
	}
	defer func() { _ = objectsRoot.Close() }()
	dir, err := objectsRoot.Open(".")
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: read %s/.git/objects: %w", checkout, err)
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: read %s/.git/objects: %w", checkout, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		_, hexErr := strconv.ParseUint(name, 16, 8)
		folder := len(name) == 2 && hexErr == nil && strings.ToLower(name) == name
		if name != "info" && name != "pack" && !folder {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.IsDir() {
			return nil, "", fmt.Errorf("%w: %s/.git/objects/%s is not a directory", ErrInvalidPath, checkout, name)
		}
	}
	for _, name := range []string{"commondir", "objects/info/alternates"} {
		shown := checkout + "/.git/" + name
		if _, lerr := gitRoot.Lstat(name); lerr == nil {
			return nil, "", fmt.Errorf("%w: %s exists", ErrInvalidPath, shown)
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return nil, "", fmt.Errorf("gitengine: inspect %s: %w", shown, lerr)
		}
	}
	return gitRoot, objectsRoot.Name(), nil
}

// checkoutGitFiles checks a run checkout's .git as openCheckoutGit does, also
// refuses a .git/index that is a symlink or not a regular file, and returns
// the index and object-store paths for git commands that write them. A
// missing index is allowed and its path still returned, as a fresh checkout
// has none.
func (e *Engine) checkoutGitFiles(checkout string) (index, objects string, err error) {
	gitRoot, objects, err := e.openCheckoutGit(checkout)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = gitRoot.Close() }()
	if info, lerr := gitRoot.Lstat("index"); lerr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("%w: %s/.git/index is not a regular file", ErrInvalidPath, checkout)
		}
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		return "", "", fmt.Errorf("gitengine: inspect %s/.git/index: %w", checkout, lerr)
	}
	return filepath.Join(gitRoot.Name(), "index"), objects, nil
}

// readCheckoutIndex checks a run checkout's .git as openCheckoutGit does and
// reads .git/index through rootfs, so the bytes checked are the bytes used. It
// returns nil data when the checkout has no index, and the object-store path.
func (e *Engine) readCheckoutIndex(checkout string) (data []byte, objects string, err error) {
	gitRoot, objects, err := e.openCheckoutGit(checkout)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = gitRoot.Close() }()
	file, err := rootfs.Open(gitRoot, "index")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, objects, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("%w: read %s/.git/index: %v", ErrInvalidPath, checkout, err)
	}
	defer func() { _ = file.Close() }()
	data, err = io.ReadAll(file)
	if err != nil {
		return nil, "", fmt.Errorf("gitengine: read %s/.git/index: %w", checkout, err)
	}
	return data, objects, nil
}

// checkedStore returns run's snapshot store after the check scratchObjects
// runs, for a reader that resolves objects through the store's alternate
// into the checkout. A store detached onto the workspace repository, a VM
// session's store and a store whose checkout is gone read no checkout.
func (e *Engine) checkedStore(run domain.RunID) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	if repo, borrowErr := e.borrowedRepo(store); borrowErr != nil || repo != "" {
		return store, borrowErr
	}
	checkout, err := e.existingCheckoutPath(run)
	if errors.Is(err, ErrCheckoutNotFound) || err == nil && e.IsVMCheckout(run) {
		return store, nil
	}
	if err != nil {
		return "", err
	}
	if _, _, err = e.checkoutGitFiles(checkout); err != nil {
		return "", err
	}
	return store, nil
}
