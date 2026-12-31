package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// historyPinRoot holds, in a workspace repository, one ref per snapshot store
// that borrows its objects, naming the fork-point tree the store relies on.
// git gc keeps what refs reach, so the tree outlives every branch that held it.
const historyPinRoot = "refs/cloudfield/sessions/"

// headPinRoot holds, beside historyPinRoot, the commits a snapshot store
// names (snapshotHeadRefs) and borrows, under <key>/ by the name the store
// has for each.
const headPinRoot = "refs/cloudfield/session-heads/"

// snapshotHeadRefs are the refs of a snapshot store that name a commit. The
// whole history of the project is reachable from one.
var snapshotHeadRefs = []string{snapshotPublishedHeadRef, snapshotInflightHeadRef}

func headPin(key domain.RunID, ref string) string {
	return headPinRoot + string(key) + "/" + strings.TrimPrefix(ref, "refs/cloudfield/")
}

// shareAttempts bounds how often shareHistory builds again when the store's
// refs or fork point moved while it built.
const shareAttempts = 3

// historyShareStep, when set, runs as a share enters each step.
var historyShareStep func(key domain.RunID, step string)

var errHistoryMoved = errors.New("the history's refs or fork point moved while it was shared")

func shareStep(key domain.RunID, step string) {
	if historyShareStep != nil {
		historyShareStep(key, step)
	}
}

// lockHistory takes repoMaintenanceMu, then the snapshot lock of key, as
// evidence capture does, and returns their release. It waits holding
// neither, until ctx ends.
func (e *Engine) lockHistory(ctx context.Context, key domain.RunID) (func(), error) {
	lock := e.snapshotLock(key)
	for {
		if e.repoMaintenanceMu.TryLock() {
			if lock.TryLock() {
				return func() {
					lock.Unlock()
					e.repoMaintenanceMu.Unlock()
				}, nil
			}
			e.repoMaintenanceMu.Unlock()
		}
		select {
		case <-ctx.Done():
			return func() {}, fmt.Errorf("gitengine: wait for the history of session %s: %w", key, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// filesIn lists the paths of the entries of dir whose names match, reading
// dir by its literal path, which may hold glob characters.
func filesIn(dir string, match func(name string) bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if match(entry.Name()) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
}

// restoreScratch is the scratchBeside kind of a restore.
const restoreScratch = "restore"

// removeLeftScratches removes the scratches (scratchBeside) a server stopped
// during a share or a restore left beside their stores. It runs at start,
// before any of either.
func (e *Engine) removeLeftScratches() {
	scratches, _ := filesIn(e.cfg.CheckoutsDir, func(name string) bool {
		_, scratch, _ := strings.Cut(name, snapshotStoreSuffix+".")
		kind, made, _ := strings.Cut(scratch, "-")
		return made != "" && (kind == "share" || kind == restoreScratch)
	})
	for _, scratch := range scratches {
		if err := os.RemoveAll(scratch); err != nil {
			slog.Warn("gitengine: cannot remove a scratch directory", "path", scratch, "error", err)
		}
	}
}

// historyShare is what the first two steps of a share built in scratch.
type historyShare struct {
	scratch string
	// refs are the store's refs/cloudfield/ refs the build read, base among them.
	refs string
	// keep is what keep returned for the build.
	keep []string
	base string
	// repo is the repository the store borrows from once shared, "" for none.
	repo string
	// roots are the ids the pack holds what is reachable from.
	roots []string
	// heads are the commits the pack leaves out, by their refs in the store.
	heads map[string]string
	// private is set when the pack holds a commit the store names, and with
	// it the history of the project.
	private bool
	// pack is the new pack, without its extension, "" when there is nothing
	// to pack.
	pack string
}

// shareHistory gives the store of key its own pack of what its refs and
// what keep, when it is not nil, returns reach, beyond the fork-point tree
// when it borrows repo's objects from then on, under a pin there. It builds
// and checks the pack in a scratch with no lock held, bringing the checkout
// reader of checkout, when it is not "", up to date before each build. Only
// then, under lock, it moves the pack in, switches the alternates and drops
// the store's older packs. Any failure, an object git cannot read among
// them, leaves the store as it was until the alternates switch; after it,
// the share has succeeded. It fails when gone, unless "", names a checkout
// that exists by the switch. It returns with lock held, its release to call
// whatever the outcome.
func (e *Engine) shareHistory(ctx context.Context, key domain.RunID, store, repo, checkout, gone string, keep func() ([]string, error), lock func(context.Context, domain.RunID) (func(), error)) (func(), error) {
	for range shareAttempts {
		share, err := e.buildShare(ctx, key, store, repo, checkout, keep)
		if err != nil {
			return func() {}, err
		}
		release, err := lock(ctx, key)
		if err == nil {
			err = e.applyShare(ctx, key, store, gone, share, keep)
		}
		if removeErr := os.RemoveAll(share.scratch); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("gitengine: remove the share scratch of session %s: %w", key, removeErr))
		}
		if !errors.Is(err, errHistoryMoved) {
			return release, err
		}
		release()
	}
	return func() {}, fmt.Errorf("gitengine: the history of session %s: %w %d times", key, errHistoryMoved, shareAttempts)
}

func (e *Engine) buildShare(ctx context.Context, key domain.RunID, store, repo, checkout string, keep func() ([]string, error)) (share *historyShare, err error) {
	shareStep(key, "build")
	share, err = e.planShare(ctx, store, repo)
	if err != nil {
		return nil, err
	}
	if checkout != "" {
		if _, err = e.scratchObjects(ctx, store, checkout, key); err != nil {
			return nil, err
		}
	}
	scratch, err := e.scratchBeside(key, "share")
	if err != nil {
		return nil, err
	}
	share.scratch = scratch
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(scratch))
		}
	}()
	if keep != nil {
		if share.keep, err = keep(); err != nil {
			return nil, err
		}
	}
	roots := append(share.roots, share.keep...)
	var exclude []string
	if share.repo != "" {
		exclude = []string{"^" + share.base}
	}
	listed, _, err := e.listHistory(ctx, store, roots, exclude)
	if err != nil {
		return nil, err
	}
	format, err := e.git(ctx, store, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	check := filepath.Join(scratch, "check")
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, check); err != nil {
		return nil, err
	}
	if share.repo != "" {
		if _, err = borrowObjects(check, filepath.Join(repo, "objects"), key); err != nil {
			return nil, err
		}
	}
	if len(listed) > 0 {
		if share.pack, err = e.packHistory(ctx, store, check, listed); err != nil {
			return nil, err
		}
	}
	shareStep(key, "verify")
	if err = e.verifyShare(ctx, check, roots, share); err != nil {
		return nil, err
	}
	return share, nil
}

// planShare reads what a share of store with repo, "" for none, packs and
// borrows. It leaves out a commit the store names when the repository the
// store will borrow from holds it, or when the one it borrows from is being
// removed with it. Any other commit is packed: that may be its only copy.
func (e *Engine) planShare(ctx context.Context, store, repo string) (*historyShare, error) {
	refs, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname) %(refname)", "refs/cloudfield/")
	if err != nil {
		return nil, err
	}
	share := &historyShare{refs: refs, heads: make(map[string]string)}
	named := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSpace(refs), "\n") {
		id, ref, _ := strings.Cut(line, " ")
		switch {
		case id == "":
		case slices.Contains(snapshotHeadRefs, ref):
			named[ref] = id
		default:
			share.roots = append(share.roots, id)
			if ref == "refs/cloudfield/base" {
				share.base = id
			}
		}
	}
	if repo != "" && share.base != "" && e.holdsTree(ctx, repo, share.base) {
		share.repo = repo
	}
	holder := share.repo
	if repo == "" {
		if holder, err = e.borrowedRepo(store); err != nil {
			return nil, err
		}
	}
	for ref, id := range named {
		if holder != "" && e.holdsCommit(ctx, holder, id) {
			share.heads[ref] = id
		} else {
			share.roots, share.private = append(share.roots, id), true
		}
	}
	return share, nil
}

// listHistory lists the objects roots reach in dir, but for what exclude
// reaches, and apart those git reports missing.
func (e *Engine) listHistory(ctx context.Context, dir string, roots, exclude []string) (present, missing []string, err error) {
	if len(roots) == 0 {
		return nil, nil, nil
	}
	input := strings.Join(slices.Concat(roots, exclude), "\n") + "\n"
	out, err := e.gitInput(ctx, dir, e.gitEnv(), []byte(input), "rev-list", "--objects", "--no-object-names", "--missing=print", "--stdin")
	if err != nil {
		return nil, nil, err
	}
	for id := range strings.FieldsSeq(out) {
		if gone, ok := strings.CutPrefix(id, "?"); ok {
			missing = append(missing, gone)
		} else {
			present = append(present, id)
		}
	}
	return present, missing, nil
}

// packHistory packs ids from store into check, a new repository, which
// indexes them by content (packOwn), and returns the pack's path without its
// extension.
func (e *Engine) packHistory(ctx context.Context, store, check string, ids []string) (string, error) {
	if err := e.packOwn(ctx, store, e.gitEnv(), check, ids); err != nil {
		return "", err
	}
	indexes, err := filesIn(filepath.Join(check, "objects", "pack"), func(name string) bool {
		return strings.HasPrefix(name, "pack-") && strings.HasSuffix(name, ".idx")
	})
	if err != nil {
		return "", err
	}
	if len(indexes) != 1 {
		return "", fmt.Errorf("gitengine: pack the history: %d packs where one was written", len(indexes))
	}
	return strings.TrimSuffix(indexes[0], ".idx"), nil
}

// verifyShare checks, in check, which holds the new pack and borrows only
// what the store will, that roots reach no object check lacks, and, shared,
// that every object beyond the fork-point tree is in the pack.
func (e *Engine) verifyShare(ctx context.Context, check string, roots []string, share *historyShare) error {
	var exclude []string
	if share.repo != "" {
		exclude = []string{"^" + share.base}
	}
	listed, missing, err := e.listHistory(ctx, check, roots, exclude)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("gitengine: the history's new pack lacks %s", missing[0])
	}
	if share.repo == "" {
		return nil
	}
	held := make(map[string]bool)
	if share.pack != "" && len(listed) > 0 {
		wanted := make(map[string]bool, len(listed))
		for _, id := range listed {
			wanted[id] = true
		}
		format := "sha1"
		if len(listed[0]) == 64 {
			format = "sha256"
		}
		if err = packHolds(ctx, e.cfg.GitPath, share.pack+".idx", format, wanted, held); err != nil {
			return err
		}
	}
	for _, id := range listed {
		if !held[id] {
			return fmt.Errorf("gitengine: the history's new pack lacks %s", id)
		}
	}
	return nil
}

// applyShare is a share's steps under the locks: it moves the new pack into
// store, switches its alternates and pins, then drops what the store no
// longer needs. Refs, what keep returns or a fork point that moved since the
// build are errHistoryMoved, with the store unchanged. A failure after the
// switch is logged, and the share succeeds: the store reads all it needs.
func (e *Engine) applyShare(ctx context.Context, key domain.RunID, store, gone string, share *historyShare, keep func() ([]string, error)) (err error) {
	shareStep(key, "move")
	refs, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname) %(refname)", "refs/cloudfield/")
	if err != nil {
		return err
	}
	var kept []string
	if keep != nil {
		if kept, err = keep(); err != nil {
			return err
		}
	}
	if refs != share.refs || !slices.Equal(kept, share.keep) || share.repo != "" && !e.holdsTree(ctx, share.repo, share.base) {
		return errHistoryMoved
	}
	pins := "start\nupdate " + historyPinRoot + string(key) + " " + share.base + "\n"
	for _, ref := range snapshotHeadRefs {
		id := share.heads[ref]
		if id == "" {
			pins += "delete " + headPin(key, ref) + "\n"
			continue
		}
		// The caller's lock keeps a prune of the repository out until the pin.
		if share.repo != "" && !e.holdsCommit(ctx, share.repo, id) {
			return errHistoryMoved
		}
		pins += "update " + headPin(key, ref) + " " + id + "\n"
	}
	packs := filepath.Join(store, "objects", "pack")
	if err = movePack(share.pack, packs); err != nil {
		return fmt.Errorf("gitengine: move the history's new pack into place: %w", err)
	}
	shareStep(key, "switch")
	lender, err := e.borrowedRepo(store)
	if err != nil {
		return err
	}
	if share.repo != "" {
		if _, err = e.gitInput(ctx, share.repo, e.gitEnv(), []byte(pins+"prepare\ncommit\n"), "update-ref", "--stdin"); err != nil {
			return err
		}
		defer func() {
			if borrowed, _ := e.borrowedRepo(store); err != nil && borrowed != share.repo {
				err = errors.Join(err, e.unpinShared(context.WithoutCancel(ctx), key, share.repo))
			}
		}()
	}
	if err = e.switchAlternates(ctx, store, share.repo, gone, key); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			slog.Warn("gitengine: a session's history is shared but keeps files it no longer needs", "run", string(key), "error", err)
			err = nil
		}
	}()
	if lender != "" {
		release, fenceErr := e.fenceRepo(ctx, lender)
		if fenceErr != nil {
			return fenceErr
		}
		if share.repo == "" {
			err = e.unpinHistory(ctx, key, lender)
		} else if _, err = e.git(ctx, lender, "update-ref", "-d", heldPinRoot+string(key)); err == nil {
			// The store holds its own copy now of all but the fork-point
			// tree, which the pin keeps, so nothing it reads needs the held
			// pin.
			e.forgetHeldPin(key)
		}
		release()
		if err != nil {
			return err
		}
	}
	shareStep(key, "drop")
	old, err := os.ReadDir(packs)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range old {
		if share.pack == "" || !strings.HasPrefix(entry.Name(), filepath.Base(share.pack)+".") {
			if err = os.Remove(filepath.Join(packs, entry.Name())); err != nil {
				return err
			}
		}
	}
	if _, _, err = e.gitBareBounded(ctx, store, 0, "prune-packed"); err != nil || share.repo != "" {
		return err
	}
	// The commits left out go with the repository the store borrowed.
	for ref, id := range share.heads {
		if _, _, err = e.gitBareBounded(ctx, store, 0, "update-ref", "-d", ref, id); err != nil {
			return err
		}
	}
	return nil
}

// unpinShared drops the pins in repo of what the shared store of key
// borrows there.
func (e *Engine) unpinShared(ctx context.Context, key domain.RunID, repo string) error {
	_, err := e.gitInput(ctx, repo, e.gitEnv(), []byte("start\n"+unpinSharedLines(key)+"prepare\ncommit\n"), "update-ref", "--stdin")
	return err
}

func unpinSharedLines(key domain.RunID) string {
	lines := "delete " + historyPinRoot + string(key) + "\n"
	for _, ref := range snapshotHeadRefs {
		lines += "delete " + headPin(key, ref) + "\n"
	}
	return lines
}

// movePack moves the files of pack, a path without its extension, into dir,
// the index last, each synced, then syncs dir.
func movePack(pack, dir string) error {
	if pack == "" {
		return nil
	}
	files, err := filesIn(filepath.Dir(pack), func(name string) bool {
		return strings.HasPrefix(name, filepath.Base(pack)+".")
	})
	if err != nil {
		return err
	}
	// The index goes last: git finds a pack by its index.
	index := pack + ".idx"
	files = append(slices.DeleteFunc(files, func(f string) bool { return f == index }), index)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, file := range files {
		moved := filepath.Join(dir, filepath.Base(file))
		if err = os.Rename(file, moved); err != nil {
			return err
		}
		if err = syncPath(moved); err != nil {
			return err
		}
	}
	return syncPath(dir)
}

// holdsTree reports whether repo has every object of tree.
func (e *Engine) holdsTree(ctx context.Context, repo, tree string) bool {
	_, _, err := e.gitBareBounded(ctx, repo, 0, "rev-list", "--objects", "--quiet", tree)
	return err == nil
}

// holdsCommit reports whether repo has commit and all that is reachable from
// it. What the refs of repo reach counts as held.
func (e *Engine) holdsCommit(ctx context.Context, repo, commit string) bool {
	_, _, err := e.gitBareBounded(ctx, repo, 0, "rev-list", "--objects", "--quiet", commit, "--not", "--all")
	return err == nil
}
