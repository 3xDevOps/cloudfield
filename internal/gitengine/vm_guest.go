package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// The git service in a VM runs an Engine over the checkouts on the VM's
// disks; these are the parts of it only that engine uses.

// AdoptCheckout records the identity of the checkout c names, which is
// already at <CheckoutsDir>/<c.Key>.
func (e *Engine) AdoptCheckout(c guest.Checkout) error {
	return e.writeRunMeta(domain.RunID(c.Key), runMeta{
		Base: c.Base, Branch: c.Branch, BaseBranch: c.BaseBranch, Workspace: domain.WorkspaceID(c.Workspace),
	})
}

// CheckoutWorkspace returns the workspace of key's checkout, which
// AdoptCheckout recorded.
func (e *Engine) CheckoutWorkspace(key domain.RunID) (domain.WorkspaceID, error) {
	meta, err := e.readRunMeta(key)
	return meta.Workspace, err
}

// CheckoutHead returns the commit key's checkout HEAD names.
func (e *Engine) CheckoutHead(ctx context.Context, key domain.RunID) (string, error) {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return "", err
	}
	return e.checkoutHead(ctx, key, checkout)
}

// WatchCheckout starts the diff watch of key's checkout alone, unless it
// runs. A watch it starts records what changed while none ran, as while the
// git service was down, without waiting for another change.
func (e *Engine) WatchCheckout(ctx context.Context, workspace domain.WorkspaceID, key domain.RunID) error {
	return e.startDiffWatch(ctx, workspace, key, true)
}

// ClearStaleLocks removes the lock files in key's snapshot store, for a
// caller that knows no git still holds them: the git service at its start,
// after the helper killed every git of the service before.
func (e *Engine) ClearStaleLocks(key domain.RunID) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	err = filepath.WalkDir(store, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "objects":
			return filepath.SkipDir
		case !d.IsDir() && strings.HasSuffix(d.Name(), ".lock"):
			return os.Remove(path)
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// FinishWatch takes the diff watch's last snapshot of key's checkout and
// stops it, as StopDiffWatch does. When ctx ends first it stops that
// snapshot, which the server may or may not have recorded by then.
func (e *Engine) FinishWatch(ctx context.Context, key domain.RunID) {
	e.mu.Lock()
	w := e.watches[key]
	delete(e.watches, key)
	e.mu.Unlock()
	if w == nil {
		return
	}
	if d, ok := w.(*diffWatch); ok {
		defer context.AfterFunc(ctx, d.cancel)()
	}
	w.stop(true)
}

// ForgetCheckoutHistory stops the diff watch of key's checkout without a
// last snapshot and the check of its packs, and removes its snapshot store
// with what was checked into it, for a checkout about to move to another
// base: what was recorded of it counts from the old one.
func (e *Engine) ForgetCheckoutHistory(ctx context.Context, key domain.RunID) error {
	e.stopDiffWatch(key, false)
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	unlock, err := e.holdIndexCopies(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	e.mu.Lock()
	check := e.objectChecks[key]
	e.mu.Unlock()
	if check != nil {
		check.mu.Lock()
		done, stop := check.done, check.stop
		check.mu.Unlock()
		if done != nil {
			stop()
			select {
			case <-done:
			case <-ctx.Done():
				return fmt.Errorf("gitengine: wait for the pack check of session %s to stop: %w", key, ctx.Err())
			}
		}
	}
	e.mu.Lock()
	delete(e.objectChecks, key)
	delete(e.captureIDs, key)
	e.mu.Unlock()
	return os.RemoveAll(store)
}

// StageCheckout writes a tree of key's whole checkout and returns it with
// the commit HEAD names. For evidence it keeps the evidence bound; for a
// commit it stages over a copy of the checkout's own index, as commitAll
// stages into that index, and keeps the copy for CommitIndex.
func (e *Engine) StageCheckout(ctx context.Context, key domain.RunID, evidence bool) (tree, head string, err error) {
	tree, head, _, err = e.StageCommit(ctx, key, evidence)
	return tree, head, err
}

// StageCommit is StageCheckout, and for a commit also returns the tree of
// the checkout's index as it stood before the stage: empty when git cannot
// write one, as for an index with conflicts.
func (e *Engine) StageCommit(ctx context.Context, key domain.RunID, evidence bool) (tree, head, staged string, err error) {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return "", "", "", err
	}
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	if evidence {
		tree, _, _, err = e.stageSnapshotTreeLocked(ctx, key, checkout, MaxEvidenceInputBytes, ErrEvidenceStorageLimit)
	} else {
		tree, staged, err = e.stageCommitLocked(ctx, key, checkout)
	}
	if err != nil {
		return "", "", "", err
	}
	head, err = e.checkoutHead(ctx, key, checkout)
	return tree, head, staged, err
}

const commitIndexName = "commit-index"

// maxCommitIndexBytes bounds the checkout index a commit stages over.
const maxCommitIndexBytes = 1 << 30

// stageCommitLocked has no size bound, as commitAll has none. staged is the
// tree of the index before the stage, empty when git cannot write one.
func (e *Engine) stageCommitLocked(ctx context.Context, key domain.RunID, checkout string) (tree, staged string, err error) {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return "", "", err
	}
	if err = e.initSnapshotStore(ctx, key, checkout, store); err != nil {
		return "", "", err
	}
	index := filepath.Join(store, commitIndexName)
	// Every writer holds snapshotLock, so an index lock here is stale: left
	// by a git killed with its service.
	if err = os.Remove(index + ".lock"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("gitengine: clear the stale commit index lock of %s: %w", key, err)
	}
	if err = e.copyCheckoutIndex(checkout, index); err != nil {
		return "", "", fmt.Errorf("gitengine: copy the index of %s: %w", key, err)
	}
	if before, _, beforeErr := e.gitStaged(ctx, checkout, index, 256, "write-tree"); beforeErr == nil && validObjectID(strings.TrimSpace(before)) {
		staged = strings.TrimSpace(before)
	}
	if _, _, err = e.gitStaged(ctx, checkout, index, 0, "add", "-A"); err != nil {
		return "", "", err
	}
	out, _, err := e.gitStaged(ctx, checkout, index, 256, "write-tree")
	if err != nil {
		return "", "", err
	}
	tree = strings.TrimSpace(out)
	if !validObjectID(tree) {
		return "", "", fmt.Errorf("gitengine: git write-tree for session %s returned %q, not an object id", key, tree)
	}
	return tree, staged, nil
}

// CommitIndex copies the index StageCheckout last staged a commit in to w,
// provided it still holds tree. Neither index is held whole: a checkout's
// can be larger than the git service may hold.
func (e *Engine) CommitIndex(ctx context.Context, key domain.RunID, tree string, w io.Writer) error {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	index := filepath.Join(store, commitIndexName)
	out, _, err := e.gitStaged(ctx, checkout, index, 256, "write-tree")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != tree {
		return fmt.Errorf("gitengine: the staged index of %s no longer holds tree %s", key, tree)
	}
	f, err := os.Open(index)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(w, f)
	return err
}

// copyCheckoutIndex makes index a copy of the checkout's own, at most
// maxCommitIndexBytes, or removes it when the checkout has none.
func (e *Engine) copyCheckoutIndex(checkout, index string) error {
	src, err := e.openCheckoutGitFile(checkout, "index")
	if errors.Is(err, os.ErrNotExist) {
		if err = os.Remove(index); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(index, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(dst, io.LimitReader(src, maxCommitIndexBytes+1))
	if err = errors.Join(err, dst.Close()); err != nil {
		return err
	}
	if n > maxCommitIndexBytes {
		return fmt.Errorf("the checkout's index exceeds %d bytes", maxCommitIndexBytes)
	}
	return nil
}
