package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

type recoveryGuest interface {
	carryInstaller
	StageCommit(context.Context, string) (guest.CommitStage, error)
	Install(context.Context, string, []guest.RefUpdate, string, string, io.Reader) error
	Carry(context.Context, string) (guest.CarryListing, error)
}

// RestoreWorkerGit uses only the supplied replacement guest. The session's
// usual guest lookup still points at its previous worker during handover.
func (e *Engine) RestoreWorkerGit(ctx context.Context, run *domain.Run, g recoveryGuest, apply func(context.Context, domain.RunID, string, string) error) error {
	key := run.ID
	lock := e.snapshotLock(key)
	if err := lock.LockContext(ctx); err != nil {
		return err
	}
	defer lock.Unlock()

	meta, err := e.readRunMeta(key)
	if err != nil {
		return err
	}
	if !meta.VM || meta.Spare || meta.Workspace != run.WorkspaceID || !validObjectID(meta.Base) || meta.Branch == "" ||
		meta.Base != run.BaseCommit || meta.Branch != run.Branch {
		return errors.New("gitengine: inconsistent session checkout metadata")
	}
	store, head, reported, err := e.stagedHead(ctx, key, meta)
	if err != nil {
		return err
	}
	if !validObjectID(head) || reported != "" && reported != head {
		return errors.New("gitengine: missing or unconfirmed session head")
	}
	clean, err := e.refTip(ctx, store, head+"^{tree}")
	if err != nil {
		return err
	}
	if !validObjectID(clean) {
		return errors.New("gitengine: session head has no tree")
	}
	tree, err := e.refTip(ctx, store, snapshotPublishedRef)
	if err != nil {
		return err
	}
	if !validObjectID(tree) {
		return errors.New("gitengine: missing published file snapshot")
	}
	if err = e.requireSnapshotTree(ctx, store, tree); err != nil {
		return err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return err
	}
	m, archive, digest, err := e.latestCarry(ctx, key, repo)
	if err != nil {
		return err
	}
	if digest == "" || m.Base != meta.Base {
		return errors.New("gitengine: missing carry for the session's fork point")
	}

	before, err := g.StageCommit(ctx, string(key))
	if err != nil {
		return vmErr(err)
	}
	if before.Head != head || before.IndexError != "" || before.Index != clean || before.Tree != clean && before.Tree != tree {
		return errors.New("gitengine: replacement checkout differs from its expected starting point")
	}
	listing, err := g.Carry(ctx, string(key))
	if err != nil {
		return vmErr(err)
	}
	if listing.Head != head || listing.HeadRef != "refs/heads/"+cmp.Or(meta.WorkingBranch, meta.Branch) {
		return errors.New("gitengine: replacement is on a different branch or commit")
	}
	verifyFiles := func() error {
		after, stageErr := g.StageCommit(ctx, string(key))
		if stageErr != nil {
			return vmErr(stageErr)
		}
		if after.Head != head || after.Index != clean || after.IndexError != "" || after.Tree != tree {
			return errors.New("gitengine: replacement did not retain the session head, index and files")
		}
		return nil
	}
	if before.Tree != tree {
		err = e.sendRecoveryPack(ctx, store, []string{tree}, []string{head}, func(pack io.Reader) error {
			return g.Install(ctx, string(key), nil, "", "", pack)
		})
		if err != nil {
			return fmt.Errorf("gitengine: send snapshot: %w", vmErr(err))
		}
		if err = apply(ctx, key, head, tree); err != nil {
			return fmt.Errorf("gitengine: restore working files: %w", err)
		}
		if err = verifyFiles(); err != nil {
			return err
		}
	}
	if err = e.installVMCarry(ctx, m, archive, digest, listing, g); err != nil {
		return fmt.Errorf("gitengine: install carry: %w", vmErr(err))
	}
	restored, err := g.Carry(ctx, string(key))
	if err != nil {
		return vmErr(err)
	}
	refs, stashes, err := e.pendingVMCarry(ctx, m, archive, digest, restored)
	if err != nil {
		return err
	}
	if restored.Head != head || restored.HeadRef != listing.HeadRef || len(refs) != 0 || len(stashes) != 0 {
		return errors.New("gitengine: replacement did not retain the carried git work")
	}
	if err = verifyFiles(); err != nil {
		return err
	}
	return ctx.Err()
}
