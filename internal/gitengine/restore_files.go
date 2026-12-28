package gitengine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// RestoreRefused is why RestoreFiles would not restore a checkout's files,
// in words for a person. The checkout is as the call found it.
type RestoreRefused struct{ Reason string }

func (r *RestoreRefused) Error() string { return r.Reason }

func refuseRestore(format string, args ...any) error {
	return &RestoreRefused{Reason: fmt.Sprintf(format, args...)}
}

// maxRestoreListing bounds what git lists of the paths a restore changes.
const maxRestoreListing = 16 << 20

// maxRuleBytes bounds the .gitignore and .gitattributes files of a tree, each
// counted wherever it lies. Git holds those over a path in memory at over
// twenty times their size, and one blob can be in any number of folders.
const maxRuleBytes = 4 << 20

// CheckoutTree records the files of key's whole checkout, within the
// evidence bound, as a tree RestoreFiles can take. The tree of a checkout in
// a VM stays there, where RestoreFiles reads it.
func (e *Engine) CheckoutTree(ctx context.Context, key domain.RunID) (string, error) {
	meta, err := e.readRunMeta(key)
	if err != nil {
		return "", err
	}
	if !meta.VM {
		tree, _, stageErr := e.StageCheckout(ctx, key, true)
		return tree, stageErr
	}
	g, err := e.vmGit(ctx, key)
	if err != nil {
		return "", err
	}
	tree, _, err := g.StageEvidence(ctx, string(key), e.vmHeld(meta))
	if err != nil {
		return "", vmErr(err)
	}
	if !validObjectID(tree) {
		return "", fmt.Errorf("%w: session %s staged %q, not a tree", ErrInvalidObjectID, key, tree)
	}
	return tree, nil
}

// PlanRestore checks that key's files, which CheckoutTree recorded as from,
// can go back to its older tree to, and returns the trees to have
// RestoreFiles do it with, and undo it. They are from and to, made alike in
// what the restore leaves alone: a file it would remove that the ignore rules
// of to cover, as it may have been there unrecorded, and one to brings that
// the checkout has, unrecorded in from.
func (e *Engine) PlanRestore(ctx context.Context, key domain.RunID, from, to string) (before, after string, err error) {
	return e.restoreFiles(ctx, key, from, to, true)
}

// RestoreFiles brings the paths that differ between the trees from and to,
// which PlanRestore returned, from their from state to their to state in
// key's checkout. A path that is at to already is left alone and a missing
// one is written, so a restore that stopped halfway can run again, and one in
// any other state, or anything else in RestoreRefused's words, refuses the
// whole restore. HEAD,
// the refs and the index stay as they are.
func (e *Engine) RestoreFiles(ctx context.Context, key domain.RunID, from, to string) error {
	_, _, err := e.restoreFiles(ctx, key, from, to, false)
	return err
}

func (e *Engine) restoreFiles(ctx context.Context, key domain.RunID, from, to string, plan bool) (before, after string, err error) {
	if !validObjectID(from) || !validObjectID(to) {
		return "", "", fmt.Errorf("%w: a restore names two trees by their full ids", ErrInvalidObjectID)
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return "", "", err
	}
	meta, err := e.readRunMeta(key)
	if err != nil {
		return "", "", err
	}
	if meta.VM {
		return e.vmRestoreFiles(ctx, key, from, to, plan)
	}
	lock := e.snapshotLock(key)
	if err = lock.LockContext(ctx); err != nil {
		return "", "", err
	}
	defer lock.Unlock()
	r, err := e.planRestore(ctx, key, checkout, from, to, plan)
	if err != nil {
		return "", "", err
	}
	defer r.close()
	if plan {
		return r.before, r.after, nil
	}
	return "", "", r.write(ctx)
}

func (e *Engine) vmRestoreFiles(ctx context.Context, run domain.RunID, from, to string, plan bool) (before, after string, err error) {
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return "", "", err
	}
	before, after, err = g.RestoreTree(ctx, string(run), from, to, plan)
	if errors.Is(err, guest.ErrGuestRestoreOutdated) {
		return "", "", &RestoreRefused{Reason: guest.ErrGuestRestoreOutdated.Error()}
	}
	var failure *guest.GitError
	if errors.As(err, &failure) && failure.Reason == guest.ReasonRestoreRefused {
		return "", "", &RestoreRefused{Reason: failure.Message}
	}
	if err == nil && plan && (!validObjectID(before) || !validObjectID(after)) {
		return "", "", fmt.Errorf("%w: session %s planned a restore from %q to %q, not two trees", ErrInvalidObjectID, run, before, after)
	}
	return before, after, vmErr(err)
}

// The modes git gives a path, and modeOther for what it cannot hold, such
// as a folder where a file belongs.
const (
	modeNone    = "000000"
	modeFile    = "100644"
	modeExec    = "100755"
	modeLink    = "120000"
	modeGitlink = "160000"
	modeOther   = "other"
)

// fileState is a path's mode and its content: a link's target, or the
// SHA-256 of a file.
type fileState struct{ mode, content string }

// restoreChange is one path of a restore. aside is where write moved the
// checkout's file, beside it, and placed is set once the new one is there.
type restoreChange struct {
	path             string
	fromMode, toMode string
	fromID, toID     string
	was, want        fileState
	info             fs.FileInfo
	missing          []string
	aside            string
	placed           bool
}

// restore is the changes a checkout still needs, over the checkout's root
// and scratch, a folder with the changed paths of the to tree as files.
// before and after are PlanRestore's trees.
type restore struct {
	root, files   *os.Root
	scratch       string
	changes       []*restoreChange
	before, after string
}

func (r *restore) close() {
	for _, root := range []*os.Root{r.root, r.files} {
		if root != nil {
			_ = root.Close()
		}
	}
	_ = os.RemoveAll(r.scratch)
}

// planRestore checks everything a restore refuses and reads the state of
// each changed path. With keep it is a plan for PlanRestore. The caller holds
// key's snapshot lock.
func (e *Engine) planRestore(ctx context.Context, key domain.RunID, checkout, from, to string, keep bool) (_ *restore, err error) {
	if err = e.refuseOperationInProgress(checkout); err != nil {
		return nil, err
	}
	store, err := e.refreshedStore(ctx, key, checkout)
	if err != nil {
		return nil, err
	}
	r := &restore{before: from, after: to}
	if r.scratch, err = e.scratchBeside(key, restoreScratch); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			r.close()
		}
	}()
	for _, tree := range []string{from, to} {
		err = e.requireSnapshotTree(ctx, store, tree)
		if errors.Is(err, ErrSnapshotTreeMissing) {
			return nil, refuseRestore("the recorded copy of the files is gone")
		}
		if err != nil {
			return nil, err
		}
		modes, over, listErr := e.gitBareBounded(ctx, store, maxRestoreListing, "ls-tree", "-r", "--format=%(objectmode)", tree)
		if listErr != nil {
			return nil, listErr
		}
		if over {
			return nil, refuseRestore("the checkout has too many files to restore")
		}
		if strings.Contains(modes, modeGitlink) {
			return nil, refuseRestore("the checkout holds a submodule or another repository, whose files are not recorded")
		}
		if err = e.refuseLongRules(ctx, checkout, store, r.scratch, tree); err != nil {
			return nil, err
		}
	}
	changes, err := e.restoreChanges(ctx, checkout, store, from, to)
	if err != nil {
		return nil, err
	}
	if keep {
		var kept []*restoreChange
		if changes, kept, err = e.keepIgnored(ctx, checkout, store, r.scratch, to, changes); err != nil {
			return nil, err
		}
		if r.after, err = e.treeWith(ctx, checkout, store, r.scratch, "after", to, kept, fromSide); err != nil {
			return nil, err
		}
	}
	if r.root, err = e.openCheckoutRoot(checkout); err != nil {
		return nil, fmt.Errorf("gitengine: open checkout: %w", err)
	}
	old, err := e.writeRestoreSide(ctx, checkout, store, r.scratch, "from", changes, fromSide)
	if err != nil {
		return nil, err
	}
	defer func() { _ = old.Close() }()
	if r.files, err = e.writeRestoreSide(ctx, checkout, store, r.scratch, "to", changes, toSide); err != nil {
		return nil, err
	}
	var unrecorded []*restoreChange
	for _, c := range changes {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if c.was, _, err = stateAt(old, c.path); err != nil {
			return nil, err
		}
		if c.want, _, err = stateAt(r.files, c.path); err != nil {
			return nil, err
		}
		if c.was.mode != c.fromMode || c.want.mode != c.toMode {
			return nil, fmt.Errorf("gitengine: git did not write %q as recorded", c.path)
		}
		now, info, stateErr := stateAt(r.root, c.path)
		if stateErr != nil {
			return nil, stateErr
		}
		switch {
		case now == c.want:
			if c.fromMode == modeNone {
				unrecorded = append(unrecorded, c)
			}
			continue
		case now.mode == modeNone:
			// As a restore leaves it that stopped with the old file aside.
			c.was = now
		case now != c.was && c.was.mode == modeNone:
			return nil, refuseRestore("%q is in the way of a file to restore", c.path)
		case now != c.was:
			return nil, refuseRestore("%q is not as it was recorded: it changed since, or git does not keep its line endings", c.path)
		}
		c.info, c.missing = info, missingFolders(r.root, c.path)
		r.changes = append(r.changes, c)
	}
	if keep {
		if r.before, err = e.treeWith(ctx, checkout, store, r.scratch, "before", from, unrecorded, toSide); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func fromSide(c *restoreChange) (mode, id string) { return c.fromMode, c.fromID }
func toSide(c *restoreChange) (mode, id string)   { return c.toMode, c.toID }

// indexInfo lists the files of side of changes for git update-index.
func indexInfo(changes []*restoreChange, side func(*restoreChange) (mode, id string)) []byte {
	var entries []byte
	for _, c := range changes {
		if mode, id := side(c); mode != modeNone {
			entries = append(entries, mode+" "+id+"\t"+c.path+"\x00"...)
		}
	}
	return entries
}

// treeIndex is git over a new index file that holds tree.
func (e *Engine) treeIndex(ctx context.Context, checkout, store, index, tree string) (gitCall, error) {
	call, err := e.worktreeGit(ctx, checkout, store, index, filepath.Join(store, "objects"))
	if err != nil {
		return gitCall{}, err
	}
	_, _, err = e.runGitWith(ctx, call, nil, 0, "read-tree", tree)
	return call, err
}

// refuseLongRules refuses a tree whose rule files pass maxRuleBytes.
func (e *Engine) refuseLongRules(ctx context.Context, checkout, store, scratch, tree string) error {
	call, err := e.treeIndex(ctx, checkout, store, filepath.Join(scratch, "rules-"+tree+".index"), tree)
	if err != nil {
		return err
	}
	listing, over, err := e.runGitWith(ctx, call, nil, maxRestoreListing, "ls-files", "-s", "-z", "--", ":(glob)**/.gitignore", ":(glob)**/.gitattributes")
	if err != nil {
		return err
	}
	var ids strings.Builder
	for entry := range strings.SplitSeq(listing, "\x00") {
		if fields := strings.Fields(entry); len(fields) > 1 {
			ids.WriteString(fields[1] + "\n")
		}
	}
	if ids.Len() == 0 {
		return nil
	}
	sizes, err := e.gitInput(ctx, store, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return err
	}
	var total uint64
	for line := range strings.SplitSeq(sizes, "\n") {
		size, parseErr := strconv.ParseUint(line, 10, 32)
		if parseErr != nil {
			return refuseRestore("the recorded copy of the files is gone")
		}
		total += size
	}
	if over || total > maxRuleBytes {
		return refuseRestore("the .gitignore and .gitattributes files are over %d MiB together", maxRuleBytes>>20)
	}
	return nil
}

// treeWith records tree with the files of side of changes added, over an
// index in scratch called name.
func (e *Engine) treeWith(ctx context.Context, checkout, store, scratch, name, tree string, changes []*restoreChange, side func(*restoreChange) (mode, id string)) (string, error) {
	if len(changes) == 0 {
		return tree, nil
	}
	call, err := e.treeIndex(ctx, checkout, store, filepath.Join(scratch, name+".index"), tree)
	if err != nil {
		return "", err
	}
	if _, _, err = e.runGitWith(ctx, call, indexInfo(changes, side), 0, "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	out, _, err := e.runGitWith(ctx, call, nil, 256, "write-tree")
	if err != nil {
		return "", err
	}
	made := strings.TrimSpace(out)
	if !validObjectID(made) {
		return "", fmt.Errorf("gitengine: git write-tree returned %q, not an object id", made)
	}
	_, err = e.retainSnapshot(ctx, store, made)
	return made, err
}

// refuseOperationInProgress refuses a checkout in the middle of an operation
// that git finishes from its files.
func (e *Engine) refuseOperationInProgress(checkout string) error {
	gitDir, err := e.openCheckoutGit(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = gitDir.Close() }()
	for _, op := range []struct{ file, name string }{
		{"rebase-merge", "a rebase"}, {"rebase-apply", "a rebase"},
		{"CHERRY_PICK_HEAD", "a cherry-pick"}, {"REVERT_HEAD", "a revert"},
		{"sequencer", "a cherry-pick or revert"},
		{"MERGE_HEAD", "a merge"}, {"MERGE_AUTOSTASH", "a merge"},
		{"BISECT_LOG", "a bisect"}, {"BISECT_START", "a bisect"},
	} {
		if _, err = gitDir.Lstat(op.file); err == nil {
			return refuseRestore("%s is in progress in the checkout; finish or abort it first", op.name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("gitengine: inspect checkout %s: %w", op.file, err)
		}
	}
	return nil
}

// restoreChanges lists the paths that differ between from and to, and
// refuses those a restore cannot bring back as they were.
func (e *Engine) restoreChanges(ctx context.Context, checkout, store, from, to string) ([]*restoreChange, error) {
	listing, over, err := e.gitBareBounded(ctx, store, maxRestoreListing, "diff-tree", "-r", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	if over {
		return nil, refuseRestore("too many files changed to restore them")
	}
	if listing == "" {
		return nil, nil
	}
	var changes []*restoreChange
	var paths strings.Builder
	changed := make(map[string]bool)
	fields := strings.Split(strings.TrimSuffix(listing, "\x00"), "\x00")
	for pair := range slices.Chunk(fields, 2) {
		meta := strings.Fields(strings.TrimPrefix(pair[0], ":"))
		if len(pair) != 2 || len(meta) != 5 {
			return nil, errors.New("gitengine: malformed diff-tree output")
		}
		name := pair[1]
		if name == "" || ValidatePath(name) != nil {
			return nil, refuseRestore("%q has a name that cannot be restored", name)
		}
		changes = append(changes, &restoreChange{path: name, fromMode: meta[0], toMode: meta[1], fromID: meta[2], toID: meta[3]})
		changed[name] = true
		paths.WriteString(name + "\x00")
	}
	for _, c := range changes {
		for dir := path.Dir(c.path); dir != "."; dir = path.Dir(dir) {
			if changed[dir] {
				return nil, refuseRestore("%q changed between a file and a folder", dir)
			}
		}
	}
	if err = e.refuseFilteredPaths(ctx, checkout, store, paths.String(), from, to); err != nil {
		return nil, err
	}
	return changes, e.refuseRestoreSize(ctx, store, changes)
}

// keepIgnored splits off the changes that delete a file the ignore rules of
// the tree to leave out: it may have been there, unrecorded, when to was.
func (e *Engine) keepIgnored(ctx context.Context, checkout, store, scratch, to string, changes []*restoreChange) (left, kept []*restoreChange, err error) {
	var removed strings.Builder
	for _, c := range changes {
		if c.toMode == modeNone {
			// Without ./ git reads a leading colon as pathspec magic.
			removed.WriteString("./" + c.path + "\x00")
		}
	}
	if removed.Len() == 0 {
		return changes, nil, nil
	}
	dir := filepath.Join(scratch, "ignores")
	if err = os.Mkdir(dir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("gitengine: restore scratch: %w", err)
	}
	call, err := e.treeIndex(ctx, checkout, store, dir+".index", to)
	if err != nil {
		return nil, nil, err
	}
	files, over, err := e.runGitWith(ctx, call, nil, maxRestoreListing, "ls-files", "-z", "--", ":(glob)**/.gitignore")
	if err != nil {
		return nil, nil, err
	}
	if over {
		return nil, nil, refuseRestore("the checkout has too many files to restore")
	}
	if _, _, err = e.runGitWith(ctx, call, []byte(files), 0, "checkout-index", "-z", "--stdin", "--prefix="+dir+"/"); err != nil {
		return nil, nil, err
	}
	// The last --work-tree counts: the folder that holds only to's rules.
	call.argv = append(call.argv, "--work-tree", dir)
	ignored, over, err := e.runGitWith(ctx, call, []byte(removed.String()), maxRestoreListing, "check-ignore", "--no-index", "-z", "--stdin")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return changes, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if over {
		return nil, nil, refuseRestore("the checkout has too many files to restore")
	}
	covered := map[string]bool{}
	for name := range strings.SplitSeq(ignored, "\x00") {
		covered[strings.TrimPrefix(name, "./")] = true
	}
	for _, c := range changes {
		if c.toMode == modeNone && covered[c.path] {
			kept = append(kept, c)
		} else {
			left = append(left, c)
		}
	}
	return left, kept, nil
}

// refuseFilteredPaths refuses a path a .gitattributes gives a filter, as
// Git LFS and git-crypt do: the recorded copy did not go through it.
func (e *Engine) refuseFilteredPaths(ctx context.Context, checkout, store, paths, from, to string) error {
	base, err := e.attributeSource(ctx, checkout, store, filepath.Join(store, "objects"))
	if err != nil {
		return err
	}
	for _, tree := range []string{base, from, to} {
		out, runErr := e.gitInputRaw(ctx, store, append(e.gitEnv(), "GIT_ATTR_SOURCE="+tree), []byte(paths), "check-attr", "-z", "--stdin", "filter")
		if runErr != nil {
			return runErr
		}
		for attr := range slices.Chunk(strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), 3) {
			if len(attr) != 3 {
				return errors.New("gitengine: malformed check-attr output")
			}
			if attr[2] != "unspecified" && attr[2] != "unset" {
				return refuseRestore("%q is stored through a git filter (%s), such as Git LFS", attr[0], attr[2])
			}
		}
	}
	return nil
}

// refuseRestoreSize refuses changes whose files of either tree pass the
// evidence bound, or whose recorded content is gone.
func (e *Engine) refuseRestoreSize(ctx context.Context, store string, changes []*restoreChange) error {
	var ids strings.Builder
	for _, c := range changes {
		ids.WriteString(c.fromID + "\n" + c.toID + "\n")
	}
	out, err := e.gitInput(ctx, store, e.gitEnv(), []byte(ids.String()), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 2*len(changes) {
		return errors.New("gitengine: malformed cat-file output")
	}
	var total [2]uint64
	for i, line := range lines {
		c := changes[i/2]
		if []string{c.fromMode, c.toMode}[i%2] == modeNone {
			continue
		}
		size, parseErr := strconv.ParseUint(line, 10, 63)
		if parseErr != nil {
			return refuseRestore("the recorded copy of %q is gone", c.path)
		}
		if total[i%2] += size; total[i%2] > MaxEvidenceInputBytes {
			return refuseRestore("the changed files are over %d MiB together, with %q", MaxEvidenceInputBytes>>20, c.path)
		}
	}
	return nil
}

// writeRestoreSide writes the changed paths of one tree, whose mode and
// blob side gives, to scratch/name as git checks them out, and opens it.
func (e *Engine) writeRestoreSide(ctx context.Context, checkout, store, scratch, name string, changes []*restoreChange, side func(*restoreChange) (mode, id string)) (*os.Root, error) {
	dir := filepath.Join(scratch, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("gitengine: restore scratch: %w", err)
	}
	entries := indexInfo(changes, side)
	if len(entries) > 0 {
		call, err := e.worktreeGit(ctx, checkout, store, dir+".index", filepath.Join(store, "objects"))
		if err != nil {
			return nil, err
		}
		if _, _, err = e.runGitWith(ctx, call, entries, 0, "update-index", "-z", "--index-info"); err != nil {
			return nil, err
		}
		if _, _, err = e.runGitWith(ctx, call, nil, 0, "checkout-index", "--all", "--prefix="+dir+"/"); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(dir)
}

// stateAt reads name in root without following a link. A parent that is no
// folder makes it modeOther, and one that is missing modeNone.
func stateAt(root *os.Root, name string) (fileState, fs.FileInfo, error) {
	parent, err := rootfs.OpenRoot(root, path.Dir(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fileState{mode: modeNone}, nil, nil
	case errors.Is(err, rootfs.ErrWrongType):
		return fileState{mode: modeOther}, nil, nil
	case err != nil:
		return fileState{}, nil, fmt.Errorf("gitengine: open the folder of %q: %w", name, err)
	}
	defer func() { _ = parent.Close() }()
	leaf := path.Base(name)
	info, err := parent.Lstat(leaf)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{mode: modeNone}, nil, nil
	}
	if err != nil {
		return fileState{}, nil, fmt.Errorf("gitengine: inspect %q: %w", name, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, linkErr := parent.Readlink(leaf)
		if linkErr != nil {
			return fileState{}, nil, fmt.Errorf("gitengine: read link %q: %w", name, linkErr)
		}
		return fileState{mode: modeLink, content: target}, info, nil
	}
	// A recorded file is within the evidence bound, and at most doubles
	// with the line endings git adds.
	const most = 2 * MaxEvidenceInputBytes
	if !info.Mode().IsRegular() || info.Size() > most {
		return fileState{mode: modeOther}, info, nil
	}
	file, err := rootfs.Open(parent, leaf)
	if err != nil {
		return fileState{}, nil, fmt.Errorf("gitengine: read %q: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err = io.Copy(sum, io.LimitReader(file, most+1)); err != nil {
		return fileState{}, nil, fmt.Errorf("gitengine: read %q: %w", name, err)
	}
	mode := modeFile
	if info.Mode()&0o100 != 0 {
		mode = modeExec
	}
	return fileState{mode: mode, content: hex.EncodeToString(sum.Sum(nil))}, info, nil
}

// missingFolders lists the folders over name that root lacks, deepest
// first.
func missingFolders(root *os.Root, name string) (missing []string) {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if _, err := root.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		missing = append(missing, dir)
	}
	return missing
}

// write makes the changes, or puts back what it did when one fails.
func (r *restore) write(ctx context.Context) error {
	for _, c := range r.changes {
		err := ctx.Err()
		if err == nil {
			err = r.change(c)
		}
		if err == nil {
			continue
		}
		if back := r.rollBack(); back != nil {
			return fmt.Errorf("gitengine: restore the files: %v; not everything could be put back: %w", err, back)
		}
		return err
	}
	for _, c := range r.changes {
		if c.aside != "" {
			if err := r.removeAside(c); err != nil {
				slog.Warn("gitengine: a restore left a replaced file behind", "path", c.path, "kept", c.aside, "error", err)
			}
		}
		if c.want.mode == modeNone {
			var over []string
			for dir := path.Dir(c.path); dir != "."; dir = path.Dir(dir) {
				over = append(over, dir)
			}
			r.removeEmpty(over)
		}
	}
	return nil
}

func (r *restore) removeAside(c *restoreChange) error {
	parent, err := rootfs.OpenRoot(r.root, path.Dir(c.path))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	return parent.Remove(c.aside)
}

func (r *restore) change(c *restoreChange) error {
	parent, err := ensureCheckoutParents(r.root, c.path)
	if err != nil {
		if errors.Is(err, ErrInvalidPath) {
			return refuseRestore("a folder over %q changed during the restore", c.path)
		}
		return err
	}
	defer func() { _ = parent.Close() }()
	leaf, staged := path.Base(c.path), ""
	if c.want.mode != modeNone {
		staged = stagedFilePrefix + rand.Text()
		defer func() {
			if !c.placed {
				_ = parent.Remove(staged)
			}
		}()
		if err = r.stage(parent, staged, c); err != nil {
			return fmt.Errorf("gitengine: restore %q: %w", c.path, err)
		}
	}
	if c.was.mode != modeNone {
		aside := stagedFilePrefix + rand.Text()
		err = rootfs.RenameNoReplace(parent, leaf, parent, aside)
		if errors.Is(err, fs.ErrNotExist) {
			return refuseRestore("%q changed during the restore", c.path)
		}
		if err != nil {
			return fmt.Errorf("gitengine: restore %q: %w", c.path, err)
		}
		// Checked where nothing else looks for it, so what is removed later
		// is what was compared.
		c.aside = aside
		held, _, stateErr := stateAt(parent, aside)
		if stateErr != nil {
			return stateErr
		}
		if held != c.was {
			return refuseRestore("%q changed during the restore", c.path)
		}
	}
	if staged == "" {
		return nil
	}
	err = rootfs.RenameNoReplace(parent, staged, parent, leaf)
	if errors.Is(err, fs.ErrExist) {
		return refuseRestore("%q changed during the restore", c.path)
	}
	if err != nil {
		return fmt.Errorf("gitengine: restore %q: %w", c.path, err)
	}
	c.placed = true
	return nil
}

// stage writes c's new file or link as name in parent, with the owner and
// the permissions of the file it replaces, or the folder's owner.
func (r *restore) stage(parent *os.Root, name string, c *restoreChange) error {
	if c.want.mode == modeLink {
		if err := parent.Symlink(c.want.content, name); err != nil {
			return err
		}
		info := c.info
		if info == nil {
			var err error
			if info, err = parent.Stat("."); err != nil {
				return err
			}
		}
		if owner := ownerOf(info); owner != nil {
			return parent.Lchown(name, owner.uid, owner.gid)
		}
		return nil
	}
	in, err := rootfs.Open(r.files, c.path)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	perm := fs.FileMode(0o644)
	if c.info != nil && c.info.Mode().IsRegular() {
		perm = c.info.Mode().Perm()
	}
	perm &^= 0o111
	if c.want.mode == modeExec {
		perm |= 0o100 | perm&0o444>>2
	}
	out, err := parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err = chownCheckoutTemp(out, parent, ".", c.info); err == nil {
		err = out.Chmod(perm)
	}
	if err == nil {
		_, err = io.Copy(out, in)
	}
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// rollBack undoes the changes made, last first, and returns what it could
// not put back. A new file that was edited meanwhile is kept beside the old
// one.
func (r *restore) rollBack() error {
	var failed []error
	for _, c := range slices.Backward(r.changes) {
		if c.placed || c.aside != "" {
			if err := r.putBack(c); err != nil {
				failed = append(failed, err)
			}
		}
		r.removeEmpty(c.missing)
	}
	return errors.Join(failed...)
}

func (r *restore) putBack(c *restoreChange) error {
	parent, err := rootfs.OpenRoot(r.root, path.Dir(c.path))
	if err != nil {
		return fmt.Errorf("%q, whose old content is in %q in its folder: %w", c.path, c.aside, err)
	}
	defer func() { _ = parent.Close() }()
	leaf := path.Base(c.path)
	var kept error
	if c.placed {
		taken := stagedFilePrefix + rand.Text()
		err = rootfs.RenameNoReplace(parent, leaf, parent, taken)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%q, whose old content is in %q beside it: %w", c.path, c.aside, err)
		}
		if err == nil {
			held, _, stateErr := stateAt(parent, taken)
			if stateErr == nil && held == c.want {
				stateErr = parent.Remove(taken)
			} else if stateErr == nil {
				stateErr = errors.New("it changed during the restore")
			}
			if stateErr != nil {
				kept = fmt.Errorf("%q is kept as %q beside it: %w", c.path, taken, stateErr)
			}
		}
	}
	if c.aside != "" {
		if err = rootfs.RenameNoReplace(parent, c.aside, parent, leaf); err != nil {
			return errors.Join(kept, fmt.Errorf("%q, whose old content is in %q beside it: %w", c.path, c.aside, err))
		}
	}
	return kept
}

// removeEmpty removes dirs, deepest first, up to the first that is not an
// empty folder.
func (r *restore) removeEmpty(dirs []string) {
	for _, dir := range dirs {
		parent, err := rootfs.OpenRoot(r.root, path.Dir(dir))
		if err != nil {
			return
		}
		info, err := parent.Lstat(path.Base(dir))
		if err == nil && info.IsDir() {
			err = parent.Remove(path.Base(dir))
		}
		_ = parent.Close()
		if err != nil || !info.IsDir() {
			return
		}
	}
}
