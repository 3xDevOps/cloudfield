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
)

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
// each local branch other than HEAD's and each linked worktree at a commit
// HEAD does not reach, each linked worktree inside the checkout whose files
// differ from its HEAD, each merge, rebase, cherry-pick or revert in
// progress, and what each repository present at a gitlink path of its
// index holds that a commit, which records it as a commit id only, cannot
// carry (nestedWork). Refs and records are read as inert data.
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
		if name, ok := strings.CutPrefix(fields[1], root+"/"); ok {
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
	return refs, looseRefs(dir, root, "", &seen, refs)
}

// looseRefs adds the loose refs under dir, root/prefix in the git folder,
// named from prefix, to refs. seen counts the entries read, which
// maxUncarriedRefs bounds.
func looseRefs(dir *os.Root, root, prefix string, seen *int, refs map[string]string) error {
	list, err := dir.Open(".")
	if err != nil {
		return fmt.Errorf("gitengine: list checkout %s/%s: %w", root, prefix, err)
	}
	entries, err := list.ReadDir(maxUncarriedRefs + 1)
	_ = list.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("gitengine: list checkout %s/%s: %w", root, prefix, err)
	}
	for _, entry := range entries {
		*seen++
		if *seen > maxUncarriedRefs {
			return fmt.Errorf("gitengine: the checkout has more than %d entries under %s", maxUncarriedRefs, root)
		}
		name := prefix + entry.Name()
		switch {
		case entry.IsDir():
			sub, openErr := rootfs.OpenRoot(dir, entry.Name())
			if openErr != nil {
				return fmt.Errorf("gitengine: open checkout %s/%s: %w", root, name, openErr)
			}
			err = looseRefs(sub, root, name+"/", seen, refs)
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

// CheckUncarried records, in the store of run's checkout and of each of its
// extra repositories, what the checkout holds that a commit of it cannot
// carry and the workspace has not saved, for RemoveRunCheckout to keep
// the checkout; it clears the record of a checkout that holds
// nothing more. A checkout in a VM is listed by its guest, so the VM must
// run; one whose VM the runtime no longer has is left as it is. A check
// that cannot run is recorded as the reason to keep the checkout and
// returned: guest.ErrGuestCheckOutdated for a guest older than the check,
// and ctx's error, around git's, for one ctx ended.
func (e *Engine) CheckUncarried(ctx context.Context, run domain.RunID) error {
	one := func(key domain.RunID) error {
		found, checked, err := e.uncarried(ctx, key)
		if !checked {
			return err
		}
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("%w: %w", ctx.Err(), err)
		}
		return errors.Join(err, e.recordUncarried(key, found, err))
	}
	return errors.Join(one(run), e.eachExtra(run, false, one))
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
	if meta.VM {
		var g *guest.Git
		g, err = e.vmGit(ctx, key)
		if errors.Is(err, guest.ErrVMNotRunning) && errors.Is(err, runtime.ErrNotFound) {
			return nil, false, nil
		}
		if err == nil {
			found, err = g.Uncarried(ctx, string(key))
			err = vmErr(err)
		}
	} else {
		found, err = e.ListUncarried(ctx, key)
	}
	if err != nil {
		return nil, true, err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if errors.Is(err, ErrRepoNotFound) {
		return found, true, nil
	} else if err != nil {
		return nil, true, err
	}
	found = slices.DeleteFunc(found, func(w UncarriedWork) bool {
		if !validObjectID(w.Commit) {
			return false
		}
		refs := []string{"--no-replace-objects", "for-each-ref", "--count=1", "--format=%(refname)", "--contains", w.Commit, "refs/heads/", "refs/tags/"}
		if w.Kind == uncarriedBranch {
			refs = append(refs, landedRef(key, w.Commit))
		}
		held, _ := e.git(ctx, repo, refs...)
		return held != ""
	})
	found, err = e.saveLandedBranches(ctx, key, meta, repo, found)
	return found, true, err
}

func landedRef(key domain.RunID, tip string) string {
	run, _ := domain.ParentRun(key)
	return "refs/aether/landed/" + string(run) + "/" + tip
}

// Switching branches in a checkout moves the workspace session branch to
// the new HEAD. After a squash the old tip is on neither branch. Only the
// server's own publish log can establish that this exact tip was published;
// neither a local branch name nor the session's close outcome can.
func (e *Engine) saveLandedBranches(ctx context.Context, key domain.RunID, meta runMeta, repo string, found []UncarriedWork) ([]UncarriedWork, error) {
	// A candidate becomes safe to drop only when the pin transaction succeeds.
	candidates := make(map[string]bool)
	for _, w := range found {
		if w.Kind == uncarriedBranch && validObjectID(w.Commit) {
			candidates[w.Commit] = false
		}
	}
	if len(candidates) == 0 {
		return found, nil
	}
	base, err := workspaceBranchRef(meta.BaseBranch)
	if err != nil {
		return found, nil
	}
	at := readRefBestEffort(ctx, e, repo, base)
	if at == "" {
		return found, nil
	}
	log, err := e.git(ctx, repo, "--no-replace-objects", "reflog", "show", "-n", "1024", "--format=%H %gs", "refs/heads/"+meta.Branch, "--")
	if err != nil {
		if exists, refErr := e.branchExists(ctx, repo, meta.Branch); refErr == nil && !exists {
			return found, nil
		}
		return found, err
	}
	var saved []string
	for line := range strings.SplitSeq(log, "\n") {
		id, message, _ := strings.Cut(line, " ")
		if matched, ok := candidates[id]; !ok || matched || message != publishMessage(key) {
			continue
		}
		// The close check's cache may predate a rewrite of the base.
		landed, _, mergeErr := e.landedSince(ctx, repo, at, id, "", false)
		if mergeErr != nil {
			return found, mergeErr
		}
		if landed {
			candidates[id] = true
			saved = append(saved, id)
		} else {
			delete(candidates, id)
		}
	}
	if len(saved) == 0 {
		return found, nil
	}
	// Keep the original commits as well as the merged changes. The reflog
	// expires, and the evidence prune can run between the walk and this pin.
	release, err := e.fenceRepo(ctx, repo)
	if err != nil {
		return found, err
	}
	defer release()
	args := append([]string{"--no-replace-objects", "rev-list", "--objects", "--quiet"}, saved...)
	if _, err = e.git(ctx, repo, append(args, "--not", "--branches", "--tags")...); err != nil {
		return found, err
	}
	lines := []string{"verify " + base + " " + at}
	for _, tip := range saved {
		lines = append(lines, "update "+landedRef(key, tip)+" "+tip)
	}
	if err = e.updateRefs(ctx, repo, "", lines...); err != nil {
		return found, fmt.Errorf("gitengine: save the session's earlier commits: %w", err)
	}
	return slices.DeleteFunc(found, func(w UncarriedWork) bool {
		return w.Kind == uncarriedBranch && candidates[w.Commit]
	}), nil
}

// recordUncarried writes found, and failure when the check failed or ran
// out of time, as the reason to keep key's checkout, or forgets the reason
// when both are empty.
func (e *Engine) recordUncarried(key domain.RunID, found []UncarriedWork, failure error) error {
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
	for _, name := range []string{commitRefusedFile, uncarriedFile} {
		if err = os.Remove(filepath.Join(store, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: forget why session %s kept its checkout: %w", run, err)
		}
	}
	return nil
}
