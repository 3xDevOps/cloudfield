package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// A directory is a cache only by the tag its own writer left in it
// (https://bford.info/cachedir/): no name says that nobody edited a file
// there.
const (
	unsavedIgnored  = "ignored file"
	unsavedHidden   = "file hidden from git status"
	unsavedRef      = "ref"
	unsavedWorktree = "linked worktree not checked"
	unsavedNested   = "nested repository not checked"

	maxIgnoredListing = 1 << 20
	// maxIgnoredKept bounds the names of the ignored paths of a session's
	// kept checkouts: they travel in the setup script of its next sandbox.
	maxIgnoredKept = 32 << 10
	// ignoredKeptFile, in a session's store, holds the ignored paths its
	// checkout is kept for, each ended by a NUL.
	ignoredKeptFile   = "ignored-kept"
	cacheTagFile      = "CACHEDIR.TAG"
	cacheTagSignature = "Signature: 8a477f597d28d172789f06886806bc55"
)

// ListUnsaved is ListUncarried for a checkout that goes with no commit made
// of it. It also lists what a commit would pass over in silence: ignored
// files outside tagged caches, files whose index entry hides their
// changes, refs beyond the branches at a commit HEAD does not reach, and
// the linked worktrees and nested repositories whose own ignored files
// nothing lists.
func (e *Engine) ListUnsaved(ctx context.Context, key domain.RunID) ([]UncarriedWork, error) {
	found, err := e.ListUncarried(ctx, key)
	if err != nil {
		return nil, err
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return nil, err
	}
	_, head, err := e.checkoutHEADRef(checkout)
	if err != nil {
		return nil, err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return nil, err
	}
	gitDir, err := e.openCheckoutGit(checkout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gitDir.Close() }()
	refs, err := checkoutRefsWithin(gitDir, "refs", maxCarryManifest/carriedRefBytes, []string{"heads", "stash", "remotes", "aether", strings.TrimPrefix(keptCopies, "refs/")})
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		if !e.isAncestor(ctx, store, refs[name], head) {
			found = append(found, UncarriedWork{Kind: unsavedRef, Name: name, Commit: refs[name]})
		}
	}
	worktrees, err := e.linkedWorktrees(checkout)
	if err != nil {
		return nil, err
	}
	for _, w := range worktrees {
		found = append(found, UncarriedWork{Kind: unsavedWorktree, Name: w.name})
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	call, release, err := e.checkoutGit(ctx, key, checkout)
	if err != nil {
		return nil, err
	}
	defer release()
	hidden, err := e.hiddenEntries(ctx, call, root)
	if err != nil {
		return nil, err
	}
	found = append(found, hidden...)
	gitlinks, err := e.indexGitlinks(ctx, call)
	if err != nil {
		return nil, err
	}
	for _, link := range gitlinks {
		if _, statErr := root.Lstat(link.path + "/.git"); !errors.Is(statErr, fs.ErrNotExist) {
			found = append(found, UncarriedWork{Kind: unsavedNested, Name: link.path})
		}
	}
	listed, over, err := e.runGitWith(ctx, call, nil, maxIgnoredListing, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, err
	}
	if over {
		return nil, fmt.Errorf("gitengine: the checkout has more than %d bytes of ignored paths", maxIgnoredListing)
	}
	for name := range strings.SplitSeq(listed, "\x00") {
		if name != "" && !inCache(root, name) {
			found = append(found, UncarriedWork{Kind: unsavedIgnored, Name: name})
		}
	}
	return found, ctx.Err()
}

// UnsavedFiles reports whether the checkout at dir, where git runs, holds
// files a commit of it passes over in silence: ignored ones outside tagged
// caches, and changes its index hides.
func UnsavedFiles(dir string, git func(args ...string) (string, error)) (bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	listed, err := git("ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return false, err
	}
	for name := range strings.SplitSeq(listed, "\x00") {
		if name != "" && !inCache(root, name) {
			return true, nil
		}
	}
	entries, err := git("ls-files", "-z", "-v")
	if err != nil {
		return false, err
	}
	for record := range strings.SplitSeq(entries, "\x00") {
		if _, hidden := hiddenEntry(root, record); hidden {
			return true, nil
		}
	}
	return false, nil
}

// hiddenEntry is the path of record, one of ls-files -v, and whether it is
// marked assume-unchanged, or skip-worktree with its file there.
func hiddenEntry(root *os.Root, record string) (name string, hidden bool) {
	tag, name, ok := strings.Cut(record, " ")
	if !ok || tag != "S" && tag == strings.ToUpper(tag) {
		return name, false
	}
	_, err := root.Lstat(name)
	return name, tag != "S" || !errors.Is(err, fs.ErrNotExist)
}

// inCache reports whether the ignored path name, which ends in / for a
// directory, is or lies in a tagged cache.
func inCache(root *os.Root, name string) bool {
	parts := strings.Split(name, "/")
	for i := range len(parts) - 1 {
		if cacheTagged(root, strings.Join(parts[:i+1], "/")) {
			return true
		}
	}
	return false
}

func cacheTagged(root *os.Root, dir string) bool {
	in, err := rootfs.OpenRoot(root, dir)
	if err != nil {
		return false
	}
	defer func() { _ = in.Close() }()
	info, err := in.Lstat(cacheTagFile)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := in.Open(cacheTagFile)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(cacheTagSignature))
	n, _ := f.Read(head)
	return string(head[:n]) == cacheTagSignature
}

// hiddenEntries lists the index entries marked assume-unchanged, and the
// ones marked skip-worktree whose file is there: git reads neither's file.
func (e *Engine) hiddenEntries(ctx context.Context, call gitCall, root *os.Root) ([]UncarriedWork, error) {
	cmd := e.gitCommand(ctx, call.view, slices.Concat(call.argv, []string{"ls-files", "-z", "-v"})...)
	cmd.Env = call.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("gitengine: git ls-files: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("gitengine: git ls-files: %w", err)
	}
	var found []UncarriedWork
	records := bufio.NewReader(stdout)
	for {
		record, readErr := records.ReadString(0)
		if len(found) <= maxUncarriedShown {
			if name, marked := hiddenEntry(root, strings.TrimSuffix(record, "\x00")); marked {
				found = append(found, UncarriedWork{Kind: unsavedHidden, Name: name})
			}
		}
		if readErr != nil {
			break
		}
	}
	if err = cmd.Wait(); err != nil {
		return nil, fmt.Errorf("gitengine: git ls-files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return found, nil
}

// UnsavedError is work of a checkout that no branch holds. Unsure is set
// when it is only a place that may hold some.
type UnsavedError struct {
	Reason string
	Unsure bool
}

func (u *UnsavedError) Error() string { return u.Reason }

func unsaved(format string, args ...any) error {
	return &UnsavedError{Reason: fmt.Sprintf(format, args...)}
}

// ProveSaved answers with the HEAD of each checkout of run, its own and
// each extra repository's in the row, only when all the work in every one
// is on a branch of its workspace repository already: the files and the
// index are HEAD's, HEAD is on run's branch or on parent's, and what
// ListUnsaved lists is on some branch or tag there. Files git ignores do
// not fail it: the answer names them, for KeepIgnored. It commits, publishes
// and saves nothing, and a check that cannot be made fails it. The caller
// holds the checkouts still for as long as the answer is to stand.
func (e *Engine) ProveSaved(ctx context.Context, run, parent *domain.Run) ([]domain.SavedCheckout, error) {
	repos := append([]domain.RunRepo{{Key: run.ID, WorkspaceID: run.WorkspaceID}}, run.Extras...)
	keys, err := e.extraKeys(run.ID, false)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if !slices.ContainsFunc(run.Extras, func(r domain.RunRepo) bool { return r.Key == key }) {
			return nil, fmt.Errorf("gitengine: unexpected checkout %s", key)
		}
	}
	above := append([]domain.RunRepo{{Branch: parent.Branch, WorkspaceID: parent.WorkspaceID}}, parent.Extras...)
	saved := make([]domain.SavedCheckout, 0, len(repos))
	size := 0
	for i, r := range repos {
		var parentBranch string
		if at := slices.IndexFunc(above, func(p domain.RunRepo) bool { return p.WorkspaceID == r.WorkspaceID }); at >= 0 {
			parentBranch = above[at].Branch
		}
		commit, ignored, proveErr := e.proveCheckout(ctx, r.Key, r.WorkspaceID, parentBranch)
		if proveErr != nil {
			if i > 0 {
				return nil, fmt.Errorf("repository %q: %w", r.Name, proveErr)
			}
			return nil, proveErr
		}
		saved = append(saved, domain.SavedCheckout{Key: r.Key, Workspace: r.WorkspaceID, Commit: commit, Ignored: ignored})
		for _, name := range ignored {
			size += len(name)
		}
	}
	if size > maxIgnoredKept {
		return nil, unsaved("the names of the paths git ignores in it come to %d bytes, and Cloudfield keeps at most %d for an ended session", size, maxIgnoredKept)
	}
	return saved, ctx.Err()
}

func (e *Engine) proveCheckout(ctx context.Context, key domain.RunID, ws domain.WorkspaceID, parentBranch string) (commit string, ignored []string, err error) {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return "", nil, err
	}
	if meta.Workspace != ws || meta.Spare {
		return "", nil, errors.New("gitengine: the checkout is not the session's")
	}
	if err = e.keptMarks(key); err != nil {
		return "", nil, unsaved("%s", ReasonText(err))
	}
	repo, tip, err := e.publishedTip(ctx, key, meta)
	if err != nil {
		return "", nil, err
	}
	stage, work, err := e.readUnsaved(ctx, key, meta)
	if err != nil {
		return "", nil, err
	}
	if !validObjectID(stage.Head) || !validObjectID(stage.Tree) {
		return "", nil, fmt.Errorf("%w: session %s staged %q on %q", ErrInvalidObjectID, key, stage.Tree, stage.Head)
	}
	if tip == "" {
		return "", nil, unsaved("branch %q is gone from the workspace's repository", meta.Branch)
	}
	if !e.isAncestor(ctx, repo, stage.Head, tip) {
		above := ""
		if parentBranch != "" {
			if above, err = e.refTip(ctx, repo, "refs/heads/"+parentBranch); err != nil {
				return "", nil, err
			}
		}
		if above == "" || !e.isAncestor(ctx, repo, stage.Head, above) {
			return "", nil, unsaved("commit %s is on neither branch %q nor the parent session's branch in the workspace's repository", stage.Head, meta.Branch)
		}
		if !e.isAncestor(ctx, repo, tip, stage.Head) {
			return "", nil, unsaved("branch %q moved to %s, which does not hold commit %s and does not lead to it", meta.Branch, tip, stage.Head)
		}
	}
	tree, err := e.git(ctx, repo, "--no-replace-objects", "rev-parse", "--verify", stage.Head+"^{tree}")
	if err != nil {
		return "", nil, err
	}
	switch {
	case stage.IndexError != "":
		return "", nil, unsaved("the index cannot be read as a tree: %s", stage.IndexError)
	case !validObjectID(stage.Index):
		return "", nil, guest.ErrGuestCheckOutdated
	case stage.Tree != tree:
		return "", nil, unsaved("it has files that are not committed")
	case stage.Index != tree:
		return "", nil, unsaved("it has staged changes that are not committed")
	}
	var reasons []string
	unsure := true
	for _, w := range work {
		if w.Kind == unsavedIgnored {
			ignored = append(ignored, w.Name)
			continue
		}
		if validObjectID(w.Commit) && len(w.Commit) == len(meta.Base) {
			held, heldErr := e.git(ctx, repo, "--no-replace-objects", "for-each-ref", "--count=1", "--format=%(refname)", "--contains", w.Commit, "refs/heads/", "refs/tags/")
			if heldErr == nil && held != "" {
				continue
			}
		}
		if len(reasons) == maxUncarriedShown {
			reasons = append(reasons, "and more")
			break
		}
		unsure = unsure && slices.Contains([]string{unsavedHidden, unsavedWorktree, unsavedNested}, w.Kind)
		reasons = append(reasons, describeUnsaved(w))
	}
	if len(reasons) > 0 {
		return "", nil, &UnsavedError{Reason: strings.Join(reasons, "; "), Unsure: unsure}
	}
	return stage.Head, ignored, nil
}

func (e *Engine) readUnsaved(ctx context.Context, key domain.RunID, meta runMeta) (stage guest.CommitStage, work []UncarriedWork, err error) {
	if !meta.VM {
		var before StagedBefore
		if stage.Tree, stage.Head, before, err = e.StageCommit(ctx, key); err != nil {
			return stage, nil, err
		}
		stage.Index, stage.IndexError = before.Tree, before.Problem
		work, err = e.ListUnsaved(ctx, key)
		return stage, work, err
	}
	g, err := e.vmGit(ctx, key)
	if err != nil {
		return stage, nil, err
	}
	if stage, err = g.StageCommit(ctx, string(key)); err != nil {
		return stage, nil, vmErr(err)
	}
	work, err = g.Unsaved(ctx, string(key))
	return stage, work, vmErr(err)
}

func describeUnsaved(w UncarriedWork) string {
	switch w.Kind {
	case unsavedHidden:
		return fmt.Sprintf("%q is marked in the index so that git shows no changes to it", w.Name)
	case unsavedRef:
		return fmt.Sprintf("ref %q at %s, which no branch or tag of the workspace holds", w.Name, w.Commit)
	case unsavedWorktree:
		return fmt.Sprintf("linked worktree %q was not checked", w.Name)
	case unsavedNested:
		return fmt.Sprintf("files git ignores in nested repository %q were not checked", w.Name)
	}
	return describeUncarried(w)
}

// KeepIgnored records, on disk, the ignored paths of each checkout of
// saved, so no cleanup removes that checkout once its session ended, and
// reads each record back. The files must be on disk first (SyncIgnored). StartDiffWatch and a discard forget them.
func (e *Engine) KeepIgnored(saved []domain.SavedCheckout) error {
	for _, c := range saved {
		if len(c.Ignored) == 0 {
			continue
		}
		store, err := e.snapshotStorePath(c.Key)
		if err == nil {
			err = os.MkdirAll(store, 0o700)
		}
		if err == nil {
			err = syncDir(filepath.Dir(store))
		}
		if err == nil {
			err = writeDurable(filepath.Join(store, ignoredKeptFile), []byte(strings.Join(c.Ignored, "\x00")+"\x00"))
		}
		var kept []string
		if err == nil {
			kept, err = e.IgnoredKept(c.Key)
		}
		if err == nil && !slices.Equal(kept, c.Ignored) {
			err = errors.New("the record reads back otherwise")
		}
		if err != nil {
			return fmt.Errorf("gitengine: record the ignored files session %s keeps: %w", c.Key, err)
		}
	}
	return nil
}

// ForgetReturn takes back what PinSaved and KeepIgnored recorded for saved,
// whose session did not end after all.
func (e *Engine) ForgetReturn(saved []domain.SavedCheckout) error {
	var errs []error
	for _, c := range saved {
		store, err := e.snapshotStorePath(c.Key)
		if err == nil {
			err = os.Remove(filepath.Join(store, ignoredKeptFile))
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("gitengine: forget the ignored files session %s kept: %w", c.Key, err))
		}
		errs = append(errs, e.forgetReturned(c.Key))
	}
	return errors.Join(errs...)
}

// IgnoredKept are the ignored paths KeepIgnored recorded for key's
// checkout, relative to it.
func (e *Engine) IgnoredKept(key domain.RunID) ([]string, error) {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(store, ignoredKeptFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the record of its ignored files: %w", err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), nil
}

func returnedRef(key domain.RunID) string { return "refs/aether/returned/" + string(key) }

// returnedFile, in a session's store, holds the commit its checkout was
// proven saved at, from before the session ended until it runs again. While
// it is there and the checkout is still at that commit, nothing moves a
// branch for it: another branch may hold the work, and the session's own may
// be ahead of the commit it was looking at.
const returnedFile = "returned"

// returnedCommit is what returnedFile holds for key, or "".
func (e *Engine) returnedCommit(key domain.RunID) (string, error) {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return "", err
	}
	commit, err := os.ReadFile(filepath.Join(store, returnedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("gitengine: read the commit session %s returned at: %w", key, err)
	}
	if !validObjectID(string(commit)) {
		return "", fmt.Errorf("%w: session %s returned at %q", ErrInvalidObjectID, key, commit)
	}
	return string(commit), nil
}

// atReturned reports whether key's checkout is still where it was proven
// saved. One whose VM does not run cannot have moved.
func (e *Engine) atReturned(ctx context.Context, key domain.RunID, meta runMeta, checkout string) (bool, error) {
	commit, err := e.returnedCommit(key)
	if commit == "" || err != nil {
		return false, err
	}
	head := ""
	if meta.VM {
		g, guestErr := e.vmGit(ctx, key)
		if guestErr == nil {
			head, guestErr = g.Head(ctx, string(key))
			guestErr = vmErr(guestErr)
		}
		if errors.Is(guestErr, guest.ErrVMNotRunning) {
			return true, nil
		}
		err = guestErr
	} else {
		head, err = e.checkoutHead(ctx, key, checkout)
	}
	return head == commit, err
}

// forgetReturned forgets where key returned, as its session runs again.
func (e *Engine) forgetReturned(key domain.RunID) error {
	store, err := e.snapshotStorePath(key)
	if err == nil {
		err = os.Remove(filepath.Join(store, returnedFile))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("gitengine: forget the commit session %s returned at: %w", key, err)
	}
	return nil
}

// PinSaved keeps each commit of saved in its workspace repository under a
// ref no client sees, so a branch that moves later does not lose it, and
// records it as where the session returned (returnedFile).
func (e *Engine) PinSaved(ctx context.Context, saved []domain.SavedCheckout) error {
	for _, c := range saved {
		repo, err := e.existingRepoPath(c.Workspace)
		if err != nil {
			return err
		}
		if _, err = e.git(ctx, repo, "update-ref", returnedRef(c.Key), c.Commit); err != nil {
			return fmt.Errorf("gitengine: keep commit %s of session %s: %w", c.Commit, c.Key, err)
		}
		store, err := e.snapshotStorePath(c.Key)
		if err == nil {
			err = os.MkdirAll(store, 0o700)
		}
		if err == nil {
			err = writeDurable(filepath.Join(store, returnedFile), []byte(c.Commit))
		}
		if err != nil {
			return fmt.Errorf("gitengine: record that session %s returned at %s: %w", c.Key, c.Commit, err)
		}
	}
	return nil
}

// FetchSaved copies the commit PinSaved kept for c into run into's checkout
// as ref, whatever became of the branch that held it.
func (e *Engine) FetchSaved(ctx context.Context, c domain.SavedCheckout, into domain.RunID, ref string) (string, error) {
	dst, err := e.readRunMeta(into)
	if err != nil {
		return "", err
	}
	if dst.Workspace != c.Workspace {
		return "", fmt.Errorf("gitengine: session %s is not in workspace %s", into, c.Workspace)
	}
	repo, err := e.existingRepoPath(c.Workspace)
	if err != nil {
		return "", err
	}
	kept, err := e.refTip(ctx, repo, returnedRef(c.Key))
	if err != nil {
		return "", err
	}
	if kept != c.Commit {
		return "", fmt.Errorf("gitengine: commit %s of session %s is no longer kept", c.Commit, c.Key)
	}
	return e.fetchCommit(ctx, repo, repo, c.Commit, returnedRef(c.Key), into, dst, ref)
}

// CheckSaved reports whether run can be opened again with the work of
// saved: each of its branches still holds the commit, or has not moved from
// behind it, as when only the parent's branch took the work, and then the
// next checkout starts at the commit. onBranch is false in that last case.
func (e *Engine) CheckSaved(ctx context.Context, run *domain.Run, saved []domain.SavedCheckout) (onBranch bool, err error) {
	repos := append([]domain.RunRepo{{Key: run.ID, WorkspaceID: run.WorkspaceID, Branch: run.Branch}}, run.Extras...)
	if len(repos) != len(saved) {
		return false, fmt.Errorf("the session has %d repositories, and %d were saved", len(repos), len(saved))
	}
	onBranch = true
	for _, c := range saved {
		at := slices.IndexFunc(repos, func(r domain.RunRepo) bool { return r.Key == c.Key && r.WorkspaceID == c.Workspace })
		if at < 0 {
			return false, fmt.Errorf("the session no longer has the repository of checkout %s", c.Key)
		}
		repo, err := e.existingRepoPath(c.Workspace)
		if err != nil {
			return false, err
		}
		tip, err := e.refTip(ctx, repo, "refs/heads/"+repos[at].Branch)
		if err != nil {
			return false, err
		}
		if tip == "" {
			return false, fmt.Errorf("branch %q, which held its work at %s, is gone", repos[at].Branch, c.Commit)
		}
		if e.isAncestor(ctx, repo, c.Commit, tip) {
			continue
		}
		returned, err := e.returnedCommit(c.Key)
		if err != nil {
			return false, err
		}
		if returned != c.Commit || !e.isAncestor(ctx, repo, tip, c.Commit) {
			return false, fmt.Errorf("branch %q moved to %s, which does not hold its work at %s", repos[at].Branch, tip, c.Commit)
		}
		onBranch = false
	}
	return onBranch, nil
}
