package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ApplyCheckoutTree has write put the files of tree in place of those of
// head in key's checkout, which lives where the engine runs, and holds the
// checkout's snapshot lock from before the checkout is read until it has
// been read again after write.
//
// The checkout must be at head, with an index that is head's tree. Where
// its files are head's too, write is called, and the checkout must then
// hold tree's files over the same head and index.
// Where its files are tree's already, nothing is called and nothing
// changes. Any other checkout, and a tree the checkout does not hold, is
// an error before write is called. A file of the tree at a path the
// checkout ignores is one of the tree's files like any other.
func (e *Engine) ApplyCheckoutTree(ctx context.Context, key domain.RunID, head, tree string, write func() error) error {
	if !validObjectID(head) || !validObjectID(tree) {
		return fmt.Errorf("%w: a head and a tree are named by their full ids", ErrInvalidObjectID)
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	lock := e.snapshotLock(key)
	if err = lock.LockContext(ctx); err != nil {
		return err
	}
	defer lock.Unlock()

	read := func() (index, files string, err error) {
		files, before, err := e.stageCommitLocked(ctx, key, checkout)
		if err != nil {
			return "", "", err
		}
		if before.Problem != "" {
			return "", "", fmt.Errorf("gitengine: the index of %s is no tree: %s", key, before.Problem)
		}
		at, err := e.checkoutHead(ctx, key, checkout)
		if err != nil {
			return "", "", err
		}
		if at != head {
			return "", "", fmt.Errorf("gitengine: the checkout of %s is at %s, not %s", key, at, head)
		}
		return before.Tree, files, nil
	}
	index, files, err := read()
	if err != nil {
		return err
	}
	// The store reads the checkout's objects through a checked copy, which
	// a pack installed since the last read is not in yet.
	if _, err = e.scratchObjects(ctx, store, checkout, key); err != nil {
		return err
	}
	clean, err := e.refTip(ctx, store, head+"^{tree}")
	if err != nil {
		return err
	}
	if !validObjectID(clean) {
		return fmt.Errorf("gitengine: the head of %s has no tree", key)
	}
	if err = e.requireSnapshotTree(ctx, store, tree); err != nil {
		return err
	}
	if index != clean {
		return fmt.Errorf("gitengine: the index of %s is not its head's tree", key)
	}
	holds := func() (bool, error) {
		if files == tree {
			return true, nil
		}
		return e.checkoutHoldsTree(ctx, key, checkout, store, files, tree)
	}
	held, err := holds()
	switch {
	case err != nil:
		return err
	case held:
		return nil
	case files != clean:
		return fmt.Errorf("gitengine: the files of %s are neither its head's nor the tree's", key)
	}
	if err = write(); err != nil {
		return fmt.Errorf("gitengine: write the tree's files to %s: %w", key, err)
	}
	if index, files, err = read(); err != nil {
		return err
	}
	if held, err = holds(); err != nil {
		return err
	}
	if index != clean || !held {
		return errors.New("gitengine: the checkout does not hold the tree's files over its head and its index")
	}
	return nil
}

const applyIndexName = "apply-index"

// checkoutHoldsTree reports whether the files of checkout are tree's, by staging
// them in the store over an index that is tree's. A path of the tree that
// the checkout ignores stays in that index, and is in no stage over the
// index of a head without it.
//
// A file the checkout ignores at a path the tree lacks is in no stage over
// the tree's index. files, the stage over the head's index, holds each
// such file the head has, so the tree is not held while files has a path
// the tree lacks.
func (e *Engine) checkoutHoldsTree(ctx context.Context, key domain.RunID, checkout, store, files, tree string) (held bool, err error) {
	left, _, err := e.gitBareBounded(ctx, store, 256, "diff-tree", "-r", "--name-only", "--diff-filter=D", files, tree)
	if err != nil || left != "" {
		return false, err
	}
	index := filepath.Join(store, applyIndexName)
	// Every writer holds snapshotLock, so what is here was left by a git
	// killed with its service.
	remove := func() error {
		for _, name := range []string{index, index + ".lock"} {
			if rmErr := os.Remove(name); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return fmt.Errorf("gitengine: clear the apply index of %s: %w", key, rmErr)
			}
		}
		return nil
	}
	if err = remove(); err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, remove()) }()
	for _, args := range [][]string{{"read-tree", tree}, {"add", "-A"}} {
		if _, _, err = e.gitStaged(ctx, checkout, index, 0, args...); err != nil {
			return false, err
		}
	}
	var out string
	if out, _, err = e.gitStaged(ctx, checkout, index, 256, "write-tree"); err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == tree, nil
}
