package gitengine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// KeptBranchRoot starts the workspace branches KeepWork makes, each below
// its session's ID.
const KeptBranchRoot = "cloudfield/kept/"

// keptCopyFile, in the store of a checkout on a VM's disk, names the copy
// of its git work made at the session's end (CopyUncarried).
const keptCopyFile = "kept-copy"

// keptCopy is what a VM's guest last found in a checkout, and the carry of
// it in the session's private archive, empty when a carry holds none of it.
type keptCopy struct {
	Digest string              `json:"digest,omitempty"`
	Found  guest.UncarriedList `json:"found"`
}

// ErrNoKeptCopy is KeepWork's error for a checkout on a VM's disk with no
// copy of its work: the server reads such a disk only through its VM.
var ErrNoKeptCopy = errors.New("its work is on the disk of a VM that is gone, and Cloudfield made no copy of it when the session ended")

// KeptBranch is a workspace branch that holds work a kept checkout held.
// Key is the checkout's.
type KeptBranch struct {
	Key                   domain.RunID
	Branch, Commit, Holds string
}

// CopyUncarried copies the git work CheckUncarried has just found in run's
// checkouts on VM disks to the session's private archive, for KeepWork: no
// VM serves the disk after the end. It changes neither what the check
// recorded nor the checkout's carry.
func (e *Engine) CopyUncarried(ctx context.Context, run domain.RunID) error {
	one := func(key domain.RunID) error {
		if !e.IsVMCheckout(key) {
			return nil
		}
		store, err := e.snapshotStorePath(key)
		if err != nil {
			return err
		}
		if _, err = os.Stat(filepath.Join(store, uncarriedFile)); errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		found, checked, err := e.uncarried(ctx, key)
		if err != nil || !checked || len(found.Work) == 0 {
			return err
		}
		meta, repo, err := e.keptRepo(key)
		if err != nil {
			return err
		}
		_, carried, err := e.carryCheckout(ctx, key, meta, repo, nil, true)
		if err != nil {
			return err
		}
		made := keptCopy{Found: found}
		if carried != nil {
			made.Digest = carried.Digest
		}
		data, err := json.Marshal(made)
		if err != nil {
			return err
		}
		return writeDurable(filepath.Join(store, keptCopyFile), data)
	}
	return errors.Join(one(run), e.eachExtra(run, false, one))
}

func (e *Engine) forgetKeptCopy(key domain.RunID) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(store, keptCopyFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: forget the copy of session %s's work: %w", key, err)
	}
	return nil
}

func (e *Engine) keptRepo(key domain.RunID) (runMeta, string, error) {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return meta, "", err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	return meta, repo, err
}

// keepPlan is a checkout whose git work archive holds under digest, and the
// branches that are to hold it in repo.
type keepPlan struct {
	key           domain.RunID
	meta          runMeta
	repo, archive string
	branches      []KeptBranch
}

// KeepWork puts everything the last check found in run's kept checkouts,
// and a HEAD their branch cannot take, on branches of the workspace below
// KeptBranchRoot, and then forgets what the check found, so that
// RemoveRunCheckout goes by the branches alone. It refuses, having made no
// branch, when any checkout holds something it cannot put on one. A branch
// an earlier try made is taken as made; one of that name at another commit
// refuses it. The session must have no sandbox, and the caller keeps one
// from starting.
func (e *Engine) KeepWork(ctx context.Context, run domain.RunID) ([]KeptBranch, error) {
	var plans []*keepPlan
	plan := func(key domain.RunID) error {
		p, err := e.planKeep(ctx, key)
		if p != nil {
			plans = append(plans, p)
		}
		return err
	}
	if err := errors.Join(plan(run), e.eachExtra(run, false, plan)); err != nil {
		return nil, err
	}
	var made []KeptBranch
	for _, p := range plans {
		if err := e.makeKeptBranches(ctx, p); err != nil {
			return made, err
		}
		made = append(made, p.branches...)
	}
	for _, p := range plans {
		if err := e.recordUncarried(p.key, nil, nil); err != nil {
			return made, err
		}
		if err := e.pruneUnissued(ctx, p.archive, carryPrefix(p.key), carryDir(p.archive, p.key)); err != nil {
			slog.Warn("gitengine: drop the private copy of work now on branches", "run", p.key, "error", err)
		}
	}
	return made, nil
}

// KeepRefusal is why KeepWork would refuse run, as far as the server knows
// it without reading a checkout, or nil.
func (e *Engine) KeepRefusal(run domain.RunID) error {
	one := func(key domain.RunID) error {
		store, err := e.snapshotStorePath(key)
		if err != nil {
			return err
		}
		if _, err = os.Stat(filepath.Join(store, commitRefusedFile)); err == nil {
			return e.keptMarks(key)
		}
		if _, err = os.Stat(filepath.Join(store, uncarriedFile)); err != nil || !e.IsVMCheckout(key) {
			return nil
		}
		copied, err := readKeptCopy(store)
		if err != nil {
			return err
		}
		return refuseUnkeepable(copied.Found)
	}
	return errors.Join(one(run), e.eachExtra(run, false, one))
}

// planKeep is what KeepWork does with key's checkout, nil when it has none
// or its VM's last check found nothing.
func (e *Engine) planKeep(ctx context.Context, key domain.RunID) (*keepPlan, error) {
	if _, err := e.existingCheckoutPath(key); errors.Is(err, ErrCheckoutNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	meta, repo, err := e.keptRepo(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return nil, err
	}
	if _, err = os.Stat(filepath.Join(store, commitRefusedFile)); err == nil {
		return nil, e.keptMarks(key)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	run, _ := domain.ParentRun(key)
	p := &keepPlan{key: key, meta: meta, repo: repo, archive: savedRepo(repo, run)}
	var m carryManifest
	if meta.VM {
		if _, err = os.Stat(filepath.Join(store, uncarriedFile)); errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		if _, err = e.vmGit(ctx, key); !errors.Is(err, guest.ErrVMNotRunning) {
			return nil, fmt.Errorf("the VM of session %s is not known to be stopped: %w", key, errors.Join(ErrVMRunning, err))
		}
		copied, copyErr := readKeptCopy(store)
		if copyErr != nil {
			return nil, copyErr
		}
		if err = refuseUnkeepable(copied.Found); err != nil {
			return nil, err
		}
		if m, err = e.verifiedCarry(ctx, key, p.archive, copied.Digest); err != nil {
			return nil, err
		}
	} else {
		found, _, foundErr := e.uncarried(ctx, key)
		if foundErr != nil {
			return nil, foundErr
		}
		if err = refuseUnkeepable(found); err != nil {
			return nil, err
		}
		if m, _, err = e.carryCheckout(ctx, key, meta, repo, nil, true); err != nil {
			return nil, err
		}
	}
	p.branches, err = e.keptBranchesOf(ctx, p, store, m)
	return p, err
}

func readKeptCopy(store string) (keptCopy, error) {
	var c keptCopy
	data, err := os.ReadFile(filepath.Join(store, keptCopyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return c, ErrNoKeptCopy
	}
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		return c, fmt.Errorf("read the copy of its work: %w", err)
	}
	return c, nil
}

// refuseUnkeepable refuses work that no branch can hold: a merge or rebase
// in progress, a nested repository's, a working copy's, and a linked
// worktree's whose HEAD cannot be read.
func refuseUnkeepable(found guest.UncarriedList) error {
	var reasons []string
	for _, w := range found.Work {
		switch {
		case w.Kind == uncarriedStash, w.Kind == uncarriedBranch, w.Kind == uncarriedDirtyWorktree, w.Kind == uncarriedWorktree && validObjectID(w.Commit):
		default:
			reasons = append(reasons, describeUncarried(w))
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	return fmt.Errorf("it holds work that cannot be put on a branch: %s", strings.Join(reasons, "; "))
}

// keptBranchesOf names a branch for each commit of m that no ref of the
// workspace holds: the stashes, the linked worktrees, the local branches,
// and the HEAD when the session's branch is gone or went elsewhere.
func (e *Engine) keptBranchesOf(ctx context.Context, p *keepPlan, store string, m carryManifest) ([]KeptBranch, error) {
	run, _ := domain.ParentRun(p.key)
	var branches []KeptBranch
	add := func(kind, name, commit, holds string) {
		b := KeptBranch{Key: p.key, Branch: KeptBranchRoot + string(run) + "/" + name, Commit: commit, Holds: holds}
		// An earlier try can have made it.
		made := readRefBestEffort(ctx, e, p.repo, "refs/heads/"+b.Branch) == commit
		if made || !e.workspaceHolds(ctx, p.repo, p.meta, UncarriedWork{Kind: kind, Commit: commit}) {
			branches = append(branches, b)
		}
	}
	for i, id := range m.Stashes {
		add(uncarriedStash, fmt.Sprintf("stash/%d", i), id, fmt.Sprintf("stash@{%d}", i))
	}
	for _, w := range m.Worktrees {
		holds := fmt.Sprintf("linked worktree %q", w.Name)
		subject, err := e.git(ctx, p.archive, "show", "-s", "--format=%s", w.ID)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(subject, worktreeCommitSubject) {
			nested, nestedErr := e.changesGitlinks(ctx, p.archive, w.ID)
			if nestedErr != nil {
				return nil, nestedErr
			}
			if nested {
				return nil, fmt.Errorf("it holds work that cannot be put on a branch: linked worktree %q has a nested repository among its uncommitted files", w.Name)
			}
			holds += ", with its uncommitted files as the last commit"
		}
		add(uncarriedWorktree, "worktree/"+w.Name, w.ID, holds)
	}
	for _, r := range m.Refs {
		if name, ok := strings.CutPrefix(r.Name, "heads/"); ok && "refs/"+r.Name != m.Head.Name {
			add(uncarriedBranch, "branch/"+name, r.ID, fmt.Sprintf("local branch %q", name))
		}
	}
	tip, err := e.refTip(ctx, p.repo, "refs/heads/"+p.meta.Branch)
	if err != nil {
		return nil, err
	}
	if tip == "" || !e.isAncestor(ctx, store, tip, m.Head.ID) {
		add(uncarriedWorktree, "head", m.Head.ID, "the checkout's HEAD")
	}
	for _, b := range branches {
		if err = e.checkBranchName(ctx, b.Branch); err != nil {
			return nil, err
		}
	}
	return branches, nil
}

// changesGitlinks reports whether revs, a commit against its parent or one
// against another, adds or moves a nested repository, whose own work a
// commit of the files around it does not hold.
func (e *Engine) changesGitlinks(ctx context.Context, repo string, revs ...string) (bool, error) {
	raw, err := e.git(ctx, repo, append([]string{"diff-tree", "-r", "--raw", "--no-commit-id"}, revs...)...)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(strings.Split(raw, "\n"), func(line string) bool {
		fields := strings.Fields(line)
		return len(fields) > 1 && fields[1] == "160000"
	}), nil
}

// makeKeptBranches makes p's branches from the private archive, as
// RestoreBranch makes one, and returns once each is read back.
func (e *Engine) makeKeptBranches(ctx context.Context, p *keepPlan) error {
	lock := e.repoLock(p.meta.Workspace)
	lock.RLock()
	defer lock.RUnlock()
	bound, err := e.workspaceBound(ctx, p.repo, defaultPublishBound)
	if err != nil {
		return err
	}
	run, _ := domain.ParentRun(p.key)
	for _, b := range p.branches {
		ref := "refs/heads/" + b.Branch
		tip, tipErr := e.refTip(ctx, p.repo, ref)
		if tipErr != nil {
			return tipErr
		}
		if tip == b.Commit {
			continue
		}
		if err = e.launchBranchTaken(ctx, p.repo, b.Branch); err != nil {
			return err
		}
		if err = e.receiveSessionPack(ctx, run, p.repo, p.archive, b.Commit, "", bound, packFromSavedBranch); err != nil {
			return fmt.Errorf("make branch %s: %w", b.Branch, err)
		}
		if _, err = e.git(ctx, p.repo, "--no-replace-objects", "rev-list", "--objects", "--quiet", b.Commit, "--not", "--branches", "--tags"); err != nil {
			return fmt.Errorf("make branch %s: %w", b.Branch, err)
		}
		if _, err = e.git(ctx, p.repo, "update-ref", "--no-deref", "-m", "keep a subsession's work", ref, b.Commit, ""); err != nil {
			return fmt.Errorf("make branch %s: %w", b.Branch, err)
		}
	}
	for _, b := range p.branches {
		if tip, tipErr := e.refTip(ctx, p.repo, "refs/heads/"+b.Branch); tipErr != nil || tip != b.Commit {
			return fmt.Errorf("branch %s is at %q and not at %s: %w", b.Branch, tip, b.Commit, cmp.Or(tipErr, errBranchMoved))
		}
	}
	return nil
}

// onKeptBranch reports whether a branch KeepWork made for key's session
// holds commit.
func (e *Engine) onKeptBranch(ctx context.Context, repo string, key domain.RunID, commit string) bool {
	run, _ := domain.ParentRun(key)
	held, err := e.git(ctx, repo, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", commit, "refs/heads/"+KeptBranchRoot+string(run)+"/")
	return err == nil && held != ""
}
