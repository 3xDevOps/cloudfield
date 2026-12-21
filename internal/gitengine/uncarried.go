package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// UncarriedWork is something a checkout holds that a commit of it cannot
// carry.
type UncarriedWork = guest.UncarriedWork

const (
	uncarriedStash         = "stash"
	uncarriedBranch        = "branch"
	uncarriedWorktree      = "worktree"
	uncarriedDirtyWorktree = "dirty worktree"
	uncarriedOperation     = "operation in progress"
	uncarriedNestedCommits = "nested repository commits"
	uncarriedNestedChanges = "nested repository changes"
	// UncarriedCopy is a working copy on a VM's checkout disk whose files
	// or commits its checkout does not hold, which only the guest finds.
	UncarriedCopy = "working copy"
)

// keptCopies holds the branches a VM checkout took from its working copies
// and has elsewhere, which ListUncarried lists as its local branches.
const keptCopies = "refs/cloudfield/copies"

const (
	// maxUncarriedRefs bounds the entries under refs/heads one listing reads.
	maxUncarriedRefs         = 1024
	maxCheckoutStashLogBytes = 1 << 20
	// maxUncarriedShown bounds what the reason to keep a checkout names.
	maxUncarriedShown = 20
)

// uncarriedFile, in a session's store, holds what CheckUncarried last found
// that a commit of the checkout cannot carry, or why it could not look:
// cleanup keeps the checkout while it is there.
const uncarriedFile = "uncarried"

// checkoutOperations are the files git keeps in a git folder while a merge,
// rebase, cherry-pick or revert is unfinished.
var checkoutOperations = []struct{ file, name string }{
	{"MERGE_HEAD", "a merge"},
	{"rebase-merge", "a rebase"},
	{"rebase-apply", "a rebase"},
	{"CHERRY_PICK_HEAD", "a cherry-pick"},
	{"REVERT_HEAD", "a revert"},
	{"sequencer", "a cherry-pick or revert of several commits"},
}

// ListUncarried lists what key's checkout, a folder on this machine, holds
// that a commit of it cannot carry and its HEAD does not reach: each stash,
// each local branch other than HEAD's, each branch it took from a working
// copy (keptCopies) and each linked worktree at a commit HEAD does not
// reach, each linked worktree inside the checkout whose files differ from
// its HEAD, each merge, rebase, cherry-pick or revert in progress, and what
// each repository present at a gitlink path of its index holds that a
// commit, which records it as a commit id only, cannot carry (nestedWork).
// Refs and records are read as inert data.
func (e *Engine) ListUncarried(ctx context.Context, key domain.RunID) ([]UncarriedWork, error) {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return nil, err
	}
	ref, head, err := e.checkoutHEADRef(checkout)
	if err != nil {
		return nil, err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return nil, err
	}
	if err = e.untilChecked(ctx, key, func() error {
		_, readerErr := e.scratchObjects(ctx, store, checkout, key)
		return readerErr
	}); err != nil {
		return nil, err
	}
	if err = e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return nil, err
	}
	gitDir, err := e.openCheckoutGit(checkout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gitDir.Close() }()
	found, err := checkoutOperationsIn(gitDir, "", "")
	if err != nil {
		return nil, err
	}
	branches, err := checkoutRefs(gitDir, "refs/heads")
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(branches)) {
		if "refs/heads/"+name != ref {
			found = append(found, UncarriedWork{Kind: uncarriedBranch, Name: name, Commit: branches[name]})
		}
	}
	copied, err := checkoutRefs(gitDir, keptCopies)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(copied)) {
		found = append(found, UncarriedWork{Kind: uncarriedBranch, Name: strings.TrimPrefix(keptCopies, "refs/") + "/" + name, Commit: copied[name]})
	}
	stashes, err := checkoutStashes(gitDir)
	if err != nil {
		return nil, err
	}
	found = append(found, stashes...)
	worktrees, err := e.linkedWorktrees(checkout)
	if err != nil {
		return nil, err
	}
	for _, w := range worktrees {
		admin := "worktrees/" + w.name + "/"
		if _, statErr := gitDir.Lstat(admin + "HEAD"); errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		label := cmp.Or(w.dir, w.name)
		wtHead := ""
		if _, h, headErr := resolveHEAD(worktreeGitReader(gitDir, admin)); headErr == nil {
			wtHead = h
		}
		found = append(found, UncarriedWork{Kind: uncarriedWorktree, Name: label, Commit: wtHead})
		ops, opsErr := checkoutOperationsIn(gitDir, admin, label)
		if opsErr != nil {
			return nil, opsErr
		}
		found = append(found, ops...)
		if w.dir == "" || wtHead == "" {
			continue
		}
		dirty, dirtyErr := e.worktreeDirty(ctx, key, checkout, store, w.dir, wtHead)
		if dirtyErr != nil {
			return nil, fmt.Errorf("gitengine: read linked worktree %s of session %s: %w", w.dir, key, dirtyErr)
		}
		if dirty {
			found = append(found, UncarriedWork{Kind: uncarriedDirtyWorktree, Name: label})
		}
	}
	call, release, err := e.checkoutGit(ctx, key, checkout)
	if err != nil {
		return nil, err
	}
	gitlinks, err := e.indexGitlinks(ctx, call)
	release()
	if err != nil {
		return nil, err
	}
	tree, err := e.openCheckoutTree(checkout)
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkout for nested repositories: %w", err)
	}
	defer func() { _ = tree.root.Close() }()
	var nested []string
	for _, gitlink := range gitlinks {
		if _, repo := tree.repoAt(gitlink.path); repo {
			nested = append(nested, gitlink.path)
		}
	}
	recorded := map[string]string{}
	if len(nested) > 0 {
		meta, metaErr := e.readRunMeta(key)
		if metaErr != nil {
			return nil, metaErr
		}
		listed, _, lsErr := e.gitBareBounded(ctx, store, -1, append([]string{"--literal-pathspecs", "ls-tree", "-z", meta.Base, "--"}, nested...)...)
		if lsErr != nil {
			return nil, lsErr
		}
		for record := range strings.SplitSeq(listed, "\x00") {
			entry, name, _ := strings.Cut(record, "\t")
			if fields := strings.Fields(entry); len(fields) == 3 && fields[0] == "160000" {
				recorded[name] = fields[2]
			}
		}
	}
	left := maxNestedRepos
	for _, dir := range nested {
		work, nestedErr := e.nestedWork(ctx, key, checkout, tree, dir, recorded[dir], &left)
		if nestedErr != nil {
			return nil, nestedErr
		}
		found = append(found, work...)
	}
	return slices.DeleteFunc(found, func(w UncarriedWork) bool {
		return w.Commit != "" && e.isAncestor(ctx, store, w.Commit, head)
	}), nil
}

// worktreeGitReader reads the git folder of the linked worktree whose
// record is at admin: its own HEAD, and the refs it shares with the
// checkout.
func worktreeGitReader(gitDir *os.Root, admin string) gitFileReader {
	return func(name string, limit int64) ([]byte, error) {
		if name == "HEAD" {
			name = admin + name
		}
		return readGitFile(gitDir, name, limit)
	}
}

// checkoutOperationsIn lists the operations in progress in the git folder
// dir of gitDir, each named as being in where when that is set.
func checkoutOperationsIn(gitDir *os.Root, dir, where string) ([]UncarriedWork, error) {
	var found []UncarriedWork
	for _, op := range checkoutOperations {
		_, err := gitDir.Lstat(dir + op.file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("gitengine: inspect checkout %s: %w", dir+op.file, err)
		}
		name := op.name
		if where != "" {
			name += " in " + where
		}
		if !slices.ContainsFunc(found, func(w UncarriedWork) bool { return w.Name == name }) {
			found = append(found, UncarriedWork{Kind: uncarriedOperation, Name: name})
		}
	}
	return found, nil
}

// checkoutRefs reads the refs of the git folder gitDir under root, such as
// refs/heads, by their names below it, and their commits, a loose ref over
// a packed one, leaving out any whose value is not a commit id.
func checkoutRefs(gitDir *os.Root, root string) (map[string]string, error) {
	return checkoutRefsWithin(gitDir, root, maxUncarriedRefs, nil)
}

// checkoutRefsWithin is checkoutRefs that reads at most limit entries and
// leaves out those at or below one of the names in skip, which are not
// read.
func checkoutRefsWithin(gitDir *os.Root, root string, limit int, skip []string) (map[string]string, error) {
	refs := map[string]string{}
	packed, err := readGitFile(gitDir, "packed-refs", maxCheckoutPackedRefsBytes)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for line := range strings.SplitSeq(string(packed), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || !validObjectID(fields[0]) {
			continue
		}
		if name, ok := strings.CutPrefix(fields[1], root+"/"); ok && !slices.ContainsFunc(skip, func(s string) bool { return name == s || strings.HasPrefix(name, s+"/") }) {
			refs[name] = fields[0]
		}
	}
	dir, err := rootfs.OpenRoot(gitDir, root)
	if errors.Is(err, fs.ErrNotExist) {
		return refs, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkout %s: %w", root, err)
	}
	defer func() { _ = dir.Close() }()
	seen := 0
	return refs, looseRefs(dir, root, "", limit, &seen, refs, skip)
}

// looseRefs adds the loose refs under dir, root/prefix in the git folder,
// named from prefix, to refs. seen counts the entries read, which limit
// bounds. An entry named in skip is passed over.
func looseRefs(dir *os.Root, root, prefix string, limit int, seen *int, refs map[string]string, skip []string) error {
	list, err := dir.Open(".")
	if err != nil {
		return fmt.Errorf("gitengine: list checkout %s/%s: %w", root, prefix, err)
	}
	entries, err := list.ReadDir(limit + 1)
	_ = list.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("gitengine: list checkout %s/%s: %w", root, prefix, err)
	}
	for _, entry := range entries {
		name := prefix + entry.Name()
		if slices.Contains(skip, name) {
			continue
		}
		*seen++
		if *seen > limit {
			return fmt.Errorf("gitengine: the checkout has more than %d entries under %s", limit, root)
		}
		switch {
		case entry.IsDir():
			sub, openErr := rootfs.OpenRoot(dir, entry.Name())
			if openErr != nil {
				return fmt.Errorf("gitengine: open checkout %s/%s: %w", root, name, openErr)
			}
			err = looseRefs(sub, root, name+"/", limit, seen, refs, skip)
			_ = sub.Close()
			if err != nil {
				return err
			}
		case entry.Type().IsRegular() && !strings.HasSuffix(name, ".lock"):
			data, readErr := readGitFile(dir, entry.Name(), maxCheckoutRefBytes)
			if readErr != nil {
				return readErr
			}
			if id := strings.TrimSpace(string(data)); validObjectID(id) {
				refs[name] = id
			}
		}
	}
	return nil
}

// checkoutStashes lists the checkout's stashes, newest first, from the
// stash's reflog, or the stash ref alone when it has no reflog.
func checkoutStashes(gitDir *os.Root) ([]UncarriedWork, error) {
	log, err := readGitFile(gitDir, "logs/refs/stash", maxCheckoutStashLogBytes)
	if errors.Is(err, fs.ErrNotExist) {
		tip, refErr := resolveRefIn(gitDir, "refs/stash")
		if errors.Is(refErr, fs.ErrNotExist) || refErr == nil && !validObjectID(tip) {
			return nil, nil
		}
		if refErr != nil {
			return nil, refErr
		}
		return []UncarriedWork{{Kind: uncarriedStash, Name: "stash@{0}", Commit: tip}}, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	var found []UncarriedWork
	for i := len(lines) - 1; i >= 0; i-- {
		if fields := strings.Fields(lines[i]); len(fields) > 1 && validObjectID(fields[1]) {
			found = append(found, UncarriedWork{Kind: uncarriedStash, Name: fmt.Sprintf("stash@{%d}", len(found)), Commit: fields[1]})
		}
	}
	return found, nil
}

// worktreeDirty reports whether the files of the linked worktree in dir,
// inside checkout, differ from its HEAD head: whether git status, over an
// index of head and with the checkout's ignore rules, lists anything.
func (e *Engine) worktreeDirty(ctx context.Context, key domain.RunID, checkout, store, dir, head string) (bool, error) {
	scratch, err := e.scratchBeside(key, "worktree")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if err = e.ensureScratchGitDir(ctx, scratch, checkout); err != nil {
		return false, err
	}
	if _, err = borrowObjects(scratch, filepath.Join(store, "objects"), key); err != nil {
		return false, err
	}
	call, err := e.worktreeGit(ctx, checkout, scratch, filepath.Join(scratch, "index"), filepath.Join(scratch, "objects"))
	if err != nil {
		return false, err
	}
	// The checkout's hardened git, with the worktree, a folder of the
	// checkout, as its work tree.
	tree := []string{"--work-tree", filepath.Join(checkout, dir)}
	for _, args := range [][]string{{"update-ref", "--no-deref", "HEAD", head}, {"read-tree", head}} {
		if _, _, err = e.runGitWith(ctx, call, nil, 0, append(tree, args...)...); err != nil {
			return false, err
		}
	}
	out, _, err := e.runGitWith(ctx, call, nil, 256, append(tree, "status", "--porcelain", "--untracked-files=normal")...)
	return out != "", err
}

// CheckUncarried privately saves local branches that would otherwise be
// lost and records what still needs the checkout, for RemoveRunCheckout.
// Each extra repository is checked separately. A clean check clears its
// previous record. A checkout in a VM is listed by its guest, so the VM must
// run; one whose VM the runtime no longer has is left as it is. A check
// that cannot run is recorded as the reason to keep the checkout and
// returned: guest.ErrGuestCheckOutdated for a guest older than the check,
// and ctx's error, around git's, for one ctx ended.
func (e *Engine) CheckUncarried(ctx context.Context, run domain.RunID) error {
	_, err := e.CheckAndCarry(ctx, run)
	return err
}

// CheckoutCarry is what this check carried of one checkout: the session's,
// or an extra repository's. Carry is nil when the check found, and proved,
// that the checkout has no git work to carry.
type CheckoutCarry struct {
	Key   domain.RunID
	Carry *Carry
}

// CheckAndCarry is CheckUncarried, and returns one CheckoutCarry for each
// checkout whose git work this very check listed with the carry option on:
// never an earlier check's carry. A checkout that is gone, one the check
// could not list and one whose carry failed or could not be verified have
// none, and the last two are in the error.
func (e *Engine) CheckAndCarry(ctx context.Context, run domain.RunID) ([]CheckoutCarry, error) {
	var carries []CheckoutCarry
	one := func(key domain.RunID) error {
		found, checked, err := e.uncarried(ctx, key)
		if !checked {
			return err
		}
		if err == nil && e.cfg.CarryGitWork {
			var carried *Carry
			var listed bool
			if found, carried, listed, err = e.carryUncarried(ctx, key, found); err == nil && listed {
				carries = append(carries, CheckoutCarry{Key: key, Carry: carried})
			}
		}
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return errors.Join(err, e.recordUncarried(key, found, err))
	}
	err := errors.Join(one(run), e.eachExtra(run, false, one))
	return carries, err
}

// uncarried is what key's checkout holds that a commit cannot carry and no
// ref of its workspace safely holds. checked is false for a checkout
// cleanup removes whatever it holds, one that is gone, and one whose VM the
// runtime no longer has, which keeps what an earlier check recorded.
func (e *Engine) uncarried(ctx context.Context, key domain.RunID) (found []UncarriedWork, checked bool, err error) {
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) || err == nil && meta.Spare {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if _, err = e.existingCheckoutPath(key); errors.Is(err, ErrCheckoutNotFound) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	list := func() ([]UncarriedWork, error) { return e.ListUncarried(ctx, key) }
	if meta.VM {
		g, guestErr := e.vmGit(ctx, key)
		if errors.Is(guestErr, guest.ErrVMNotRunning) && errors.Is(guestErr, runtime.ErrNotFound) {
			return nil, false, nil
		}
		if guestErr != nil {
			return nil, true, guestErr
		}
		// A refusal writes a marker in the snapshot store. Initialize it
		// first even if the VM has not yet sent a diff or a commit.
		if _, storeErr := e.vmStore(ctx, key, meta); storeErr != nil {
			return nil, true, storeErr
		}
		list = func() ([]UncarriedWork, error) {
			work, listErr := g.Uncarried(ctx, string(key))
			return work, vmErr(listErr)
		}
	}
	found, err = list()
	if err != nil {
		return nil, true, err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if errors.Is(err, ErrRepoNotFound) {
		return found, true, nil
	} else if err != nil {
		return nil, true, err
	}
	// heads are clean linked worktrees, whose commit is all they hold.
	var remaining, branches, heads []UncarriedWork
	for _, w := range found {
		if len(w.Commit) == len(meta.Base) && validObjectID(w.Commit) {
			if e.workspaceHolds(ctx, repo, meta, w) {
				continue
			}
			if w.Kind == uncarriedBranch {
				branches = append(branches, w)
				continue
			}
			if w.Kind == uncarriedWorktree && !slices.ContainsFunc(found, func(d UncarriedWork) bool { return d.Kind == uncarriedDirtyWorktree && d.Name == w.Name }) {
				heads = append(heads, w)
				continue
			}
		}
		remaining = append(remaining, w)
	}
	if len(branches)+len(heads) == 0 {
		return remaining, true, ctx.Err()
	}
	onBranch := func(w UncarriedWork) bool {
		return w.Kind == uncarriedWorktree && slices.ContainsFunc(branches, func(b UncarriedWork) bool { return b.Commit == w.Commit })
	}
	tips := slices.Clone(branches)
	for _, w := range heads {
		if !onBranch(w) {
			w.Name = savedWorktreeName(w)
			tips = append(tips, w)
		}
	}
	if err = e.saveBranches(ctx, key, meta, repo, tips); err != nil {
		return slices.Concat(remaining, heads, branches), true, fmt.Errorf("gitengine: save the session's local branches: %w", err)
	}
	// A pack can take long enough for another writer to move a branch or
	// leave more work. Never retire the checkout on the earlier listing.
	again, err := list()
	if err != nil {
		return remaining, true, err
	}
	if !slices.Equal(found, again) {
		return again, true, errors.New("gitengine: the checkout changed while saving its local branches")
	}
	remaining = slices.DeleteFunc(remaining, onBranch)
	run, _ := domain.ParentRun(key)
	for _, w := range heads {
		if onBranch(w) {
			continue
		}
		// A nested repository those commits move can have its own commits
		// in the checkout alone, and no check looks for them there.
		moved, movedErr := e.changesGitlinks(ctx, savedRepo(repo, run), meta.Base, w.Commit)
		if movedErr != nil {
			return again, true, movedErr
		}
		if moved {
			remaining = append(remaining, w)
		}
	}
	return remaining, true, nil
}

// savedWorktreeName names the saved branch of linked worktree w's commit:
// after the worktree where git takes its name in a ref, else after the
// commit.
func savedWorktreeName(w UncarriedWork) string {
	if name := "worktree/" + w.Name; carriableName(name) {
		return name
	}
	return "worktree/" + w.Commit[:12]
}

// workspaceHolds reports whether a branch or tag of repo holds w's commit.
// For a local branch the session's own branch alone is not enough: cleanup
// can still move the backup to HEAD after this check.
func (e *Engine) workspaceHolds(ctx context.Context, repo string, meta runMeta, w UncarriedWork) bool {
	held, err := e.git(ctx, repo, "--no-replace-objects", "for-each-ref", "--count=2", "--format=%(refname)", "--contains", w.Commit, "refs/heads/", "refs/tags/")
	return err == nil && held != "" && (w.Kind != uncarriedBranch || held != "refs/heads/"+meta.Branch)
}

// carriedKinds are the kinds of uncarried work a carry holds.
var carriedKinds = []string{uncarriedStash, uncarriedWorktree, uncarriedDirtyWorktree, uncarriedOperation}

// carryUncarried carries the git work of key's checkout and drops from
// found what its carry holds: each stash, each linked worktree's head and
// each operation in progress, whose position no release keeps. A checkout
// whose files a linked worktree or a nested repository holds is kept for
// them as before. listed is false for a checkout whose workspace
// repository is gone, which has nothing to carry into.
func (e *Engine) carryUncarried(ctx context.Context, key domain.RunID, found []UncarriedWork) (_ []UncarriedWork, carried *Carry, listed bool, err error) {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return found, nil, false, err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if errors.Is(err, ErrRepoNotFound) {
		return found, nil, false, nil
	}
	if err != nil {
		return found, nil, false, err
	}
	_, carried, err = e.carryCheckout(ctx, key, meta, repo, nil, false)
	if err != nil {
		return found, nil, false, fmt.Errorf("gitengine: carry the git work of session %s: %w", key, err)
	}
	if carried == nil {
		return found, nil, true, nil
	}
	return slices.DeleteFunc(found, func(w UncarriedWork) bool {
		return slices.Contains(carriedKinds, w.Kind)
	}), carried, true, nil
}

// recordUncarried writes found, and failure when the check failed or ran
// out of time, as the reason to keep key's checkout, or forgets the reason
// when both are empty.
func (e *Engine) recordUncarried(key domain.RunID, found []UncarriedWork, failure error) error {
	if err := e.forgetKeptCopy(key); err != nil {
		return err
	}
	var reasons []string
	switch {
	case errors.Is(failure, context.DeadlineExceeded):
		reasons = append(reasons, "the check for work a commit cannot carry did not finish in time: "+ReasonText(failure))
	case failure != nil:
		reasons = append(reasons, "the check for work a commit cannot carry did not run: "+ReasonText(failure))
	}
	for i, w := range found {
		if i == maxUncarriedShown {
			reasons = append(reasons, fmt.Sprintf("and %d more", len(found)-i))
			break
		}
		reasons = append(reasons, describeUncarried(w))
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	path := filepath.Join(store, uncarriedFile)
	if len(reasons) == 0 {
		if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: forget what session %s held: %w", key, err)
		}
		return nil
	}
	if err = os.MkdirAll(store, 0o700); err == nil {
		err = os.WriteFile(path, []byte(strings.Join(reasons, "; ")), 0o600)
	}
	if err != nil {
		return fmt.Errorf("gitengine: record what session %s holds that a commit cannot carry: %w", key, err)
	}
	return nil
}

// describeUncarried says what w is in words; its names, which the session
// wrote, are quoted.
func describeUncarried(w UncarriedWork) string {
	held := ""
	if validObjectID(w.Commit) {
		held = " at " + w.Commit + ", which no branch or tag of the workspace holds"
	}
	switch w.Kind {
	case uncarriedStash:
		return fmt.Sprintf("a stash (%q)%s", w.Name, held)
	case uncarriedBranch:
		return fmt.Sprintf("local branch %q%s", w.Name, held)
	case uncarriedWorktree:
		if held == "" {
			return fmt.Sprintf("linked worktree %q, whose HEAD cannot be read", w.Name)
		}
		return fmt.Sprintf("linked worktree %q%s", w.Name, held)
	case uncarriedDirtyWorktree:
		return fmt.Sprintf("linked worktree %q has uncommitted files", w.Name)
	case uncarriedOperation:
		return fmt.Sprintf("%q is in progress", w.Name)
	case uncarriedNestedCommits:
		return fmt.Sprintf("nested repository %q holds commits that are not on its remote: push them from a resumed session, or Discard the checkout", w.Name)
	case uncarriedNestedChanges:
		return fmt.Sprintf("nested repository %q holds uncommitted changes: commit and push them from a resumed session, or Discard the checkout", w.Name)
	case UncarriedCopy:
		if !guest.ValidCopyName(w.Name) {
			return "a working copy with a name no copy may have holds files or commits its checkout does not: from a resumed session, cloudfield-internal copy list names it; or Discard the checkout"
		}
		return fmt.Sprintf("working copy %q holds files or commits its checkout does not: from a resumed session, commit its files and run cloudfield-internal copy remove %q, which keeps its commits, or add --discard to drop the files; or Discard the checkout", w.Name, w.Name)
	}
	return fmt.Sprintf("%q %q%s", w.Kind, w.Name, held)
}

// keptMarks is why run's checkout must stay whatever its branch holds: a
// failed commit of its changes, or work a commit cannot carry.
func (e *Engine) keptMarks(run domain.RunID) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	failed, err := os.ReadFile(filepath.Join(store, commitRefusedFile))
	switch {
	case err == nil && len(failed) == 0:
		return errors.New("the server's commit of its changes was refused at the bound, so they are in its checkout alone")
	case err == nil:
		return fmt.Errorf("the server's commit of its changes failed, so they are in its checkout alone: %s", failed)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read the record of its failed commit: %w", err)
	}
	found, err := os.ReadFile(filepath.Join(store, uncarriedFile))
	switch {
	case err == nil:
		return fmt.Errorf("it holds work a commit cannot carry: %s", found)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read the record of what it holds: %w", err)
	}
	return nil
}

// forgetKeptMarks forgets why run's checkout was kept, as the session runs
// again or its checkout is discarded.
func (e *Engine) forgetKeptMarks(run domain.RunID) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	for _, name := range []string{commitRefusedFile, uncarriedFile, keptCopyFile} {
		if err = os.Remove(filepath.Join(store, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: forget why session %s kept its checkout: %w", run, err)
		}
	}
	return nil
}
