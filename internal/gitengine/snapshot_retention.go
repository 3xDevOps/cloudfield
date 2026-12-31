package gitengine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

const snapshotPublishedHeadRef = "refs/cloudfield/published-head"
const snapshotInflightHeadRef = "refs/cloudfield/inflight/head"
const snapshotPublishedRef = "refs/cloudfield/published"
const snapshotHistoryRoot = "refs/cloudfield/history/"
const snapshotInflightParentRef = "refs/cloudfield/inflight/parent"
const snapshotInflightTreeRef = "refs/cloudfield/inflight/tree"
const snapshotInflightUpstreamRef = "refs/cloudfield/inflight/upstream"

// snapshotInflightFreshRef names the inflight tree when its staging created
// the tree's history ref, so a replay after a dropped publish still knows.
const snapshotInflightFreshRef = "refs/cloudfield/inflight/fresh"

func (e *Engine) initSnapshotStore(ctx context.Context, run domain.RunID, checkout, store string) error {
	if err := e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return err
	}
	if _, err := e.scratchObjects(ctx, store, checkout, run); err != nil {
		return err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return err
	}
	base, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", meta.Base+"^{tree}")
	if err != nil {
		return err
	}
	if _, _, err = e.gitBareBounded(ctx, store, 0, "update-ref", "refs/cloudfield/base", strings.TrimSpace(base)); err != nil {
		return err
	}
	// Legacy stores had only a last-tip file. Import that boundary without
	// pruning uncatalogued historical trees.
	data, err := os.ReadFile(filepath.Join(store, lastTreeFile))
	if err == nil {
		tree := strings.TrimSpace(string(data))
		if validObjectID(tree) {
			if _, _, err = e.gitBareBounded(ctx, store, 0, "update-ref", snapshotPublishedRef, tree); err != nil {
				return err
			}
		}
		return os.Remove(filepath.Join(store, lastTreeFile))
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Older stores did not catalog every captured root, and a tree reused from
// checkout history may not even have a local object. Recover exactly the
// recorded endpoints from the existing event log, in bounded pages.
func (e *Engine) retainRecordedSnapshotTrees(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, store string) error {
	if e.cfg.EventLog == nil {
		return nil
	}
	upto, err := e.cfg.EventLog.LastSeq(ctx)
	if err != nil {
		return err
	}
	filter := events.Filter{Workspace: workspace, Run: run, Types: []events.Type{events.TypeRunDiff}}
	for after := uint64(0); after < upto; {
		page, pageErr := e.cfg.EventLog.Read(ctx, filter, after, upto, 256)
		if pageErr != nil {
			return pageErr
		}
		if len(page) == 0 {
			break
		}
		ids := make(map[string]struct{})
		for _, event := range page {
			payload, ok := event.Payload.(events.RunDiffPayload)
			if !ok {
				return fmt.Errorf("gitengine: invalid recorded diff payload for session %s", run)
			}
			for _, id := range []string{payload.ParentTree, payload.Tree} {
				if validObjectID(id) {
					ids[id] = struct{}{}
				}
			}
		}
		after = page[len(page)-1].Seq
		if len(ids) == 0 {
			continue
		}
		var input strings.Builder
		for id := range ids {
			input.WriteString(id + "\n")
		}
		listing, listErr := e.gitInput(ctx, store, e.gitEnv(), []byte(input.String()), "cat-file", "--batch-check=%(objectname) %(objecttype)")
		if listErr != nil {
			return listErr
		}
		var refs strings.Builder
		for line := range strings.SplitSeq(listing, "\n") {
			fields := strings.Fields(line)
			// Already-pruned trees remain unavailable; never fabricate a
			// replacement interval or prevent retaining the surviving ones.
			if len(fields) == 2 && fields[1] == "tree" {
				refs.WriteString("update " + snapshotHistoryRoot + fields[0] + " " + fields[0] + "\n")
			}
		}
		if refs.Len() > 0 {
			transaction := "start\n" + refs.String() + "prepare\ncommit\n"
			if _, updateErr := e.gitInput(ctx, store, e.gitEnv(), []byte(transaction), "update-ref", "--stdin"); updateErr != nil {
				return updateErr
			}
		}
	}
	return nil
}

// retainSnapshot requires snapshotLock through staging and any object copy.
// Content-addressed refs retain every captured tree without duplicate refs for
// unchanged captures or reverts. Older timestamp-named refs remain valid.
func (e *Engine) retainSnapshot(ctx context.Context, store, tree string) (fresh bool, err error) {
	had, err := e.refExists(ctx, store, snapshotHistoryRoot+tree)
	if err != nil {
		return false, err
	}
	transaction := "start\nupdate refs/cloudfield/latest " + tree +
		"\nupdate " + snapshotHistoryRoot + tree + " " + tree + "\nprepare\ncommit\n"
	_, err = e.gitInput(ctx, store, e.gitEnv(), []byte(transaction), "update-ref", "--stdin")
	return !had, err
}

// detachSnapshotStore moves the store off the checkout's objects before the
// checkout goes, or removes it with the checkout (removeUnreadableStore). The
// caller stops the watcher. It returns holding repoMaintenanceMu and then the
// snapshot lock, matching evidence capture's lock order, and their release,
// to call whatever the outcome. Git reads the checkout's objects through its
// checkout reader, brought up to date without the locks first and before
// each build.
func (e *Engine) detachSnapshotStore(ctx context.Context, run domain.RunID, checkout string) (release func(), err error) {
	shared := false
	defer func() {
		if err != nil && !shared {
			slog.Warn("gitengine: a session's history could not be shared and stays as it was", "run", string(run), "error", err)
		}
	}()
	if release, err = e.lockHistory(ctx, run); err != nil {
		return release, err
	}
	store, err := e.detachableStore(ctx, run, checkout)
	if err != nil || store == "" {
		return release, err
	}
	release()
	// Linked here without the locks, the refresh under them links only what
	// came since.
	if _, err = e.scratchObjects(ctx, store, checkout, run); err != nil {
		return func() {}, err
	}
	unlock, err := e.lockHistory(ctx, run)
	if err != nil {
		return func() {}, err
	}
	repo, err := e.prepareDetach(underEngineLocks(ctx), run, checkout, store)
	unlock()
	if err != nil {
		return func() {}, err
	}
	release, err = e.shareHistory(ctx, run, store, repo, checkout, "", nil, e.lockHistory)
	if err != nil {
		return release, err
	}
	shared = true
	return release, e.removeIndexCopies(ctx, run, store)
}

// detachableStore is the store of run when detachSnapshotStore shares it,
// else "": there is none, the checkout is gone, or it removed the store
// with the checkout.
func (e *Engine) detachableStore(ctx context.Context, run domain.RunID, checkout string) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	for _, path := range []string{filepath.Join(store, "HEAD"), checkout} {
		if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
			return "", nil
		} else if statErr != nil {
			return "", statErr
		}
	}
	borrowed, err := e.borrowedRepo(store)
	if err != nil {
		return "", err
	}
	if borrowed == "" {
		removed, removeErr := e.removeUnreadableStore(ctx, run, checkout, store)
		if removed || removeErr != nil {
			return "", removeErr
		}
	}
	return store, nil
}

// prepareDetach is detachSnapshotStore's part under the locks before the
// share: it returns the repository to share the store with.
func (e *Engine) prepareDetach(ctx context.Context, run domain.RunID, checkout, store string) (string, error) {
	meta, err := e.readRunMeta(run)
	if err != nil {
		return "", err
	}
	if err = e.initSnapshotStore(ctx, run, checkout, store); err != nil {
		return "", err
	}
	if err = e.retainRecordedSnapshotTrees(ctx, meta.Workspace, run, store); err != nil {
		return "", err
	}
	return e.repoPath(meta.Workspace)
}

// removeUnreadableStore removes a store that still reads the checkout's
// objects when the checkout's .git fails the check, or when the store has
// recorded no snapshot (no refs/cloudfield/base), and reports whether it did.
func (e *Engine) removeUnreadableStore(ctx context.Context, run domain.RunID, checkout, store string) (bool, error) {
	err := e.checkoutGitFiles(checkout)
	if errors.Is(err, ErrInvalidPath) {
		slog.Debug("gitengine: remove snapshot store with checkout", "run", string(run), "error", err)
	} else if err != nil {
		return false, err
	} else {
		base, _, baseErr := e.gitBareBounded(ctx, store, 256, "for-each-ref", "--format=%(objectname)", "refs/cloudfield/base")
		if baseErr != nil || strings.TrimSpace(base) != "" {
			return false, baseErr
		}
		// A store from before refs/cloudfield/base keeps its published tip in
		// lastTreeFile, which initSnapshotStore imports.
		if _, statErr := os.Stat(filepath.Join(store, lastTreeFile)); !errors.Is(statErr, fs.ErrNotExist) {
			return false, statErr
		}
	}
	unlock, err := e.holdIndexCopies(ctx, run)
	if err != nil {
		return false, err
	}
	err = os.RemoveAll(store)
	unlock()
	if err != nil {
		return false, fmt.Errorf("gitengine: remove snapshot store for session %s: %w", run, err)
	}
	return true, nil
}

// switchAlternates makes the store borrow repo's objects, or nothing when
// repo is "". The path is relative, so a moved data directory keeps it, and
// runs between real paths because git resolves it from the store's real
// objects directory. One that git does not follow leaves the store as it was,
// and so does a checkout at gone: a reopen points the history back at its
// checkout (attachHistory) once that is in place, under the same lock.
func (e *Engine) switchAlternates(ctx context.Context, store, repo, gone string, key domain.RunID) error {
	locks := e.storeLocksOf(key)
	if err := locks.alternates.LockContext(ctx); err != nil {
		return fmt.Errorf("gitengine: wait for the checkout reader of session %s: %w", key, err)
	}
	defer locks.alternates.Unlock()
	if gone != "" {
		if _, err := os.Stat(gone); !errors.Is(err, fs.ErrNotExist) {
			return cmp.Or(err, errHistoryReopened)
		}
	}
	alternates := filepath.Join(store, "objects", "info", "alternates")
	if repo == "" {
		if err := os.Remove(alternates); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	from, err := filepath.EvalSymlinks(filepath.Join(store, "objects"))
	if err != nil {
		return err
	}
	// Only the repositories directory is resolved, so a store still names a
	// repository that is itself a symlink by its place in it.
	repos, err := filepath.EvalSymlinks(filepath.Dir(repo))
	if err != nil {
		return err
	}
	to := filepath.Join(repos, filepath.Base(repo), "objects")
	rel, err := filepath.Rel(from, to)
	if err != nil {
		return err
	}
	previous, err := os.ReadFile(alternates)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err = borrowObjects(store, rel, key); err != nil {
		return err
	}
	reads, err := e.readsAlternate(ctx, store, to)
	if reads {
		return nil
	}
	if err == nil {
		err = fmt.Errorf("git does not read %s through %s", to, rel)
	}
	var restoreErr error
	if previous == nil {
		restoreErr = os.Remove(alternates)
	} else {
		_, restoreErr = borrowObjects(store, strings.TrimSpace(string(previous)), key)
	}
	return errors.Join(fmt.Errorf("gitengine: the history of session %s cannot borrow from %s: %w", key, repo, err), restoreErr)
}

// readsAlternate reports whether git, in store, reads the objects directory
// objects as an alternate. In a view git names an alternate by where the
// view holds it, which need not be where the host does.
func (e *Engine) readsAlternate(ctx context.Context, store, objects string) (bool, error) {
	want, err := os.Stat(objects)
	if err != nil {
		return false, err
	}
	var held []viewPath
	if e.view != nil {
		if held, err = e.borrowedObjects(filepath.Join(store, "objects")); err != nil {
			return false, err
		}
	}
	out, _, err := e.gitBareBounded(ctx, store, -1, "count-objects", "-v")
	if err != nil {
		return false, err
	}
	for line := range strings.SplitSeq(out, "\n") {
		path, ok := strings.CutPrefix(line, "alternate: ")
		if !ok {
			continue
		}
		if strings.HasPrefix(path, `"`) {
			if path, err = strconv.Unquote(path); err != nil {
				return false, fmt.Errorf("gitengine: alternate %s: %w", line, err)
			}
		}
		if i := slices.IndexFunc(held, func(p viewPath) bool { return p.target == filepath.Clean(path) }); i >= 0 {
			path = held[i].host
		}
		if got, statErr := os.Stat(path); statErr == nil && os.SameFile(got, want) {
			return true, nil
		}
	}
	return false, nil
}

// borrowedRepo is the workspace repository whose objects the store at dir
// borrows, or "" when it borrows none.
func (e *Engine) borrowedRepo(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "objects", "info", "alternates"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	objects := strings.TrimSpace(string(data))
	if !filepath.IsAbs(objects) {
		resolved, resolveErr := filepath.EvalSymlinks(filepath.Join(dir, "objects"))
		if resolveErr != nil {
			return "", resolveErr
		}
		objects = filepath.Join(resolved, objects)
	}
	repo := filepath.Dir(objects)
	parent, err := os.Stat(filepath.Dir(repo))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	repos, err := os.Stat(e.cfg.ReposDir)
	if err != nil {
		return "", err
	}
	if !os.SameFile(parent, repos) {
		return "", nil
	}
	return filepath.Join(e.cfg.ReposDir, filepath.Base(repo)), nil
}

// reserveShare reserves, against the receive floor, a bound on what
// shareHistory writes: the full size of the objects the store's refs reach
// beyond what they borrow from repo, the whole history with repo "". An
// object stored as a delta against one the pack leaves out is written whole.
// The bound holds while repo holds the commits returned.
func (e *Engine) reserveShare(ctx context.Context, store, repo string) (release func(), commits []string, err error) {
	share, err := e.planShare(ctx, store, repo)
	if err != nil {
		return nil, nil, err
	}
	roots := share.roots
	if share.repo != "" {
		roots = append(roots, "^"+share.base)
	}
	objects, err := e.gitInput(ctx, store, e.gitEnv(), []byte(strings.Join(roots, "\n")+"\n"), "rev-list", "--objects", "--no-object-names", "--stdin")
	if err != nil {
		return nil, nil, err
	}
	sizes, err := e.gitInput(ctx, store, e.gitEnv(), []byte(objects), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return nil, nil, err
	}
	var size int64
	for field := range strings.FieldsSeq(sizes) {
		n, parseErr := strconv.ParseInt(field, 10, 64)
		if parseErr != nil {
			return nil, nil, fmt.Errorf("gitengine: size of a history object: %w", parseErr)
		}
		size += n
	}
	grant, err := e.reserveVMReceive(store, size)
	if err != nil {
		return nil, nil, err
	}
	if grant < size {
		e.releaseVMReceive(grant)
		return nil, nil, fmt.Errorf("%w: the server has too little free disk", ErrSnapshotStorageLimit)
	}
	return func() { e.releaseVMReceive(grant) }, slices.Collect(maps.Values(share.heads)), nil
}

// unpinHistory drops the pins of key, its fork point's, its commits' and its
// held content's, in repo, the workspace repository its store borrows from, if
// it borrows from one.
func (e *Engine) unpinHistory(ctx context.Context, key domain.RunID, repo string) error {
	if repo == "" {
		return nil
	}
	if _, err := os.Stat(repo); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	unpin := "start\n" + unpinSharedLines(key) + "delete " + heldPinRoot + string(key) + "\nprepare\ncommit\n"
	if _, err := e.gitInput(ctx, repo, e.gitEnv(), []byte(unpin), "update-ref", "--stdin"); err != nil {
		return err
	}
	e.forgetHeldPin(key)
	return nil
}

// unshareHistory gives every store that borrows repo's objects its own copy
// of what it borrows, before repo is removed. The stores say who borrows,
// live ones that hold no pin too.
func (e *Engine) unshareHistory(ctx context.Context, repo string) error {
	entries, err := os.ReadDir(e.cfg.CheckoutsDir)
	if err != nil {
		return fmt.Errorf("gitengine: list diff history: %w", err)
	}
	for _, entry := range entries {
		key, ok := strings.CutSuffix(entry.Name(), snapshotStoreSuffix)
		if !ok || !entry.IsDir() {
			continue
		}
		if err = e.unshareStore(ctx, domain.RunID(key), repo); err != nil {
			return fmt.Errorf("gitengine: copy the fork point into the history of session %s: %w", key, err)
		}
	}
	return nil
}

func (e *Engine) unshareStore(ctx context.Context, key domain.RunID, repo string) error {
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != filepath.Clean(repo) {
		return borrowErr
	}
	release, _, err := e.reserveShare(ctx, store, "")
	if err != nil {
		return err
	}
	defer release()
	// The caller holds repoMaintenanceMu, and this the snapshot lock.
	_, err = e.shareHistory(ctx, key, store, "", "", "", nil, func(context.Context, domain.RunID) (func(), error) { return func() {}, nil })
	return err
}

// ShareDetachedHistory shares the fork point of each removed checkout's store
// that still holds its own copy, as servers before shareHistory left them,
// with the repository of the workspace workspaceOf names for it, "" for none.
// It shares again one whose own pack holds a commit that repository has, and
// so the project's whole history, as servers that packed it left them.
// It works one store at a time and skips a store whose repack could take the
// disk below the receive floor.
func (e *Engine) ShareDetachedHistory(ctx context.Context, workspaceOf func(context.Context, domain.RunID) (domain.WorkspaceID, error)) error {
	stores, err := os.ReadDir(e.cfg.CheckoutsDir)
	if err != nil {
		return fmt.Errorf("gitengine: list diff history: %w", err)
	}
	var errs []error
	for _, entry := range stores {
		key, ok := strings.CutSuffix(entry.Name(), snapshotStoreSuffix)
		if !ok || !entry.IsDir() {
			continue
		}
		if shareErr := e.shareDetachedStore(ctx, domain.RunID(key), workspaceOf); shareErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			errs = append(errs, fmt.Errorf("gitengine: share the history of session %s: %w", key, shareErr))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) shareDetachedStore(ctx context.Context, key domain.RunID, workspaceOf func(context.Context, domain.RunID) (domain.WorkspaceID, error)) (err error) {
	defer func() {
		if err != nil {
			slog.Warn("gitengine: a session's history could not be shared and stays as it was", "run", string(key), "error", err)
		}
	}()
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return err
	}
	checkout, err := e.checkoutPath(key)
	if err != nil {
		return err
	}
	ws, err := workspaceOf(ctx, key)
	if err != nil || ws == "" {
		return err
	}
	repo, err := e.repoPath(ws)
	if err != nil {
		return err
	}
	unlock, err := e.lockHistory(ctx, key)
	if err != nil {
		return err
	}
	shareable, err := e.shareableStore(ctx, key, store, checkout, repo)
	unlock()
	if err != nil || !shareable {
		return err
	}
	reserved, commits, err := e.reserveShare(ctx, store, repo)
	if err != nil {
		return err
	}
	defer reserved()
	// A commit a prune took since would be packed with all it reaches. The
	// next start reserves for that.
	held := func() ([]string, error) {
		for _, id := range commits {
			if !e.holdsCommit(ctx, repo, id) {
				return nil, fmt.Errorf("gitengine: %s no longer holds %s", repo, id)
			}
		}
		return nil, nil
	}
	release, err := e.shareHistory(ctx, key, store, repo, "", checkout, held, e.lockHistory)
	release()
	if errors.Is(err, errHistoryReopened) {
		return nil
	}
	return err
}

// errHistoryReopened stops the share at start of a history whose session got
// a checkout while the share was built.
var errHistoryReopened = errors.New("the session was reopened while its history was shared")

// shareableStore reports whether store, a history whose checkout is gone and
// that recorded a snapshot, can borrow what it holds itself from repo: its
// fork-point tree, when it borrows nothing, or, when repo shares it already,
// the commits it names. A commit repo lacks would keep the project's history in
// the new pack too.
func (e *Engine) shareableStore(ctx context.Context, key domain.RunID, store, checkout, repo string) (bool, error) {
	if _, err := os.Stat(checkout); !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	// A first snapshot refused before staging leaves a store with no HEAD.
	if _, err := os.Stat(filepath.Join(store, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(store, "objects", "info", "alternates")); err == nil {
		if borrowed, borrowErr := e.borrowedRepo(store); borrowErr != nil || borrowed != filepath.Clean(repo) {
			return false, borrowErr
		}
		if shared, refErr := e.refExists(ctx, repo, historyPinRoot+string(key)); refErr != nil || !shared {
			return false, refErr
		}
		share, planErr := e.planShare(ctx, store, repo)
		if planErr != nil || share.repo == "" || share.private || len(share.heads) == 0 {
			return false, planErr
		}
		own := make(map[string]bool)
		err = ownObjects(ctx, e.cfg.GitPath, filepath.Join(store, "objects"), slices.Collect(maps.Values(share.heads)), own)
		return len(own) > 0, err
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	base, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/cloudfield/base")
	return err == nil && e.holdsTree(ctx, repo, strings.TrimSpace(base)), err
}

// PinRecordedTrees adds the recorded trees of every diff history that
// borrows a workspace repository's objects to the session's held pin there,
// one repository at a time under its fence. Servers before held pins
// recorded trees the repository already had without pinning them, so its
// evidence prune could delete them from under the history. It pins each
// repository once per engine; a prune that reaches one first pins it itself.
func (e *Engine) PinRecordedTrees(ctx context.Context) error {
	borrowers, discoverErr := e.borrowers()
	errs := []error{discoverErr}
	for _, repo := range slices.Sorted(maps.Keys(borrowers)) {
		release, fenceErr := e.fenceRepo(ctx, repo)
		if fenceErr != nil {
			return fenceErr
		}
		err := e.pinRecordedTrees(ctx, repo, borrowers[repo])
		if err == nil && discoverErr == nil {
			e.markRecordedPinned(repo)
		}
		release()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pinRecordedTreesOnce is PinRecordedTrees for repo alone, for its evidence
// prune, which holds repo's fence.
func (e *Engine) pinRecordedTreesOnce(ctx context.Context, repo string) error {
	e.mu.Lock()
	done := e.recordedPinned[filepath.Base(filepath.Clean(repo))]
	e.mu.Unlock()
	if done {
		return nil
	}
	borrowers, err := e.borrowers()
	if err != nil {
		return fmt.Errorf("gitengine: pin recorded snapshot trees before the evidence prune: %w", err)
	}
	if err = e.pinRecordedTrees(ctx, repo, borrowers[filepath.Clean(repo)]); err != nil {
		return fmt.Errorf("gitengine: pin recorded snapshot trees before the evidence prune: %w", err)
	}
	e.markRecordedPinned(repo)
	return nil
}

// markRecordedPinned records that every history borrowing repo was found and
// pinned, so later prunes of repo skip the pass. A pass whose discovery
// failed for any history does not mark: that history may borrow repo.
func (e *Engine) markRecordedPinned(repo string) {
	e.mu.Lock()
	e.recordedPinned[filepath.Base(filepath.Clean(repo))] = true
	e.mu.Unlock()
}

// borrowers lists, by workspace repository, the sessions whose diff
// histories borrow its objects.
func (e *Engine) borrowers() (map[string][]domain.RunID, error) {
	entries, err := os.ReadDir(e.cfg.CheckoutsDir)
	if err != nil {
		return nil, fmt.Errorf("gitengine: list diff history: %w", err)
	}
	borrowers := make(map[string][]domain.RunID)
	var errs []error
	for _, entry := range entries {
		key, ok := strings.CutSuffix(entry.Name(), snapshotStoreSuffix)
		if !ok || !entry.IsDir() {
			continue
		}
		repo, borrowErr := e.borrowedRepo(filepath.Join(e.cfg.CheckoutsDir, entry.Name()))
		if borrowErr != nil {
			errs = append(errs, fmt.Errorf("gitengine: diff history of session %s: %w", key, borrowErr))
		} else if repo != "" {
			borrowers[repo] = append(borrowers[repo], domain.RunID(key))
		}
	}
	return borrowers, errors.Join(errs...)
}

// pinRecordedTrees pins in repo, whose fence the caller holds, the trees the
// refs of each of keys' histories name that repo has, and the fork-point
// commit of a session in a VM, as a receive pins them since held pins and
// fork-point pins: a receive before then left out what that commit reaches.
// A history whose checkout was removed and that holds a fork-point pin in
// repo has its own copy of everything else (shareHistory) and is left as it
// is; a detach that failed leaves the pin with the checkout while the store
// still borrows. A pin cache this pass loads is dropped again, so only
// sessions that receive keep one.
func (e *Engine) pinRecordedTrees(ctx context.Context, repo string, keys []domain.RunID) error {
	for _, key := range keys {
		store, err := e.snapshotStorePath(key)
		if err != nil {
			return err
		}
		if _, err = os.Stat(filepath.Join(store, "HEAD")); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if lender, borrowErr := e.borrowedRepo(store); borrowErr != nil || lender != filepath.Clean(repo) {
			if borrowErr != nil {
				return borrowErr
			}
			continue
		}
		checkout, err := e.checkoutPath(key)
		if err != nil {
			return err
		}
		if _, err = os.Stat(checkout); errors.Is(err, fs.ErrNotExist) {
			shared, refErr := e.refExists(ctx, repo, historyPinRoot+string(key))
			if refErr != nil {
				return refErr
			}
			if shared {
				continue
			}
		} else if err != nil {
			return err
		}
		recorded, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", "refs/cloudfield/")
		if err != nil {
			return fmt.Errorf("gitengine: list the recorded trees of session %s: %w", key, err)
		}
		meta, err := e.readRunMeta(key)
		if err != nil && !errors.Is(err, ErrRunMetadataNotFound) {
			return fmt.Errorf("gitengine: the fork point of session %s: %w", key, err)
		}
		base := ""
		if err == nil && meta.VM && validObjectID(meta.Base) {
			base = meta.Base
			recorded += base + "\n"
		}
		listing, err := e.gitInput(ctx, repo, e.gitEnv(), []byte(recorded), "cat-file", "--batch-check=%(objectname) %(objecttype)")
		if err != nil {
			return fmt.Errorf("gitengine: look up the recorded trees of session %s: %w", key, err)
		}
		borrowed := make(map[string]string)
		for line := range strings.SplitSeq(listing, "\n") {
			fields := strings.Fields(line)
			if len(fields) != 2 {
				continue
			}
			if fields[1] == "tree" || fields[1] == "commit" && fields[0] == base {
				borrowed[fields[0]] = fields[1]
			}
		}
		e.mu.Lock()
		_, cached := e.heldPins[key]
		e.mu.Unlock()
		err = e.pinHeld(ctx, repo, key, borrowed)
		if !cached {
			e.forgetHeldPin(key)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
