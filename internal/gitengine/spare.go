package gitengine

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// spareRefRoot holds the ref each spare session's checkout is published
// to. upload-pack hides refs/aether (configureWorkspaceRepo), so no fetch
// sees a spare, and a spare has no ref under refs/heads until a launch
// claims it.
const spareRefRoot = "refs/aether/spare/"

func spareRef(run domain.RunID) string { return spareRefRoot + string(run) }

// publishRefs returns the ref run's history store stages its checkout's
// HEAD under, and the ref of its workspace's repository that is published
// to. The store stages a spare under its branch too: what a store holds
// under refs/aether is kept in its packs. A spare whose claim has begun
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
// task names, and the workspace's repository holds it under spareRefRoot.
func (e *Engine) CreateSpareCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, origin string) (checkoutPath, branch string, err error) {
	return e.createRunCheckout(ctx, ws, run, baseCommit, baseBranch, "", origin, true)
}

// reserveRunRef reserves at base the ref run publishes to, and returns it
// with the branch run's checkout is on.
func (e *Engine) reserveRunRef(ctx context.Context, repo, base string, run domain.RunID, task string, spare bool) (branch, ref string, err error) {
	if !spare {
		branch, err = e.uniqueRunBranch(ctx, repo, base, run, task)
		return branch, "refs/heads/" + branch, err
	}
	prefix, err := e.runPrefix(ctx, repo)
	if err != nil {
		return "", "", err
	}
	ref = spareRef(run)
	if _, err = e.git(ctx, repo, "update-ref", ref, base, zeroObjectID); err != nil {
		return "", "", err
	}
	return runBranch(prefix, "", shortID(run)), ref, nil
}

// NameRunBranch gives spare session run the branch a launch of task
// reserves, at whatever the spare published, and returns its name. One ref
// transaction creates the branch and deletes the spare's hidden ref, so the
// branch recorded as run's claim is run's exactly when the hidden ref is
// gone: ReleaseSpareBranch relies on that for a claim that did not finish.
// The branch in the checkout is the caller's to rename.
func (e *Engine) NameRunBranch(ctx context.Context, run domain.RunID, task string) (branch string, err error) {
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
	prefix, err := e.runPrefix(ctx, repo)
	if err != nil {
		return "", err
	}
	// The short name, then the full one, as uniqueRunBranch.
	for _, id := range []string{shortID(run), string(run)} {
		name := runBranch(prefix, task, id)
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
		transaction := "start\ncreate refs/heads/" + name + " " + tip + "\ndelete " + hidden + " " + tip + "\nprepare\ncommit\n"
		if _, err = e.gitInput(ctx, repo, e.gitEnv(), []byte(transaction), "update-ref", "--stdin"); err != nil {
			if taken, existsErr = e.branchExists(ctx, repo, name); existsErr == nil && taken {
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
	if _, err = e.git(ctx, repo, "update-ref", "-d", ref); err != nil {
		return fmt.Errorf("gitengine: release %s of spare session %s: %w", ref, run, err)
	}
	if !hidden {
		return e.writeRunMeta(run, meta)
	}
	return nil
}
