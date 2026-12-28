package gitengine

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// VerifyReleaseWork checks the inventory recorded at launch, including
// checkouts no longer visible in a directory scan. The caller holds the
// sandbox still from the final commit through removal.
func (e *Engine) VerifyReleaseWork(ctx context.Context, run *domain.Run) error {
	expected := map[domain.RunID]domain.WorkspaceID{run.ID: run.WorkspaceID}
	for _, extra := range run.Extras {
		if _, dup := expected[extra.Key]; dup || extra.Key == "" {
			return errors.New("gitengine: invalid release checkout inventory")
		}
		expected[extra.Key] = extra.WorkspaceID
	}
	checked, err := e.CheckAndCarry(ctx, run.ID)
	if err != nil {
		return err
	}
	for _, c := range checked {
		ws, ok := expected[c.Key]
		if !ok {
			return fmt.Errorf("gitengine: unexpected checkout %s", c.Key)
		}
		if err = e.verifyReleaseCheckout(ctx, c, ws); err != nil {
			return fmt.Errorf("gitengine: verify checkout %s: %w", c.Key, err)
		}
		delete(expected, c.Key)
	}
	for key := range expected {
		return fmt.Errorf("gitengine: no carry check for checkout %s", key)
	}
	return ctx.Err()
}

func (e *Engine) verifyReleaseCheckout(ctx context.Context, c CheckoutCarry, ws domain.WorkspaceID) error {
	if err := e.keptMarks(c.Key); err != nil {
		return err
	}
	meta, err := e.readRunMeta(c.Key)
	if err != nil {
		return err
	}
	if meta.Workspace != ws || meta.Spare {
		return errors.New("workspace or checkout changed")
	}
	repo, tip, err := e.publishedTip(ctx, c.Key, meta)
	if err != nil {
		return err
	}
	head := meta.Base
	if c.Carry != nil {
		m, _, digest, readErr := e.latestCarry(ctx, c.Key, repo)
		if readErr != nil {
			return readErr
		}
		if digest == "" || digest != c.Carry.Digest || m.Staged != meta.Staged || m.Base != meta.Base {
			return errors.New("the carry changed since verification")
		}
		head = m.Head.ID
	} else if meta.Staged != "" {
		return errors.New("the staged tree has no carry")
	}
	if !validObjectID(tip) || !validObjectID(head) || !e.isAncestor(ctx, repo, head, tip) {
		return errors.New("the branch does not contain the checkout's last commit")
	}
	if meta.VM {
		tree, treeErr := e.git(ctx, repo, "rev-parse", "--verify", head+"^{tree}")
		if treeErr != nil {
			return treeErr
		}
		if tree != meta.FinalTree {
			return errors.New("the published commit does not hold the VM's final tree")
		}
	}
	return nil
}
