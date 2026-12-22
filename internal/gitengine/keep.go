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

// unkeepableFile, in a checkout's store, holds why KeepWork would refuse
// the checkout as the last check found it, and is empty when it would not.
// A VM's disk without one was not checked as it is.
const unkeepableFile = "unkeepable"

// keptCopy names the carry of a checkout's work in the session's private
// archive.
type keptCopy struct {
	Digest string `json:"digest"`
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
		if err = e.recordUnkeepable(key, found); err != nil {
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
		if carried == nil {
			// Nothing of it is a commit, which a keep refuses.
			return nil
		}
		data, err := json.Marshal(keptCopy{Digest: carried.Digest})
		if err != nil {
			return err
		}
		return writeDurable(filepath.Join(store, keptCopyFile), data)
	}
	return errors.Join(one(run), e.eachExtra(run, false, one))
}

// forgetKeptCopy forgets the copy of key's work and why no keep would take
// it, both of which a newer check or a resume makes old.
func (e *Engine) forgetKeptCopy(key domain.RunID) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	for _, name := range []string{keptCopyFile, unkeepableFile} {
		if err = os.Remove(filepath.Join(store, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: forget the copy of session %s's work: %w", key, err)
		}
	}
	return nil
}

func (e *Engine) recordUnkeepable(key domain.RunID, found guest.UncarriedList) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(store, 0o700); err != nil {
		return err
	}
	why := ""
	if refused := refuseUnkeepable(found); refused != nil {
		why = refused.Error()
	}
	return os.WriteFile(filepath.Join(store, unkeepableFile), []byte(why), 0o600)
}

// readUnkeepable is why the last check found that no keep may take the
// checkout whose store is store, or on a VM's disk that no check did.
func readUnkeepable(store string, vm bool) error {
	why, err := os.ReadFile(filepath.Join(store, unkeepableFile))
	switch {
	case errors.Is(err, fs.ErrNotExist) && vm:
		return ErrNoKeptCopy
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case len(why) > 0:
		return errors.New(string(why))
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

// keepPlan is a checkout whose git work the server's repository source
// holds, its private archive for all but a VM's HEAD alone, and the
// branches that are to hold it in repo.
type keepPlan struct {
	key                   domain.RunID
	meta                  runMeta
	repo, archive, source string
	branches              []KeptBranch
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
		if err := errors.Join(e.recordUncarried(p.key, nil, nil), e.recordUnkeepable(p.key, guest.UncarriedList{UnkeptRead: true})); err != nil {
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
		vm := e.IsVMCheckout(key)
		if err = readUnkeepable(store, vm); err != nil {
			return err
		}
		if _, err = os.Stat(filepath.Join(store, uncarriedFile)); err != nil || !vm {
			return nil
		}
		_, err = readKeptCopy(store)
		return err
	}
	return errors.Join(one(run), e.eachExtra(run, false, one))
}

// planKeep is what KeepWork does with key's checkout, nil when it has none.
// Of a VM's disk on which the last check found nothing, only the HEAD the
// VM sent may need a branch.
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
	p.source = p.archive
	var m carryManifest
	if meta.VM {
		if _, err = e.vmGit(ctx, key); !errors.Is(err, guest.ErrVMNotRunning) {
			return nil, fmt.Errorf("the VM of session %s is not known to be stopped: %w", key, errors.Join(ErrVMRunning, err))
		}
		if err = readUnkeepable(store, true); err != nil {
			return nil, err
		}
		if _, err = os.Stat(filepath.Join(store, uncarriedFile)); errors.Is(err, fs.ErrNotExist) {
			_, head, reported, headErr := e.stagedHead(ctx, key, meta)
			// A HEAD that never reached the server keeps the disk
			// (keepUnpublished).
			if headErr != nil || head == "" || reported != "" && reported != head {
				return nil, headErr
			}
			p.source, m.Head.ID = store, head
			p.branches, err = e.keptBranchesOf(ctx, p, store, m)
			return p, err
		} else if err != nil {
			return nil, err
		}
		copied, copyErr := readKeptCopy(store)
		if copyErr != nil {
			return nil, copyErr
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
// worktree's whose HEAD cannot be read. A guest that did not look for
// nested repositories vouches for none.
func refuseUnkeepable(found guest.UncarriedList) error {
	var reasons []string
	for _, w := range found.Work {
		switch {
		case w.Kind == uncarriedStash, w.Kind == uncarriedBranch, w.Kind == uncarriedDirtyWorktree, w.Kind == uncarriedWorktree && validObjectID(w.Commit):
		default:
			reasons = append(reasons, describeUncarried(w))
		}
	}
	for _, u := range found.Unkept {
		holder := map[string]string{uncarriedStash: "a stash (%q)", uncarriedBranch: "local branch %q"}[u.Kind]
		if holder = fmt.Sprintf(cmp.Or(holder, "linked worktree %q"), u.Name); u.Kind == "" {
			holder = "the checkout"
		}
		if u.State != "" {
			reasons = append(reasons, fmt.Sprintf("git's record of %s has %q, which a branch of its commit does not hold", holder, u.State))
			continue
		}
		reasons = append(reasons, describeNested(holder, u.Nested, u.Commit != ""))
	}
	if !found.UnkeptRead {
		reasons = append(reasons, "the session VM's guest was older than the server and did not look for nested repositories")
	}
	if len(reasons) == 0 {
		return nil
	}
	return fmt.Errorf("it holds work that cannot be put on a branch: %s", shownReasons(reasons))
}

const (
	// maxReasonBytes and maxReasonsBytes bound one reason a keep is refused
	// for, whose names the session chose, and all that are shown.
	maxReasonBytes  = 512
	maxReasonsBytes = 1536
)

// shownReasons joins the first of reasons that fit, and counts the rest.
func shownReasons(reasons []string) string {
	var shown strings.Builder
	for i, r := range reasons {
		if len(r) > maxReasonBytes {
			r = strings.ToValidUTF8(r[:maxReasonBytes], "") + "..."
		}
		if i == maxUncarriedShown || shown.Len()+len(r) > maxReasonsBytes {
			fmt.Fprintf(&shown, "; and %d more", len(reasons)-i)
			break
		}
		if i > 0 {
			shown.WriteString("; ")
		}
		shown.WriteString(r)
	}
	return shown.String()
}

// describeNested says of holder that it has files in the nested repository
// at p or, with moves, that its commits move it. p is "" when
// the search failed.
func describeNested(holder, p string, moves bool) string {
	switch {
	case p == "":
		return holder + " could not be searched for nested repositories"
	case moves:
		return fmt.Sprintf("%s moves nested repository %q to a commit that may be in the checkout alone", holder, p)
	}
	return fmt.Sprintf("%s has files in nested repository %q, which no branch holds", holder, p)
}

// keptBranchesOf names a branch for each commit of m that no ref of the
// workspace holds: the stashes, the linked worktrees, the local branches,
// and the HEAD when the session's branch is gone or went elsewhere.
func (e *Engine) keptBranchesOf(ctx context.Context, p *keepPlan, store string, m carryManifest) ([]KeptBranch, error) {
	run, _ := domain.ParentRun(p.key)
	var branches []KeptBranch
	add := func(kind, name, commit, holds string, held ...string) error {
		b := KeptBranch{Key: p.key, Branch: KeptBranchRoot + string(run) + "/" + name, Commit: commit, Holds: holds}
		// An earlier try can have made it.
		made := readRefBestEffort(ctx, e, p.repo, "refs/heads/"+b.Branch) == commit
		if !made && e.workspaceHolds(ctx, p.repo, p.meta, UncarriedWork{Kind: kind, Commit: commit}) {
			return nil
		}
		nested, err := e.movesGitlink(ctx, p.source, []string{commit}, append(held, p.meta.Base))
		if err != nil {
			return err
		}
		if nested != "" {
			return errors.New("it holds work that cannot be put on a branch: " + describeNested(holds, nested, true))
		}
		branches = append(branches, b)
		return nil
	}
	for i, id := range m.Stashes {
		if err := add(uncarriedStash, fmt.Sprintf("stash/%d", i), id, fmt.Sprintf("stash@{%d}", i), m.Head.ID); err != nil {
			return nil, err
		}
	}
	for _, w := range m.Worktrees {
		holds := fmt.Sprintf("linked worktree %q", w.Name)
		subject, err := e.git(ctx, p.archive, "show", "-s", "--format=%s", w.ID)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(subject, worktreeCommitSubject) {
			holds += ", with its uncommitted files as the last commit"
		}
		if err = add(uncarriedWorktree, "worktree/"+w.Name, w.ID, holds, m.Head.ID); err != nil {
			return nil, err
		}
	}
	for _, r := range m.Refs {
		if name, ok := strings.CutPrefix(r.Name, "heads/"); ok && "refs/"+r.Name != m.Head.Name {
			if err := add(uncarriedBranch, "branch/"+name, r.ID, fmt.Sprintf("local branch %q", name), m.Head.ID); err != nil {
				return nil, err
			}
		}
	}
	tip, err := e.refTip(ctx, p.repo, "refs/heads/"+p.meta.Branch)
	if err != nil {
		return nil, err
	}
	if tip == "" || !e.isAncestor(ctx, store, tip, m.Head.ID) {
		if err = add(uncarriedWorktree, "head", m.Head.ID, "the checkout's HEAD"); err != nil {
			return nil, err
		}
	}
	for _, b := range branches {
		if err = e.checkBranchName(ctx, b.Branch); err != nil {
			return nil, err
		}
	}
	return branches, nil
}

// makeKeptBranches makes p's branches from its source, as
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
		if err = e.receiveSessionPack(ctx, run, p.repo, p.source, b.Commit, "", bound, packFromSavedBranch); err != nil {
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
