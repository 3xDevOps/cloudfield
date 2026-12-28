package gitengine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// ErrPathExists reports a rename onto a path the checkout already has.
var ErrPathExists = errors.New("gitengine: path already exists")

// ErrPinnedVM reports a pinned rename or removal in a VM's checkout, which
// the server cannot check before the VM changes it.
var ErrPinnedVM = errors.New("gitengine: a pinned change needs a checkout on the server, not in a VM")

// ErrPathNotFound reports a rename or removal of a path the checkout lacks.
var ErrPathNotFound = errors.New("gitengine: no such file or folder")

// FilesRename moves from to to in run's checkout: a file, a symlink (the
// link, not its target) or a directory with everything in it. It never
// replaces: an existing to is ErrPathExists. Missing parents of to are made.
func (e *Engine) FilesRename(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, from, to string) error {
	return e.rename(ctx, workspace, run, from, to, nil)
}

// FilesRenamePinned moves the regular file from to to, as FilesRename, only
// while its content has the SHA-256 revision sum; otherwise it puts it back
// and returns ErrRevisionConflict. A VM checkout is ErrPinnedVM.
func (e *Engine) FilesRenamePinned(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, from, to, sum string) error {
	return e.rename(ctx, workspace, run, from, to, &sum)
}

func (e *Engine) rename(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, from, to string, sum *string) error {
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
	if meta.VM && sum != nil {
		return ErrPinnedVM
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
	if sum != nil {
		return checkMoved(target, path.Base(to), to, source, path.Base(from), from, *sum)
	}
	return nil
}

// FilesRemove deletes name from run's checkout: a file, a symlink (the link,
// not its target) or a directory with everything in it.
func (e *Engine) FilesRemove(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, name string) error {
	return e.remove(ctx, workspace, run, name, nil)
}

// FilesRemovePinned deletes the regular file name only while its content
// has the SHA-256 revision sum; otherwise it leaves it and returns
// ErrRevisionConflict. It never removes a directory or a symlink. A VM
// checkout is ErrPinnedVM.
func (e *Engine) FilesRemovePinned(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, name, sum string) error {
	return e.remove(ctx, workspace, run, name, &sum)
}

func (e *Engine) remove(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, name string, sum *string) error {
	name, err := changedPath(name)
	if err != nil {
		return err
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return err
	}
	if meta.VM && sum != nil {
		return ErrPinnedVM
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
	if sum != nil {
		return removePinned(parent, name, *sum)
	}
	if err = parent.RemoveAll(path.Base(name)); err != nil {
		return fmt.Errorf("gitengine: remove %s: %w", name, err)
	}
	return nil
}

// removePinned moves name aside under a fresh name, so the session cannot
// swap what is checked, and deletes it there only if it is a regular file
// with revision sum.
func removePinned(parent *os.Root, name, sum string) error {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return fmt.Errorf("gitengine: remove %s: %w", name, err)
	}
	aside := ".cloudfield-removing-" + hex.EncodeToString(random)
	err := rootfs.RenameNoReplace(parent, path.Base(name), parent, aside)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrPathNotFound, name)
	}
	if err != nil {
		return fmt.Errorf("gitengine: remove %s: %w", name, err)
	}
	if err = checkMoved(parent, aside, path.Join(path.Dir(name), aside), parent, path.Base(name), name, sum); err != nil {
		return err
	}
	if err = parent.Remove(aside); err != nil {
		return fmt.Errorf("gitengine: remove %s: %w", name, err)
	}
	return nil
}

// checkMoved checks that name in root, at kept in the checkout and just
// moved there from shown, which is back in origin, is a regular file with
// revision sum, and moves it back if not.
func checkMoved(root *os.Root, name, kept string, origin *os.Root, back, shown, sum string) error {
	if movedHolds(root, name, sum) {
		return nil
	}
	if err := rootfs.RenameNoReplace(root, name, origin, back); err != nil {
		return fmt.Errorf("gitengine: %s changed and could not be put back, since its path was taken again; it is kept as %s: %v", shown, kept, err)
	}
	return fmt.Errorf("%w: %s", ErrRevisionConflict, shown)
}

func movedHolds(root *os.Root, name, sum string) bool {
	f, err := rootfs.Open(root, name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == sum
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
