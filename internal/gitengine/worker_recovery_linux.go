package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

type recoveryGuest interface {
	carryInstaller
	StageCommit(context.Context, string) (guest.CommitStage, error)
	Install(context.Context, string, []guest.RefUpdate, string, string, io.Reader) error
	Carry(context.Context, string) (guest.CarryListing, error)
}

func (e *Engine) workerMeta(run *domain.Run) (runMeta, error) {
	meta, err := e.readRunMeta(run.ID)
	if err == nil {
		err = checkWorkerMeta(run, meta)
	}
	return meta, err
}

func checkWorkerMeta(run *domain.Run, meta runMeta) error {
	if !meta.VM || meta.Spare || meta.Workspace != run.WorkspaceID || !validObjectID(meta.Base) || meta.Branch == "" ||
		meta.Base != run.BaseCommit || meta.Branch != run.Branch {
		return errors.New("gitengine: inconsistent session checkout metadata")
	}
	return nil
}

// workerHead resolves the session's own staged commit. A workspace branch
// may have moved or disappeared while the worker was unavailable.
func (e *Engine) workerHead(ctx context.Context, run *domain.Run) (runMeta, string, string, error) {
	meta, err := e.workerMeta(run)
	if err != nil {
		return meta, "", "", err
	}
	store, head, reported, err := e.stagedHead(ctx, run.ID, meta)
	if err != nil {
		return meta, "", "", err
	}
	if !validObjectID(head) || reported != "" && reported != head {
		return meta, "", "", errors.New("gitengine: missing or unconfirmed session head")
	}
	commit, err := e.refTip(ctx, store, head+"^{commit}")
	if err != nil {
		return meta, "", "", err
	}
	if commit != head {
		return meta, "", "", errors.New("gitengine: staged head must name a commit")
	}
	return meta, store, head, nil
}

// workerWork is what a session's replacement is made from, all of it on
// this server: repo holds head, the commit its checkout starts at, and
// tree, its files, and archive the carry digest of the rest of its git
// work.
type workerWork struct {
	meta             runMeta
	repo, head, tree string
	carry            carryManifest
	archive, digest  string
}

// workerWork is the newest work of run held here as one whole: its last
// save where it was saved while it ran (SaveRunning), and else the last file
// snapshot its watch recorded, which has to be of the commit staged here.
// Nothing orders a snapshot after a save, so the save is taken: it is whole,
// and its time is the one its members are told. After an error head is
// still the staged commit, where there is one.
func (e *Engine) workerWork(ctx context.Context, run *domain.Run) (workerWork, error) {
	saved, err := e.savedWork(ctx, run)
	if !errors.Is(err, errNoRunningSave) {
		return saved, err
	}
	return e.publishedWork(ctx, run)
}

// publishedWork is run's work as its watch recorded it.
func (e *Engine) publishedWork(ctx context.Context, run *domain.Run) (w workerWork, err error) {
	if w.meta, w.repo, w.head, err = e.workerHead(ctx, run); err != nil {
		return w, err
	}
	if w.tree, err = e.refTip(ctx, w.repo, snapshotPublishedRef); err != nil {
		return w, err
	}
	if !validObjectID(w.tree) {
		return w, errors.New("gitengine: missing published file snapshot")
	}
	observed, err := e.refTip(ctx, w.repo, snapshotPublishedHeadRef)
	if err != nil {
		return w, err
	}
	if observed != w.head {
		return w, errors.New("gitengine: published files do not match the staged session head")
	}
	if err = e.requireSnapshotTree(ctx, w.repo, w.tree); err != nil {
		return w, err
	}
	repo, err := e.existingRepoPath(w.meta.Workspace)
	if err != nil {
		return w, err
	}
	if w.carry, w.archive, w.digest, err = e.latestCarry(ctx, run.ID, repo); err != nil {
		return w, err
	}
	if w.digest == "" || w.carry.Base != w.meta.Base {
		return w, errors.New("gitengine: missing carry for the session's fork point")
	}
	return w, nil
}

// Only an absent save permits using published files. A missing file
// within a selected save also wraps fs.ErrNotExist.
var errNoRunningSave = fmt.Errorf("was not saved while its sandbox ran: %w", fs.ErrNotExist)

// savedCapture is the save of run its work is taken from: the last whole one
// made while its sandbox of this generation ran, and else the last one that
// left work out. It wraps errNoRunningSave where run has none.
func savedCapture(archive string, run *domain.Run) (digest string, m captureManifest, err error) {
	digests, finished, err := finishedCaptures(archive, run.ID)
	for i, c := range finished {
		if c.Live && c.Generation == run.VMGeneration && (err == nil || len(c.LeftOut) == 0) {
			return digests[i], c, nil
		}
	}
	if err != nil {
		return "", m, err
	}
	return "", m, fmt.Errorf("gitengine: session %s %w", run.ID, errNoRunningSave)
}

// SavedState is the point of the state disk that goes with the checkout
// RestoreWorkerGit restores, and the zero digest where that is of no save.
func (e *Engine) SavedState(run *domain.Run) (artifact.Digest, error) {
	repo, err := e.existingRepoPath(run.WorkspaceID)
	if err != nil {
		return artifact.Digest{}, err
	}
	_, m, err := savedCapture(savedRepo(repo, run.ID), run)
	if errors.Is(err, errNoRunningSave) {
		return artifact.Digest{}, nil
	}
	return m.State, err
}

// savedWork is run's work as savedCapture holds it.
func (e *Engine) savedWork(ctx context.Context, run *domain.Run) (w workerWork, err error) {
	if w.meta, err = e.workerMeta(run); err != nil {
		return w, err
	}
	repo, err := e.existingRepoPath(w.meta.Workspace)
	if err != nil {
		return w, err
	}
	w.archive = savedRepo(repo, run.ID)
	digest, _, err := savedCapture(w.archive, run)
	if err != nil {
		return w, err
	}
	m, err := e.verifiedCapture(ctx, run.ID, w.archive, digest)
	if err != nil {
		return w, fmt.Errorf("gitengine: read back the last save of session %s: %w", run.ID, err)
	}
	if m.Workspace != run.WorkspaceID || m.Base != w.meta.Base {
		return w, fmt.Errorf("gitengine: the last save of session %s is of another checkout", run.ID)
	}
	w.repo, w.head, w.tree, w.digest = w.archive, m.Head.ID, m.Tree, m.Carry
	w.carry, err = e.verifiedCarry(ctx, run.ID, w.archive, m.Carry)
	return w, err
}

// frozenWork takes only the captured tree and carry the caller selected.
// A published snapshot and a running save may be of different wakes.
func (e *Engine) frozenWork(ctx context.Context, run *domain.Run, receipts []artifact.Receipt) (workerWork, error) {
	var w workerWork
	if run.Spare || run.VMGeneration < 1 || len(run.Extras) != 0 || len(receipts) != 2 {
		return w, errors.New("gitengine: expected one frozen checkout and its tree and carry")
	}
	if err := artifact.VerifyDelete(run.ID, run.VMGeneration, receipts[0].Wake, artifact.Digest{}, []domain.RunID{run.ID}, receipts); err != nil {
		return w, fmt.Errorf("gitengine: frozen checkout receipts: %w", err)
	}
	checkouts, err := e.readCaptured(ctx, run, receipts)
	if err != nil {
		return w, err
	}
	c := checkouts[0]
	if err = checkWorkerMeta(run, c.meta); err != nil {
		return w, err
	}
	if cmp.Or(run.WorkingBranch, run.Branch) != cmp.Or(c.meta.WorkingBranch, c.meta.Branch) ||
		c.m.Head.Name != "refs/heads/"+cmp.Or(c.meta.WorkingBranch, c.meta.Branch) {
		return w, errors.New("gitengine: the frozen checkout is not on the replacement branch")
	}
	// readCaptured already walked the graph. Read the same manifest by
	// digest, without resolving the latest carry or a published commit.
	carry, err := e.pinnedCarry(ctx, run.ID, c.archive, c.m.Carry)
	if err != nil {
		return w, err
	}
	return workerWork{meta: c.meta, repo: c.archive, head: c.m.Head.ID, tree: c.m.Tree, carry: carry, archive: c.archive, digest: c.m.Carry}, nil
}

// VerifyFrozenGit checks the same branch and capture the fresh checkout
// will take, before any state is sent to its worker.
func (e *Engine) VerifyFrozenGit(ctx context.Context, run *domain.Run, receipts []artifact.Receipt) error {
	if run == nil {
		return errors.New("gitengine: missing frozen checkout")
	}
	lock := e.snapshotLock(run.ID)
	if err := lock.LockContext(ctx); err != nil {
		return err
	}
	defer lock.Unlock()
	_, err := e.frozenWork(ctx, run, receipts)
	return err
}

// PrepareFrozenGit sends the captured HEAD before the replacement's first
// Setup. The caller holds the session and uses the same proofs after Setup.
func (e *Engine) PrepareFrozenGit(ctx context.Context, run *domain.Run, receipts []artifact.Receipt, g recoveryGuest) (string, error) {
	if run == nil || g == nil {
		return "", errors.New("gitengine: missing frozen checkout or guest")
	}
	lock := e.snapshotLock(run.ID)
	if err := lock.LockContext(ctx); err != nil {
		return "", err
	}
	defer lock.Unlock()
	work, err := e.frozenWork(ctx, run, receipts)
	if err != nil {
		return "", err
	}
	return e.prepareWorkerGit(ctx, run.ID, work, g)
}

// PrepareWorkerGit installs the commit the replacement starts at above its
// known base, before the guest first sets up its checkout.
func (e *Engine) PrepareWorkerGit(ctx context.Context, run *domain.Run, g recoveryGuest) (string, error) {
	lock := e.snapshotLock(run.ID)
	if err := lock.LockContext(ctx); err != nil {
		return "", err
	}
	defer lock.Unlock()
	work, err := e.workerWork(ctx, run)
	if err != nil && work.head == "" {
		return "", err
	}
	return e.prepareWorkerGit(ctx, run.ID, work, g)
}

func (e *Engine) prepareWorkerGit(ctx context.Context, key domain.RunID, work workerWork, g recoveryGuest) (string, error) {
	meta, store, head := work.meta, work.repo, work.head
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	if !e.hasObject(ctx, repo, meta.Base) {
		return "", errors.New("gitengine: missing checkout base")
	}
	if head != meta.Base {
		err = e.sendRecoveryPack(ctx, store, []string{head}, []string{meta.Base}, func(pack io.Reader) error {
			return g.Install(ctx, string(key), nil, "", "", pack)
		})
		if err != nil {
			return "", fmt.Errorf("gitengine: send staged head: %w", vmErr(err))
		}
	}
	return head, nil
}

// RestoreFrozenGit rechecks the frozen proofs after Setup and installs the
// files and carried refs on the held replacement.
func (e *Engine) RestoreFrozenGit(ctx context.Context, run *domain.Run, receipts []artifact.Receipt, g recoveryGuest, apply func(context.Context, domain.RunID, string, string) error) error {
	if run == nil || g == nil || apply == nil {
		return errors.New("gitengine: missing frozen checkout, guest or file installer")
	}
	lock := e.snapshotLock(run.ID)
	if err := lock.LockContext(ctx); err != nil {
		return err
	}
	defer lock.Unlock()
	work, err := e.frozenWork(ctx, run, receipts)
	if err != nil {
		return err
	}
	return e.restoreWorkerGit(ctx, run.ID, work, g, apply)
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

	work, err := e.workerWork(ctx, run)
	if err != nil {
		return err
	}
	return e.restoreWorkerGit(ctx, key, work, g, apply)
}

func (e *Engine) restoreWorkerGit(ctx context.Context, key domain.RunID, work workerWork, g recoveryGuest, apply func(context.Context, domain.RunID, string, string) error) error {
	meta, store, head, tree := work.meta, work.repo, work.head, work.tree
	m, archive, digest := work.carry, work.archive, work.digest
	clean, err := e.refTip(ctx, store, head+"^{tree}")
	if err != nil {
		return err
	}
	if !validObjectID(clean) {
		return errors.New("gitengine: session head has no tree")
	}

	before, err := g.StageCommit(ctx, string(key))
	if err != nil {
		return vmErr(err)
	}
	if before.Head != head || before.IndexError != "" || before.Index != clean {
		return errors.New("gitengine: replacement checkout differs from its expected starting point")
	}
	listing, err := g.Carry(ctx, string(key))
	if err != nil {
		return vmErr(err)
	}
	if listing.Head != head || listing.HeadRef != "refs/heads/"+cmp.Or(meta.WorkingBranch, meta.Branch) {
		return errors.New("gitengine: replacement is on a different branch or commit")
	}
	// The guest stages over the head's index, which leaves out a path of
	// the tree that the checkout ignores and the head does not have. Where
	// its stage is not the tree, apply answers for the files: it compares
	// them with the tree itself, and writes nothing over the tree's. The
	// stage always holds the paths the head has, so files staged as the
	// head's are not the tree's where the tree changes one of those.
	verifyFiles := func() error {
		lost := errors.New("gitengine: replacement did not retain the session head, index and files")
		after, stageErr := g.StageCommit(ctx, string(key))
		if stageErr != nil {
			return vmErr(stageErr)
		}
		if after.Head != head || after.Index != clean || after.IndexError != "" {
			return lost
		}
		if after.Tree == tree {
			return nil
		}
		if after.Tree == clean {
			changed, _, diffErr := e.gitBareBounded(ctx, store, 256, "diff-tree", "-r", "--name-only", "--diff-filter=a", clean, tree)
			if diffErr != nil {
				return diffErr
			}
			if changed != "" {
				return lost
			}
		}
		if applyErr := apply(ctx, key, head, tree); applyErr != nil {
			return fmt.Errorf("%w: %w", lost, applyErr)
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
