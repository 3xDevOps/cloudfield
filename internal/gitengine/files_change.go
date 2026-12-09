package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// ErrPathExists reports a rename onto a path the checkout already has.
var ErrPathExists = errors.New("gitengine: path already exists")

// ErrPathNotFound reports a rename or removal of a path the checkout lacks.
var ErrPathNotFound = errors.New("gitengine: no such file or folder")

// FilesRename moves from to to in run's checkout: a file, a symlink (the
// link, not its target) or a directory with everything in it. It never
// replaces: an existing to is ErrPathExists. Missing parents of to are made.
func (e *Engine) FilesRename(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, from, to string) error {
	from, err := changedPath(from)
	if err != nil {
		return err
	}
	if to, err = changedPath(to); err != nil {
		return err
	}
	if strings.HasPrefix(to, from+"/") {
		return fmt.Errorf("%w: %s cannot be moved into itself", ErrInvalidPath, from)
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return err
	}
	if meta.VM {
		return e.vmFilesRename(ctx, run, from, to)
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	root, err := e.openCheckoutRoot(checkout)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrCheckoutNotFound, run)
	}
	if err != nil {
		return fmt.Errorf("gitengine: open checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	source, err := checkoutEntryParent(root, from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	target, err := ensureCheckoutParents(root, to)
	if err != nil {
		return err
	}
	defer func() { _ = target.Close() }()
	err = rootfs.RenameNoReplace(source, path.Base(from), target, path.Base(to))
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s", ErrPathExists, to)
	}
	if errors.Is(err, syscall.ENAMETOOLONG) {
		return fmt.Errorf("%w: checkout path %s: %v", ErrInvalidPath, to, err)
	}
	if err != nil {
		return fmt.Errorf("gitengine: rename %s to %s: %w", from, to, err)
	}
	return nil
}

// FilesRemove deletes name from run's checkout: a file, a symlink (the link,
// not its target) or a directory with everything in it.
func (e *Engine) FilesRemove(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, name string) error {
	name, err := changedPath(name)
	if err != nil {
		return err
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return err
	}
	if meta.VM {
		return e.vmFilesRemove(ctx, run, name)
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	root, err := e.openCheckoutRoot(checkout)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrCheckoutNotFound, run)
	}
	if err != nil {
		return fmt.Errorf("gitengine: open checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	parent, err := checkoutEntryParent(root, name)
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	if err = parent.RemoveAll(path.Base(name)); err != nil {
		return fmt.Errorf("gitengine: remove %s: %w", name, err)
	}
	return nil
}

// changedPath is name, a path a rename or removal may change, without a
// trailing slash.
func changedPath(name string) (string, error) {
	if err := ValidatePath(name); err != nil {
		return "", err
	}
	if name = strings.TrimSuffix(name, "/"); name == "" {
		return "", fmt.Errorf("%w: file path is required", ErrInvalidPath)
	}
	return name, nil
}

// checkoutEntryParent opens the directory holding name, which must have it.
func checkoutEntryParent(root *os.Root, name string) (*os.Root, error) {
	parent, err := rootfs.OpenRoot(root, path.Dir(name))
	if err == nil {
		_, err = parent.Lstat(path.Base(name))
		if err != nil {
			_ = parent.Close()
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%w: %s", ErrPathNotFound, name)
	case err != nil:
		return nil, fmt.Errorf("%w: checkout path %s: %v", ErrInvalidPath, name, err)
	}
	return parent, nil
}
