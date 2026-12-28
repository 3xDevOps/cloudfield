package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// spareRefRoot holds the ref each spare session's checkout is published
// to. upload-pack hides refs/cloudfield (configureWorkspaceRepo), so no fetch
// sees a spare, and a spare has no ref under refs/heads until a launch
// claims it.
const spareRefRoot = "refs/cloudfield/spare/"

func spareRef(run domain.RunID) string { return spareRefRoot + string(run) }

// publishRefs returns the ref run's history store stages its checkout's
// HEAD under, and the ref of its workspace's repository that is published
// to. The store stages a spare under its branch too: what a store holds
// under refs/cloudfield is kept in its packs. A spare whose claim has begun
// publishes nothing: its hidden ref must stay gone once the claim's
// transaction deleted it.
func publishRefs(run domain.RunID, meta runMeta) (staged, ref string, err error) {
	staged = "refs/heads/" + meta.Branch
	switch {
	case !meta.Spare:
		return staged, staged, nil
	case meta.Claim != "":
		return "", "", fmt.Errorf("gitengine: spare session %s is being claimed", run)
	}
	return staged, spareRef(run), nil
}

// CreateSpareCheckoutAt is CreateRunCheckoutAt for a spare session, whose
// task is not known yet: its checkout is on the branch a launch with no
// task names under prefix, and the workspace's repository holds it under
// spareRefRoot.
func (e *Engine) CreateSpareCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, origin string, copyObjects bool) (checkoutPath, branch string, err error) {
	return e.createRunCheckout(ctx, ws, run, baseCommit, baseBranch, prefix, "", "", "", origin, copyObjects, true)
}

// reserveRunRef reserves at base the ref run publishes to, and returns it
// with the branch run's checkout is on.
func (e *Engine) reserveRunRef(ctx context.Context, repo, base, baseBranch, prefix string, run domain.RunID, task, named string, spare bool) (branch, ref string, err error) {
	if !spare {
		branch, err = e.uniqueRunBranch(ctx, repo, base, baseBranch, prefix, run, task, named)
		return branch, "refs/heads/" + branch, err
	}
	if prefix, err = e.runPrefix(ctx, repo, prefix); err != nil {
		return "", "", err
	}
	ref = spareRef(run)
	if _, err = e.git(ctx, repo, "update-ref", ref, base, zeroObjectID); err != nil {
		return "", "", err
	}
	return branchNames(prefix, "", run)[0], ref, nil
}

// SwitchSpareBase makes spare session run, whose checkout is in its VM and
// as it was made, the session a launch from commit on baseBranch would have
// made: the VM gets the commit's objects and moves its checkout there, and
// the spare's fork point, base branch, hidden ref, snapshot store and diff
// watch start again from commit. It fails, with the spare to be removed,
// for one something wrote to: its hooks committed, or its checkout holds a
// file that is not its base's. It returns its steps in the order each
// ended, the VM's own under guest_ within the step guest.
func (e *Engine) SwitchSpareBase(ctx context.Context, run domain.RunID, commit, baseBranch string) (steps []guest.Step, err error) {
	at := time.Now()
	step := func(name string) {
		now := time.Now()
		steps = append(steps, guest.Step{Name: name, Took: now.Sub(at)})
		at = now
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return nil, err
	}
	if !meta.Spare || meta.Claim != "" || !meta.VM {
		return nil, fmt.Errorf("gitengine: session %s is not a spare in a VM", run)
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return nil, err
	}
	if !validObjectID(commit) || e.objectType(ctx, repo, commit) != "commit" {
		return nil, fmt.Errorf("gitengine: %q is no commit of the repository of spare session %s", commit, run)
	}
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	info := e.registry[run]
	_, watched := e.watches[run]
	e.mu.Unlock()
	step("check")
	// Before the checkout moves: a watch would record the move as the
	// session's change, against the old fork point.
	e.stopDiffWatch(run, false)
	step("stop_watch")
	pack, writer := io.Pipe()
	packed := make(chan time.Time, 1)
	go func() {
		packErr := e.packObjects(ctx, repo, []string{commit}, []string{meta.Base}, writer)
		packed <- time.Now()
		_ = writer.CloseWithError(packErr)
	}()
	err = g.InstallUnsynced(ctx, string(run), pack)
	_ = pack.CloseWithError(io.ErrClosedPipe)
	// The VM stores the pack's objects while the pack is made: install is
	// what the VM took after the pack's end.
	done := <-packed
	steps = append(steps, guest.Step{Name: "pack", Took: done.Sub(at)})
	at = done
	step("install")
	if err == nil {
		var inGuest []guest.Step
		inGuest, err = g.Switch(ctx, guest.Checkout{Key: string(run), Branch: meta.Branch, Base: commit, BaseBranch: baseBranch}, meta.Base)
		step("guest")
		for _, s := range inGuest {
			steps = append(steps, guest.Step{Name: "guest_" + s.Name, Took: s.Took})
		}
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: switch spare session %s to %s: %w", run, commit, vmErr(err))
	}
	if err = e.restartSpareHistory(ctx, run, repo, meta, commit, baseBranch, step); err != nil {
		return nil, fmt.Errorf("gitengine: switch spare session %s to %s: %w", run, commit, err)
	}
	if watched {
		err = e.startDiffWatch(ctx, info.workspace, run, false)
		step("watch")
	}
	return steps, err
}

// restartSpareHistory removes what the server recorded of spare session run
// at its old base, and records commit on baseBranch as its fork point. It
// calls step with the name of each of its two parts as that part ends.
func (e *Engine) restartSpareHistory(ctx context.Context, run domain.RunID, repo string, meta runMeta, commit, baseBranch string, step func(string)) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	release, err := e.fenceRepo(ctx, repo)
	if err != nil {
		return err
	}
	defer release()
	if err = e.unpinHistory(ctx, run, repo); err != nil {
		return err
	}
	unlock, err := e.holdIndexCopies(ctx, run)
	if err != nil {
		return err
	}
	err = os.RemoveAll(store)
	unlock()
	if err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.captureIDs, run)
	e.mu.Unlock()
	step("history")
	// Fails for a spare whose hooks committed: it published another head.
	if _, err = e.git(ctx, repo, "update-ref", spareRef(run), commit, meta.Base); err != nil {
		return err
	}
	meta.Base, meta.BaseBranch = commit, baseBranch
	err = e.writeRunMeta(run, meta)
	step("ref")
	return err
}

// NameRunBranch gives spare session run the branch a launch of task
// under prefix reserves, or named when a person gave it at launch, at whatever the spare
// published, and returns its name. One ref
// transaction creates the branch and deletes the spare's hidden ref, so the
// branch recorded as run's claim is run's exactly when the hidden ref is
// gone: ReleaseSpareBranch relies on that for a claim that did not finish.
// The branch in the checkout is the caller's to rename.
func (e *Engine) NameRunBranch(ctx context.Context, run domain.RunID, prefix, task, named string) (branch string, err error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	if !meta.Spare {
		return "", fmt.Errorf("gitengine: session %s is not a spare", run)
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	info := e.registry[run]
	_, watched := e.watches[run]
	e.mu.Unlock()
	if watched {
		// A watch publishes to the ref it started with. It stops before
		// the snapshot lock, which its publish waits on.
		e.stopDiffWatch(run, false)
		defer func() {
			if startErr := e.startDiffWatch(ctx, info.workspace, run, false); err == nil {
				err = startErr
			}
		}()
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	hidden := spareRef(run)
	tip, err := e.git(ctx, repo, "rev-parse", "--verify", hidden)
	if err != nil {
		return "", fmt.Errorf("gitengine: name the branch of session %s: %w", run, err)
	}
	names, err := e.runBranchNames(ctx, repo, meta.BaseBranch, prefix, run, task, named)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		taken, existsErr := e.branchExists(ctx, repo, name)
		if existsErr != nil {
			return "", existsErr
		}
		if taken {
			continue
		}
		// Recorded first: a server that stops after the transaction must
		// still find the branch to delete it with the spare.
		meta.Claim = name
		if err = e.writeRunMeta(run, meta); err != nil {
			return "", err
		}
		marker, markerErr := e.markerObject(ctx, repo)
		if markerErr != nil {
			return "", markerErr
		}
		if err = e.updateRefs(ctx, repo, "", append(createRefLines("refs/heads/"+name, tip, marker), deleteRefLines(hidden, tip)...)...); err != nil {
			if taken, existsErr = e.branchExists(ctx, repo, name); existsErr == nil && (taken || e.nestingBranch(ctx, repo, name) != "") {
				continue
			}
			return "", fmt.Errorf("gitengine: name the branch of session %s: %w", run, err)
		}
		meta.Branch, meta.Spare = name, false
		if err = e.writeRunMeta(run, meta); err != nil {
			return "", err
		}
		return name, nil
	}
	if named != "" {
		if err = e.launchBranchTaken(ctx, repo, names[0]); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("gitengine: every branch name of session %s is taken", run)
}

// ReleaseSpareBranch deletes what spare session run, which no launch
// claimed, holds in the repository of ws: its hidden ref, or once that is
// gone the branch NameRunBranch made for a claim that did not finish. Only
// the caller knows run is still a spare. It stops run's diff watch, which
// would publish again, so it comes before the checkout is removed and is
// safe to repeat.
func (e *Engine) ReleaseSpareBranch(ctx context.Context, ws domain.WorkspaceID, run domain.RunID) error {
	repo, err := e.existingRepoPath(ws)
	if errors.Is(err, ErrRepoNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	e.stopDiffWatch(run, false)
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	meta, err := e.readRunMeta(run)
	gone := errors.Is(err, ErrRunMetadataNotFound)
	if err != nil && !gone {
		return err
	}
	ref := spareRef(run)
	hidden, err := e.refExists(ctx, repo, ref)
	if err != nil {
		return err
	}
	if !hidden {
		if meta.Claim == "" {
			return nil
		}
		ref = "refs/heads/" + meta.Claim
	}
	// With the hidden ref there, the recorded claim made no branch. It is
	// forgotten first, and a branch that was made last: a repeat of either
	// half finds nothing of somebody else's to delete.
	meta.Claim = ""
	if hidden && !gone {
		if err = e.writeRunMeta(run, meta); err != nil {
			return err
		}
	}
	if err = e.updateRefs(ctx, repo, "", deleteRefLines(ref, "")...); err != nil {
		return fmt.Errorf("gitengine: release %s of spare session %s: %w", ref, run, err)
	}
	if !hidden {
		return e.writeRunMeta(run, meta)
	}
	return nil
}
