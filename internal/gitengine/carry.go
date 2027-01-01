package gitengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// carriedRef is one name a checkout gave an object.
type carriedRef struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// carryManifest is the git work of one checkout that a commit of its files
// does not hold. Refs are named below refs/, without the stash, the
// workspace's remote-tracking refs, the server's own bookkeeping and what
// the workspace repository holds under the same name. Stashes are newest
// first. Worktrees are named by their records, and Operations by the file
// that holds each head. Staged is the tree of the index as the last commit
// of the checkout's files found it, when the commit's tree is another.
type carryManifest struct {
	Run        domain.RunID `json:"run"`
	Base       string       `json:"base"`
	Head       carriedRef   `json:"head"`
	Refs       []carriedRef `json:"refs,omitempty"`
	Stashes    []string     `json:"stashes,omitempty"`
	Worktrees  []carriedRef `json:"worktrees,omitempty"`
	Operations []carriedRef `json:"operations,omitempty"`
	Staged     string       `json:"staged,omitempty"`
	// WorktreeStaged is, by linked worktree, the tree of its own index
	// when the commit made of its files holds another.
	WorktreeStaged []carriedRef `json:"worktree_staged,omitempty"`
	// Capture is the stopped sandbox a capture listed this work in. Such a
	// manifest is written even for a checkout at its fork point.
	Capture *artifact.Capture `json:"capture,omitempty"`
}

const (
	// carryPins, in a session's private archive, holds one ref per object
	// a carry names, under the carry's digest.
	carryPins = "refs/cloudfield/carry/"
	// carriedRoot, in a checkout, holds what a restore could not put back
	// under its own name, below the start of the carry's digest: what an
	// earlier restore left there is carried again under its own name.
	carriedRoot = "refs/carried/"
	// carryLatest names the digest of the checkout's newest verified carry.
	carryLatest = "latest"
	// maxCarryManifest bounds a manifest, and with it the names one listing
	// reads: a count of refs alone refuses no carry.
	maxCarryManifest = guest.MaxCarryListingBytes
	// maxVMCarryManifest bounds the manifest of a checkout in a VM, whose
	// restore sends every ref in one message to the guest.
	maxVMCarryManifest = 2 << 20
	// Each entry in the stash reflog needs a separate git stash store.
	maxCarryStashes = 256
	// carriedRefBytes is the least a manifest spends on one ref.
	carriedRefBytes      = 64
	maxOperationHeadFile = 64 << 10
)

// operationHeads are the files of a git folder that name the commits of a
// merge, rebase, cherry-pick or revert in progress.
var operationHeads = []string{
	"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD",
	"rebase-merge/orig-head", "rebase-merge/onto", "rebase-merge/stopped-sha",
	"rebase-apply/orig-head", "rebase-apply/onto", "rebase-apply/original-commit",
	"MERGE_AUTOSTASH", "rebase-merge/autostash", "rebase-apply/autostash",
}

// empty reports a checkout at its fork point with nothing else: a HEAD the
// session moved is carried even alone, since its branch in the workspace
// repository can be deleted.
func (m carryManifest) empty() bool {
	return len(m.Refs)+len(m.Stashes)+len(m.Worktrees)+len(m.Operations) == 0 && m.Staged == "" && m.Head.ID == m.Base && m.Capture == nil
}

// ids are the objects m names, each once, in the manifest's order.
func (m carryManifest) ids() []string {
	ids := []string{m.Head.ID}
	for _, refs := range [][]carriedRef{m.Refs, m.Worktrees, m.Operations, m.WorktreeStaged} {
		for _, r := range refs {
			ids = append(ids, r.ID)
		}
	}
	ids = append(ids, m.Stashes...)
	if m.Staged != "" {
		ids = append(ids, m.Staged)
	}
	seen := make(map[string]bool, len(ids))
	return slices.DeleteFunc(ids, func(id string) bool {
		dup := seen[id]
		seen[id] = true
		return dup
	})
}

// carriableName reports whether name can be written back as part of a ref
// name: what git check-ref-format takes, read strictly.
func carriableName(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.HasSuffix(name, "/") || strings.Contains(name, "@{") || strings.Contains(name, "..") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "@" || part[0] == '.' || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r < 0x21 || r == 0x7f || strings.ContainsRune("~^:?*[\\", r)
	})
}

// carryDir is where archive keeps key's manifests.
func carryDir(archive string, key domain.RunID) string {
	return filepath.Join(archive, "carry", string(key))
}

// Carry names a verified carry of one checkout: the SHA-256 of its manifest
// and the bytes it added to the session's archive, pack and manifest.
type Carry struct {
	Digest string
	Size   int64
}

// ListCarry reads, as inert data, the git work of key's checkout, a folder
// on this machine: in a session VM, its git service answers the guest's
// Carry call with it.
func (e *Engine) ListCarry(ctx context.Context, key domain.RunID) (guest.CarryListing, error) {
	var l guest.CarryListing
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return l, err
	}
	gitDir, err := e.openCheckoutGit(checkout)
	if err != nil {
		return l, err
	}
	defer func() { _ = gitDir.Close() }()
	if l.HeadRef, l.Head, err = resolveHEAD(func(name string, limit int64) ([]byte, error) {
		return readGitFile(gitDir, name, limit)
	}); err != nil {
		return l, err
	}
	refs, err := checkoutRefsWithin(gitDir, "refs", maxCarryManifest/carriedRefBytes, carrySkipped)
	if err != nil {
		return l, err
	}
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		l.Refs = append(l.Refs, guest.CarriedRef{Name: name, ID: refs[name]})
	}
	stashes, err := checkoutStashes(gitDir)
	if err != nil {
		return l, err
	}
	for _, s := range stashes {
		l.Stashes = append(l.Stashes, s.Commit)
	}
	if l.Operations, err = operationHeadsIn(gitDir, ""); err != nil {
		return l, err
	}
	worktrees, err := e.linkedWorktrees(checkout)
	if err != nil {
		return l, err
	}
	for _, w := range worktrees {
		admin := "worktrees/" + w.name + "/"
		if _, statErr := gitDir.Lstat(admin + "HEAD"); errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		_, head, headErr := resolveHEAD(worktreeGitReader(gitDir, admin))
		if headErr != nil {
			return l, fmt.Errorf("gitengine: read linked worktree %q of session %s: %w", w.name, key, headErr)
		}
		commit, staged := head, ""
		if w.dir != "" {
			if commit, staged, err = e.commitLinkedWorktree(ctx, key, checkout, gitDir, admin, w.dir, head); err != nil {
				return l, fmt.Errorf("gitengine: carry linked worktree %s of session %s: %w", w.dir, key, err)
			}
		}
		l.Worktrees = append(l.Worktrees, guest.CarriedRef{Name: w.name, ID: commit})
		if staged != "" {
			l.Staged = append(l.Staged, guest.CarriedRef{Name: w.name, ID: staged})
		}
		ops, opsErr := operationHeadsIn(gitDir, admin)
		if opsErr != nil {
			return l, opsErr
		}
		l.Operations = append(l.Operations, ops...)
	}
	return l, nil
}

// commitLinkedWorktree makes, in key's snapshot store, an unsigned commit on
// head of the files of the linked worktree in dir of checkout, whose record
// in gitDir is admin, and returns it, or head when the files are head's.
// staged is the tree of the worktree's own index when the files' tree is
// another. An index git cannot write as a tree fails it. The same files
// make the same commit: it is dated as head is.
func (e *Engine) commitLinkedWorktree(ctx context.Context, key domain.RunID, checkout string, gitDir *os.Root, admin, dir, head string) (commit, staged string, err error) {
	// Without a view, git could follow a worktree directory replaced
	// between the listing and staging. Keep the original checkout.
	if e.view == nil {
		return "", "", errors.New("carrying files of a linked worktree requires git-view")
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return "", "", err
	}
	if err = e.untilChecked(ctx, key, func() error {
		_, readerErr := e.scratchObjects(ctx, store, checkout, key)
		return readerErr
	}); err != nil {
		return "", "", err
	}
	if err = e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return "", "", err
	}
	scratch, err := e.scratchBeside(key, "worktree-commit")
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if err = e.ensureScratchGitDir(ctx, scratch, checkout); err != nil {
		return "", "", err
	}
	if _, err = borrowObjects(scratch, filepath.Join(store, "objects"), key); err != nil {
		return "", "", err
	}
	index := filepath.Join(scratch, "index")
	call, err := e.worktreeGit(ctx, checkout, scratch, index, filepath.Join(scratch, "objects"))
	if err != nil {
		return "", "", err
	}
	// The checkout's hardened git, with the worktree, a folder of the
	// checkout, as its work tree.
	run := func(limit int, args ...string) (string, error) {
		out, _, runErr := e.runGitWith(ctx, call, nil, limit, append([]string{"--work-tree", filepath.Join(checkout, dir)}, args...)...)
		return strings.TrimSpace(out), runErr
	}
	data, mtime, err := readIndexFile(gitDir, checkout, admin+"index")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		_, err = run(0, "read-tree", head)
	case err == nil:
		err = writeIndexCopy(checkoutIndex{data: data, mtime: mtime}, index)
	}
	if err != nil {
		return "", "", err
	}
	if staged, err = run(256, "write-tree"); err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrStagingUnkept, err)
	}
	if _, err = run(0, "add", "-A"); err != nil {
		return "", "", err
	}
	files, err := run(256, "write-tree")
	if err != nil {
		return "", "", err
	}
	headTree, err := run(256, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", "", err
	}
	commit = head
	var wants []string
	if files != headTree {
		date, dateErr := run(64, "show", "-s", "--format=%ct", head)
		if dateErr != nil {
			return "", "", dateErr
		}
		env := append(e.gitEnv(),
			"GIT_AUTHOR_NAME="+committerName, "GIT_AUTHOR_EMAIL="+committerEmail, "GIT_AUTHOR_DATE=@"+date+" +0000",
			"GIT_COMMITTER_NAME="+committerName, "GIT_COMMITTER_EMAIL="+committerEmail, "GIT_COMMITTER_DATE=@"+date+" +0000",
		)
		if commit, err = e.gitInput(ctx, scratch, env, []byte("wip: linked worktree "+dir+"\n"), "commit-tree", files, "-p", head); err != nil {
			return "", "", err
		}
		wants = append(wants, commit)
	}
	if staged == files {
		staged = ""
	} else {
		wants = append(wants, staged)
	}
	if len(wants) > 0 {
		err = e.sendObjects(ctx, scratch, store, wants, []string{head})
	}
	return commit, staged, err
}

// Working copies leave their own refs under the server's namespace.
// The stash is carried separately in order.
func carrySkipped(name string, dir bool) bool {
	ref := "refs/" + name
	if dir && (name == "cloudfield" || ref == keptCopies) {
		return false
	}
	return under(name, []string{"stash", "remotes/origin", "cloudfield"}) && !strings.HasPrefix(ref, keptCopies+"/")
}

// operationHeadsIn reads the heads of the operations in progress in the git
// folder dir of gitDir, each named by its file.
func operationHeadsIn(gitDir *os.Root, dir string) ([]guest.CarriedRef, error) {
	var heads []guest.CarriedRef
	for _, file := range operationHeads {
		data, err := readGitFile(gitDir, dir+file, maxOperationHeadFile)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for id := range strings.FieldsSeq(string(data)) {
			if validObjectID(id) {
				heads = append(heads, guest.CarriedRef{Name: dir + file, ID: id})
			}
		}
	}
	return heads, nil
}

// manifestOf makes key's manifest of l, a listing that a session VM may
// have sent: every id must be one, and every name one that can be written
// back. held are the refs of the workspace repository by full name, which
// the manifest leaves out when the checkout has them at the same object.
func manifestOf(key domain.RunID, base string, held map[string]string, l guest.CarryListing) (carryManifest, error) {
	m := carryManifest{Run: key, Base: base, Head: carriedRef{l.HeadRef, l.Head}}
	refuse := func(what, name string) (carryManifest, error) {
		return m, fmt.Errorf("gitengine: session %s has %s that cannot be carried: %q", key, what, name)
	}
	branch := strings.HasPrefix(l.HeadRef, "refs/heads/") && carriableName(l.HeadRef)
	if !validObjectID(l.Head) || l.HeadRef != "HEAD" && !branch {
		return refuse("a HEAD", l.HeadRef)
	}
	seen := make(map[string]bool, len(l.Refs))
	for _, r := range l.Refs {
		if carrySkipped(r.Name, false) {
			continue
		}
		if !carriableName(r.Name) || !validObjectID(r.ID) || seen[r.Name] {
			return refuse("a ref", r.Name)
		}
		seen[r.Name] = true
		if held["refs/"+r.Name] != r.ID {
			m.Refs = append(m.Refs, carriedRef{r.Name, r.ID})
		}
	}
	slices.SortFunc(m.Refs, func(a, b carriedRef) int { return strings.Compare(a.Name, b.Name) })
	if len(l.Stashes) > maxCarryStashes {
		return m, fmt.Errorf("gitengine: session %s has more than %d stash entries", key, maxCarryStashes)
	}
	for _, id := range l.Stashes {
		if !validObjectID(id) {
			return refuse("a stash", id)
		}
		m.Stashes = append(m.Stashes, id)
	}
	for _, w := range l.Worktrees {
		if !carriableName(w.Name) || strings.Contains(w.Name, "/") || !validObjectID(w.ID) {
			return refuse("a linked worktree", w.Name)
		}
		m.Worktrees = append(m.Worktrees, carriedRef{w.Name, w.ID})
	}
	for _, w := range l.Staged {
		if !carriableName(w.Name) || strings.Contains(w.Name, "/") || !validObjectID(w.ID) {
			return refuse("a linked worktree's staging", w.Name)
		}
		m.WorktreeStaged = append(m.WorktreeStaged, carriedRef{w.Name, w.ID})
	}
	for _, op := range l.Operations {
		file := op.Name
		if rest, inWorktree := strings.CutPrefix(file, "worktrees/"); inWorktree {
			var worktree string
			worktree, file, _ = strings.Cut(rest, "/")
			if !carriableName(worktree) {
				return refuse("an operation in progress", op.Name)
			}
		}
		if !slices.Contains(operationHeads, file) || !validObjectID(op.ID) {
			return refuse("an operation in progress", op.Name)
		}
		m.Operations = append(m.Operations, carriedRef{op.Name, op.ID})
	}
	return m, nil
}

// carryCheckout copies the git work of key's checkout that a commit does
// not hold into the session's private archive beside repo, and makes it
// the checkout's carry once a reader that borrows only the archive resolves
// every object it names. A checkout in a VM is listed by its guest. A
// checkout with no such work, still at its fork point, forgets its carry,
// and nil is returned. A capture is bound into the manifest it returns.
// Nothing a carry holds enters repo under any ref.
func (e *Engine) carryCheckout(ctx context.Context, key domain.RunID, meta runMeta, repo string, capture *artifact.Capture, transfer *captureTransfer) (carryManifest, *Carry, error) {
	run, _ := domain.ParentRun(key)
	archive := savedRepo(repo, run)
	dir := carryDir(archive, key)
	list := func() (carryManifest, error) {
		var listing guest.CarryListing
		var err error
		if meta.VM {
			g, guestErr := e.vmGit(ctx, key)
			if guestErr != nil {
				return carryManifest{}, guestErr
			}
			listing, err = g.Carry(ctx, string(key))
			err = vmErr(err)
		} else {
			listing, err = e.ListCarry(ctx, key)
		}
		if err != nil {
			return carryManifest{}, err
		}
		held, err := e.repoRefs(ctx, repo)
		if err != nil {
			return carryManifest{}, err
		}
		m, err := manifestOf(key, meta.Base, held, listing)
		m.Capture = capture
		if m.Staged = meta.Staged; err == nil && m.Staged != "" && !validObjectID(m.Staged) {
			err = fmt.Errorf("gitengine: session %s staged %q, not a tree", key, m.Staged)
		}
		return m, err
	}
	m, err := list()
	if err != nil {
		return carryManifest{}, nil, err
	}
	if m.empty() {
		// With nothing of its own, the session's next checkout still needs
		// its fork point after the workspace's branches moved off it.
		if validObjectID(meta.Base) {
			lock := e.repoLock(meta.Workspace)
			lock.RLock()
			_, err = e.git(ctx, repo, "update-ref", savedBaseRef(run, meta.Base), meta.Base)
			lock.RUnlock()
			if err != nil {
				return carryManifest{}, nil, fmt.Errorf("gitengine: keep the fork point of session %s: %w", key, err)
			}
		}
		return carryManifest{}, nil, e.pruneCarries(ctx, archive, key)
	}
	data, err := json.Marshal(m)
	if err != nil {
		return carryManifest{}, nil, err
	}
	limit := maxCarryManifest
	if meta.VM {
		limit = maxVMCarryManifest
	}
	if len(data) > limit {
		return carryManifest{}, nil, fmt.Errorf("gitengine: the git work of session %s lists more than %d bytes of names", key, limit)
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	bound, err := e.carryBound(ctx, repo, meta)
	if err != nil {
		return carryManifest{}, nil, err
	}
	lock := e.repoLock(meta.Workspace)
	lock.RLock()
	defer lock.RUnlock()
	if err = e.openSavedRepo(ctx, key, run, meta, repo, archive); err != nil {
		return carryManifest{}, nil, err
	}
	// What the archive already holds of this session is left out of the
	// pack, as the fork point is.
	haves := []string{meta.Base}
	saved, err := e.git(ctx, archive, "for-each-ref", "--format=%(objectname) %(objecttype)", savedRoot)
	if err != nil {
		return carryManifest{}, nil, err
	}
	for line := range strings.SplitSeq(saved, "\n") {
		if id, kind, _ := strings.Cut(line, " "); kind == "commit" && !slices.Contains(haves, id) {
			haves = append(haves, id)
		}
	}
	ids := m.ids()
	packed, err := e.saveBranchPack(ctx, key, meta, archive, ids, haves, bound, false, transfer)
	if err != nil {
		return carryManifest{}, nil, err
	}
	var pins strings.Builder
	for i, id := range ids {
		pins.WriteString("update " + carryPrefix(key) + digest + "/" + strconv.Itoa(i) + "\x00" + id + "\x00\x00")
	}
	if _, err = e.gitInput(ctx, archive, e.gitEnv(), []byte(pins.String()), "update-ref", "--stdin", "-z"); err != nil {
		return carryManifest{}, nil, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return carryManifest{}, nil, err
	}
	if err = writeDurable(filepath.Join(dir, digest+".json"), data); err != nil {
		return carryManifest{}, nil, err
	}
	if _, err = e.verifiedCarry(ctx, key, archive, digest); err != nil {
		return carryManifest{}, nil, err
	}
	if capture == nil || !capture.Live {
		// The pack can take long enough for the session's processes to move
		// a ref or leave more work. Never retire the checkout on the earlier
		// listing.
		again, listErr := list()
		if listErr != nil {
			return carryManifest{}, nil, listErr
		}
		if after, marshalErr := json.Marshal(again); marshalErr != nil || string(after) != string(data) {
			return carryManifest{}, nil, errors.New("gitengine: the checkout changed while its git work was carried")
		}
	}
	settled := []string{dir}
	if len(ids) > 0 {
		settled = append(settled, pinsPath(archive, carryPrefix(key)+digest))
	}
	if err = e.syncUnder(archive, settled...); err != nil {
		return carryManifest{}, nil, err
	}
	carried := &Carry{Digest: digest, Size: packed + int64(len(data))}
	if capture != nil {
		// The capture makes this carry current with itself, so one that
		// fails leaves the carry before it in place.
		return m, carried, nil
	}
	if err = writeDurable(filepath.Join(dir, carryLatest), []byte(digest)); err != nil {
		return carryManifest{}, nil, err
	}
	if err = e.pruneArchive(ctx, archive, carryPrefix(key), dir, digest); err != nil {
		return carryManifest{}, nil, err
	}
	return m, carried, nil
}

func carryPrefix(key domain.RunID) string {
	return carryPins + string(key) + "/"
}

// carryBound is the most one pack into a session's archive beside repo may
// hold.
func (e *Engine) carryBound(ctx context.Context, repo string, meta runMeta) (int64, error) {
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if meta.VM {
		bound = min(bound, maxVMHistoryBytes)
	}
	return bound, err
}

// pruneCarries drops every carry and capture of key from archive.
func (e *Engine) pruneCarries(ctx context.Context, archive string, key domain.RunID) error {
	return errors.Join(
		e.pruneArchive(ctx, archive, carryPrefix(key), carryDir(archive, key)),
		e.pruneArchive(ctx, archive, capturePrefix(key), captureDir(archive, key)),
	)
}

// pruneArchive drops, from the manifests in dir and the pins under prefix
// in archive, all but those of the digests keep, including pins left by
// interrupted writes. A session's saved branches have their own namespace.
func (e *Engine) pruneArchive(ctx context.Context, archive, prefix, dir string, keep ...string) error {
	if _, err := os.Stat(archive); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	refs, err := e.git(ctx, archive, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return err
	}
	var deletes []string
	for ref := range strings.SplitSeq(refs, "\n") {
		if digest, _, _ := strings.Cut(strings.TrimPrefix(ref, prefix), "/"); strings.HasPrefix(ref, prefix) && !slices.Contains(keep, digest) {
			deletes = append(deletes, "delete "+ref)
		}
	}
	if len(keep) == 0 {
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
	} else {
		files, readErr := os.ReadDir(dir)
		if readErr != nil {
			return readErr
		}
		for _, file := range files {
			if file.Name() != carryLatest && file.Name() != capturePartial && !slices.Contains(keep, strings.TrimSuffix(file.Name(), ".json")) {
				if err = os.Remove(filepath.Join(dir, file.Name())); err != nil {
					return err
				}
			}
		}
	}
	if len(deletes) == 0 {
		return nil
	}
	return e.updateRefs(ctx, archive, "", deletes...)
}

// syncUnder returns once each of paths, with every file and folder below
// it, and each folder from it up to root, is on disk. git itself syncs no
// folder, so a pin or pack it reported written can be gone after a crash.
func (e *Engine) syncUnder(root string, paths ...string) error {
	done := map[string]bool{}
	flush := func(path string) error {
		if done[path] {
			return nil
		}
		done[path] = true
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = f.Sync()
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil && e.synced != nil {
			err = e.synced(path)
		}
		return err
	}
	for _, path := range paths {
		err := filepath.WalkDir(path, func(at string, _ fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			return flush(at)
		})
		if err != nil {
			return err
		}
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			if err = flush(dir); err != nil {
				return err
			}
			if dir == root || dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return nil
}

// pinsPath is where archive keeps the loose refs under prefix.
func pinsPath(archive, prefix string) string {
	return filepath.Join(archive, filepath.FromSlash(prefix))
}

// pruneUnissued drops from archive the manifests in dir and pins under
// prefix that no finished carry or capture made current, but for also.
func (e *Engine) pruneUnissued(ctx context.Context, archive, prefix, dir string, also ...string) error {
	latest, err := os.ReadFile(filepath.Join(dir, carryLatest))
	if errors.Is(err, fs.ErrNotExist) && len(also) == 0 {
		return e.pruneArchive(ctx, archive, prefix, dir)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return e.pruneArchive(ctx, archive, prefix, dir, append(also, string(latest))...)
}

// writeDurable replaces path with data and returns once both the file and
// its name are on disk.
func writeDurable(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

// repoRefs are the branches and tags of repo by full name.
func (e *Engine) repoRefs(ctx context.Context, repo string) (map[string]string, error) {
	out, err := e.git(ctx, repo, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/", "refs/tags/")
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string)
	for line := range strings.SplitSeq(out, "\n") {
		if id, name, ok := strings.Cut(line, " "); ok {
			refs[name] = id
		}
	}
	return refs, nil
}

func (e *Engine) pinnedCarry(ctx context.Context, key domain.RunID, archive, digest string) (carryManifest, error) {
	var m carryManifest
	fail := func(err error) (carryManifest, error) {
		return m, fmt.Errorf("gitengine: verify the carry %s of session %s: %w", digest, key, err)
	}
	data, err := os.ReadFile(filepath.Join(carryDir(archive, key), digest+".json"))
	if err != nil {
		return fail(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return fail(errors.New("its manifest does not hash to its digest"))
	}
	if err = json.Unmarshal(data, &m); err != nil {
		return fail(err)
	}
	if m.Run != key {
		return fail(fmt.Errorf("its manifest is of session %s", m.Run))
	}
	ids := m.ids()
	pinned, err := e.git(ctx, archive, "for-each-ref", "--format=%(objectname) %(refname)", carryPrefix(key)+digest+"/")
	if err != nil {
		return fail(err)
	}
	pins := make(map[string]string, len(ids))
	for line := range strings.SplitSeq(pinned, "\n") {
		if id, name, ok := strings.Cut(line, " "); ok {
			pins[name] = id
		}
	}
	for i, id := range ids {
		if !validObjectID(id) || pins[carryPrefix(key)+digest+"/"+strconv.Itoa(i)] != id {
			return fail(fmt.Errorf("the archive does not hold object %q under the carry", id))
		}
	}
	return m, nil
}

// verifiedCarry checks both the pins and the graph down to the fork point
// using a new reader which borrows the archive alone.
func (e *Engine) verifiedCarry(ctx context.Context, key domain.RunID, archive, digest string) (carryManifest, error) {
	m, err := e.pinnedCarry(ctx, key, archive, digest)
	if err != nil {
		return m, err
	}
	fail := func(err error) (carryManifest, error) {
		return m, fmt.Errorf("gitengine: verify the carry %s of session %s: %w", digest, key, err)
	}
	reader, err := e.archiveReader(ctx, key, archive)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.RemoveAll(reader) }()
	walk := strings.Join(m.ids(), "\n") + "\n"
	if validObjectID(m.Base) {
		walk += "^" + m.Base + "\n"
	}
	if _, err = e.gitInput(ctx, reader, append(e.gitEnv(), "GIT_NO_REPLACE_OBJECTS=1"), []byte(walk), "rev-list", "--objects", "--quiet", "--stdin"); err != nil {
		return fail(err)
	}
	return m, nil
}

// archiveReader makes a new repository beside archive that borrows the
// archive's objects alone, for the caller to read with and remove.
func (e *Engine) archiveReader(ctx context.Context, key domain.RunID, archive string) (string, error) {
	reader, err := os.MkdirTemp(filepath.Dir(archive), "carry-reader-")
	if err != nil {
		return "", err
	}
	format, err := e.git(ctx, archive, "rev-parse", "--show-object-format")
	if err == nil {
		_, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, reader)
	}
	if err == nil {
		_, err = borrowObjects(reader, filepath.Join(archive, "objects"), key)
	}
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(reader))
	}
	return reader, nil
}

// latestCarry is key's newest verified carry in the archive beside repo and
// its digest, which is empty when the session has none. The HEAD of a carry
// a release made a commit on is that commit.
func (e *Engine) latestCarry(ctx context.Context, key domain.RunID, repo string) (m carryManifest, archive, digest string, err error) {
	run, _ := domain.ParentRun(key)
	archive = savedRepo(repo, run)
	latest, err := os.ReadFile(filepath.Join(carryDir(archive, key), carryLatest))
	if errors.Is(err, fs.ErrNotExist) {
		return m, archive, "", nil
	}
	if err != nil {
		return m, archive, "", fmt.Errorf("gitengine: read the carry of session %s: %w", key, err)
	}
	digest = strings.TrimSpace(string(latest))
	if sum, hexErr := hex.DecodeString(digest); hexErr != nil || len(sum) != sha256.Size {
		return m, archive, "", fmt.Errorf("gitengine: session %s names no carry: %q", key, digest)
	}
	if m, err = e.verifiedCarry(ctx, key, archive, digest); err != nil {
		return m, archive, digest, err
	}
	final, err := e.refTip(ctx, archive, carryPrefix(key)+digest+carryFinal)
	if final != "" {
		m.Head.ID = final
	}
	return m, archive, digest, err
}

// restorePlan is what a restore of the carry digest, whose manifest is m
// and whose objects archive holds, writes into a checkout that has the
// refs existing, by full name, and is at head: each ref under its own
// name, or under carriedRoot when the name is taken by another object or
// the object cannot go under it; each worktree and operation head, and the
// old HEAD when it is not head, under carriedRoot; and, into a checkout
// with no stash, the stashes oldest first, one git stash did not make
// under carriedRoot instead. The staged tree goes under carriedRoot as
// staged, for git read-tree to stage again.
func (e *Engine) restorePlan(ctx context.Context, archive, digest string, m carryManifest, existing map[string]string, head string) ([]guest.RefUpdate, []guest.Stash, error) {
	ids := m.ids()
	types, err := e.gitInput(ctx, archive, e.gitEnv(), []byte(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return nil, nil, err
	}
	kinds := strings.Split(types, "\n")
	if len(kinds) != len(ids) {
		return nil, nil, fmt.Errorf("gitengine: the archive of session %s lacks objects of its carry %s", m.Run, digest)
	}
	commits := make(map[string]bool, len(ids))
	for i, id := range ids {
		commits[id] = kinds[i] == "commit"
	}
	// Git cannot create a ref at a directory of another ref, even
	// when the other ref is packed. Check both directions.
	names := slices.Sorted(maps.Keys(existing))
	available := func(name string) bool {
		if existing[name] != "" || name == "refs/carried" {
			return false
		}
		for i := range name {
			if name[i] == '/' && existing[name[:i]] != "" {
				return false
			}
		}
		i, _ := slices.BinarySearch(names, name+"/")
		return i == len(names) || !strings.HasPrefix(names[i], name+"/")
	}
	carried := carriedRoot + digest[:12] + "/"
	var updates []guest.RefUpdate
	set := func(name, id string) {
		if existing[name] != id {
			updates = append(updates, guest.RefUpdate{Ref: name, New: id})
		}
	}
	for _, r := range m.Refs {
		name := "refs/" + r.Name
		switch {
		case existing[name] == r.ID:
		case available(name) && (commits[r.ID] || !strings.HasPrefix(name, "refs/heads/")):
			set(name, r.ID)
		default:
			set(carried+r.Name, r.ID)
		}
	}
	if head != m.Head.ID {
		set(carried+"HEAD", m.Head.ID)
	}
	for _, w := range m.Worktrees {
		set(carried+"worktrees/"+w.Name, w.ID)
	}
	for _, w := range m.WorktreeStaged {
		set(carried+"worktree-staged/"+w.Name, w.ID)
	}
	for i, op := range m.Operations {
		set(carried+"operations/"+strconv.Itoa(i)+"/"+op.Name, op.ID)
	}
	if m.Staged != "" {
		set(carried+"staged", m.Staged)
	}
	var stashes []guest.Stash
	for i := len(m.Stashes) - 1; i >= 0; i-- {
		id := m.Stashes[i]
		_, parentErr := e.git(ctx, archive, "rev-parse", "--verify", "--quiet", id+"^2^{commit}")
		subject, logErr := e.git(ctx, archive, "log", "-1", "--format=%s", id)
		if !commits[id] || parentErr != nil || logErr != nil || subject == "" {
			set(carried+"stash/"+strconv.Itoa(i), id)
			continue
		}
		stashes = append(stashes, guest.Stash{Commit: id, Message: subject})
	}
	return updates, stashes, nil
}

// restoreCarry puts key's carry, when it has one, into checkout, a clone
// the server made that no session has written: its objects, then what
// restorePlan lists.
func (e *Engine) restoreCarry(ctx context.Context, key domain.RunID, repo, checkout string) error {
	m, archive, digest, err := e.latestCarry(ctx, key, repo)
	if err != nil || digest == "" {
		return err
	}
	fail := func(err error) error {
		return fmt.Errorf("gitengine: restore the carry of session %s: %w", key, err)
	}
	// Pack from the archive separately. Git inside the checkout's view
	// cannot run upload-pack or open the archive.
	var haves []string
	if validObjectID(m.Base) {
		if _, baseErr := e.git(ctx, checkout, "cat-file", "-e", m.Base); baseErr == nil {
			haves = []string{m.Base}
		}
	}
	if err = e.sendObjects(ctx, archive, checkout, m.ids(), haves); err != nil {
		return fail(err)
	}
	listed, err := e.git(ctx, checkout, "for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return fail(err)
	}
	existing := make(map[string]string)
	for line := range strings.SplitSeq(listed, "\n") {
		if id, name, ok := strings.Cut(line, " "); ok {
			existing[name] = id
		}
	}
	head, err := e.git(ctx, checkout, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fail(err)
	}
	updates, stashes, err := e.restorePlan(ctx, archive, digest, m, existing, head)
	if err != nil {
		return fail(err)
	}
	var tx strings.Builder
	for _, u := range updates {
		tx.WriteString("update " + u.Ref + "\x00" + u.New + "\x00\x00")
	}
	if _, err = e.gitInput(ctx, checkout, e.gitEnv(), []byte(tx.String()), "update-ref", "--stdin", "-z"); err != nil {
		return fail(err)
	}
	for _, s := range stashes {
		if _, err = e.git(ctx, checkout, "stash", "store", "--quiet", "--message", s.Message, s.Commit); err != nil {
			return fail(err)
		}
	}
	return nil
}

// RestoreVMCheckoutCarry puts key's carry, when it has one, into its
// checkout in a session VM through g, after Setup built the checkout and
// before the session's processes start: its objects, then what restorePlan
// lists. It runs at each boot until the session starts on the disk, and
// writes nothing a boot before it wrote.
func (e *Engine) RestoreVMCheckoutCarry(ctx context.Context, key domain.RunID, g *guest.Git) error {
	meta, err := e.readRunMeta(key)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if errors.Is(err, ErrRepoNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	m, archive, digest, err := e.latestCarry(ctx, key, repo)
	if err != nil || digest == "" {
		return err
	}
	fail := func(err error) error {
		return fmt.Errorf("gitengine: restore the carry of session %s: %w", key, vmErr(err))
	}
	listing, err := g.Carry(ctx, string(key))
	if err != nil {
		return fail(err)
	}
	if err = e.installVMCarry(ctx, m, archive, digest, listing, g); err != nil {
		return fail(err)
	}
	return nil
}

type carryInstaller interface {
	InstallCarried(context.Context, string, []guest.RefUpdate, []guest.Stash, string, io.Reader) error
}

func (e *Engine) pendingVMCarry(ctx context.Context, m carryManifest, archive, digest string, listing guest.CarryListing) ([]guest.RefUpdate, []guest.Stash, error) {
	existing := make(map[string]string, len(listing.Refs))
	for _, r := range listing.Refs {
		existing["refs/"+r.Name] = r.ID
	}
	updates, stashes, err := e.restorePlan(ctx, archive, digest, m, existing, listing.Head)
	if err != nil {
		return nil, nil, err
	}
	// A previous boot may have stopped between two stash stores. The
	// listing is newest first, while installation starts with the oldest.
	if len(listing.Stashes) > len(stashes) {
		return nil, nil, errors.New("unexpected stashes on the checkout disk")
	}
	for i, id := range listing.Stashes {
		if id != stashes[len(listing.Stashes)-1-i].Commit {
			return nil, nil, errors.New("the checkout stash order changed during restore")
		}
	}
	return updates, stashes[len(listing.Stashes):], nil
}

func (e *Engine) installVMCarry(ctx context.Context, m carryManifest, archive, digest string, listing guest.CarryListing, g carryInstaller) error {
	updates, stashes, err := e.pendingVMCarry(ctx, m, archive, digest, listing)
	if err != nil {
		return err
	}
	return e.sendRecoveryPack(ctx, archive, m.ids(), []string{m.Base}, func(pack io.Reader) error {
		return g.InstallCarried(ctx, string(m.Run), updates, stashes, "restore carried git work", pack)
	})
}

func (e *Engine) sendRecoveryPack(ctx context.Context, repo string, wants, haves []string, install func(io.Reader) error) error {
	pack, writer := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := e.packObjects(ctx, repo, wants, haves, writer)
		_ = writer.CloseWithError(err)
		packed <- err
	}()
	err := install(pack)
	_ = pack.CloseWithError(io.ErrClosedPipe)
	packErr := <-packed
	if err != nil {
		return err
	}
	return packErr
}
