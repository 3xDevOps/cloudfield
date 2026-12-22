package gitengine

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
// an error before write is called.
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
	switch {
	case index != clean:
		return fmt.Errorf("gitengine: the index of %s is not its head's tree", key)
	case files == tree:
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
	if index != clean || files != tree {
		return errors.New("gitengine: the checkout does not hold the tree's files over its head and its index")
	}
	return nil
}
