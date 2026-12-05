package gitengine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

const snapshotPublishedRef = "refs/aether/published"
const snapshotHistoryRoot = "refs/aether/history/"
const snapshotInflightParentRef = "refs/aether/inflight/parent"
const snapshotInflightTreeRef = "refs/aether/inflight/tree"
const snapshotInflightUpstreamRef = "refs/aether/inflight/upstream"

// snapshotInflightFreshRef names the inflight tree when its staging created
// the tree's history ref, so a replay after a dropped publish still knows.
const snapshotInflightFreshRef = "refs/aether/inflight/fresh"

func (e *Engine) initSnapshotStore(ctx context.Context, run domain.RunID, checkout, store string) error {
	if err := e.ensureScratchGitDir(ctx, store, checkout); err != nil {
		return err
	}
	if _, err := e.scratchObjects(store, checkout, run); err != nil && !errors.Is(err, errHistoryShared) {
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
	if _, _, err = e.gitBareBounded(ctx, store, 0, "update-ref", "refs/aether/base", strings.TrimSpace(base)); err != nil {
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
	transaction := "start\nupdate refs/aether/latest " + tree +
		"\nupdate " + snapshotHistoryRoot + tree + " " + tree + "\nprepare\ncommit\n"
	_, err = e.gitInput(ctx, store, e.gitEnv(), []byte(transaction), "update-ref", "--stdin")
	return !had, err
}

// detachSnapshotStore moves the store off the checkout's objects before the
// checkout goes, or removes it with the checkout (removeUnreadableStore). A
// store that already borrows the workspace repository, as a removal that
// stopped halfway leaves it, counts only its own objects (shareHistory's
// ownOnly). When the share fails, the store keeps what it holds intact and
// borrows nothing (keepOwnHistory), so the removal goes on. The caller stops the watcher and holds repoMaintenanceMu before
// snapshotLock, matching evidence capture's lock order.
func (e *Engine) detachSnapshotStore(ctx context.Context, run domain.RunID, checkout string) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(filepath.Join(store, "HEAD")); errors.Is(statErr, os.ErrNotExist) {
		return nil
	} else if statErr != nil {
		return statErr
	}
	if _, statErr := os.Stat(checkout); errors.Is(statErr, os.ErrNotExist) {
		return nil
	} else if statErr != nil {
		return statErr
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return err
	}
	borrowed, err := e.borrowedRepo(store)
	if err != nil {
		return err
	}
	if borrowed == "" {
		removed, removeErr := e.removeUnreadableStore(ctx, run, checkout, store)
		if removed || removeErr != nil {
			return removeErr
		}
	}
	if initErr := e.initSnapshotStore(ctx, run, checkout, store); initErr != nil {
		return initErr
	}
	if retainErr := e.retainRecordedSnapshotTrees(ctx, meta.Workspace, run, store); retainErr != nil {
		return retainErr
	}
	repo, err := e.repoPath(meta.Workspace)
	if err != nil {
		return err
	}
	if err = e.shareHistory(ctx, run, store, repo, borrowed != ""); err != nil {
		if ctx.Err() != nil {
			return err
		}
		e.keepOwnHistory(ctx, run, store, checkout, repo, err)
	}
	return e.removeIndexCopies(run, store)
}

// removeUnreadableStore removes a store that still reads the checkout's
// objects when the checkout's .git fails the check, or when the store has
// recorded no snapshot (no refs/aether/base), and reports whether it did.
func (e *Engine) removeUnreadableStore(ctx context.Context, run domain.RunID, checkout, store string) (bool, error) {
	_, err := e.checkoutGitFiles(checkout)
	if errors.Is(err, ErrInvalidPath) {
		slog.Debug("gitengine: remove snapshot store with checkout", "run", string(run), "error", err)
	} else if err != nil {
		return false, err
	} else {
		base, _, baseErr := e.gitBareBounded(ctx, store, 256, "for-each-ref", "--format=%(objectname)", "refs/aether/base")
		if baseErr != nil || strings.TrimSpace(base) != "" {
			return false, baseErr
		}
		// A store from before refs/aether/base keeps its published tip in
		// lastTreeFile, which initSnapshotStore imports.
		if _, statErr := os.Stat(filepath.Join(store, lastTreeFile)); !errors.Is(statErr, fs.ErrNotExist) {
			return false, statErr
		}
	}
	unlock := e.holdIndexCopies(run)
	err = os.RemoveAll(store)
	unlock()
	if err != nil {
		return false, fmt.Errorf("gitengine: remove snapshot store for session %s: %w", run, err)
	}
	return true, nil
}

// packOwn writes into to one pack of the objects ids names that from reads
// with env, and returns its name, "" when ids is empty, and which of ids it
// holds. index-pack names each object by its content, so the pack holds no
// object under an id a borrowed file claims. One thread each, for hosts short
// of memory.
func (e *Engine) packOwn(ctx context.Context, from string, env []string, to string, ids []string) (name string, held map[string]bool, err error) {
	held = make(map[string]bool)
	if len(ids) == 0 {
		return "", held, nil
	}
	pack, err := e.repoCommand(ctx, from, "-C", from, "-c", "safe.directory=*", "pack-objects", "--stdout", "--threads=1", "-q")
	if err != nil {
		return "", nil, err
	}
	index, err := e.repoCommand(ctx, to, "-C", to, "-c", "safe.directory=*", "index-pack", "--stdin", "--threads=1")
	if err != nil {
		return "", nil, err
	}
	reader, writer := io.Pipe()
	var packErr, indexErr bytes.Buffer
	pack.Env, pack.Stdin, pack.Stdout, pack.Stderr = env, strings.NewReader(strings.Join(ids, "\n")+"\n"), writer, &packErr
	if err = pack.Start(); err != nil {
		return "", nil, fmt.Errorf("gitengine: copy objects from %s: %w", from, err)
	}
	packed := make(chan error, 1)
	go func() {
		waitErr := pack.Wait()
		_ = writer.CloseWithError(waitErr)
		packed <- waitErr
	}()
	index.Env, index.Stdin, index.Stderr = e.gitEnv(), reader, &indexErr
	out, err := index.Output()
	_ = reader.Close()
	if waitErr := <-packed; err == nil && waitErr != nil {
		return "", nil, fmt.Errorf("gitengine: copy objects from %s: %w: %s", from, waitErr, strings.TrimSpace(packErr.String()))
	}
	if err != nil {
		return "", nil, fmt.Errorf("gitengine: copy objects from %s: %w: %s %s", from, err, strings.TrimSpace(indexErr.String()), strings.TrimSpace(packErr.String()))
	}
	_, name, _ = strings.Cut(strings.TrimSpace(string(out)), "\t")
	if !validObjectID(name) {
		return "", nil, fmt.Errorf("gitengine: copy objects from %s: index-pack said %q", from, out)
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	format := "sha1"
	if len(ids[0]) == 64 {
		format = "sha256"
	}
	err = packHolds(ctx, e.cfg.GitPath, filepath.Join(to, "objects", "pack", "pack-"+name+".idx"), format, wanted, held)
	return name, held, err
}

// repackHistory writes into store one pack of what roots reach in it and
// returns its name and the repository the store may borrow from: repo, or
// "" for none. Every object roots reach is listed, none left out; shared
// are those of base, the fork-point tree, that the workspace repository
// the store borrows, lender, or would, repo, lists itself. The store
// borrows repo only when it lacks no listed object and the pack holds
// every one that is not shared under its id; with ownOnly, only one the
// store's own object files hold intact counts, not one it reads through
// lender. Otherwise the pack also holds the listed shared objects, and the
// store borrows nothing; replaced names the first pack, which the caller
// removes.
func (e *Engine) repackHistory(ctx context.Context, key domain.RunID, store string, roots []string, base, lender, repo string, ownOnly bool) (name, lend, replaced string, err error) {
	shared := make(map[string]bool)
	var own, missing []string
	err = e.eachObject(ctx, store, e.gitEnv(), roots, func(id string) {
		if lacked, ok := strings.CutPrefix(id, "?"); ok {
			missing = append(missing, lacked)
			return
		}
		shared[id] = false
		own = append(own, id)
	}, "--missing=print")
	if err == nil {
		err = e.sharedObjects(ctx, cmp.Or(lender, repo), []string{base}, func(id string) {
			if _, listed := shared[id]; listed {
				shared[id] = true
			}
		})
	}
	if err != nil {
		return "", "", "", err
	}
	var fork []string
	own = slices.DeleteFunc(own, func(id string) bool {
		if shared[id] {
			fork = append(fork, id)
		}
		return shared[id]
	})
	if ownOnly {
		inStore, holdErr := e.sessionHolds(ctx, key, store, "", own)
		if holdErr != nil {
			return "", "", "", holdErr
		}
		own = slices.DeleteFunc(own, func(id string) bool {
			if !inStore[id] {
				missing = append(missing, id)
			}
			return !inStore[id]
		})
	}
	name, held, err := e.packOwn(ctx, store, e.gitEnv(), store, own)
	if err != nil {
		return "", "", "", err
	}
	lacking := slices.IndexFunc(own, func(id string) bool { return !held[id] })
	if repo != "" && lacking < 0 && len(missing) == 0 {
		return name, repo, "", nil
	}
	if lacking >= 0 {
		slog.Warn("gitengine: a session's history keeps its own copy of the fork point", "run", string(key), "object", own[lacking])
	} else if len(missing) > 0 {
		slog.Warn("gitengine: a session's history keeps its own copy of the fork point", "run", string(key), "object", missing[0])
	}
	if len(fork) == 0 {
		return name, "", "", nil
	}
	first := name
	own = slices.DeleteFunc(own, func(id string) bool { return !held[id] })
	if name, _, err = e.packOwn(ctx, store, e.gitEnv(), store, append(own, fork...)); err != nil || first == name {
		return name, "", "", err
	}
	return name, "", first, nil
}

// historyPinRoot holds, in a workspace repository, one ref per snapshot store
// that borrows its objects, naming the fork-point tree the store relies on.
// git gc keeps what refs reach, so the tree outlives every branch that held it.
const historyPinRoot = "refs/aether/sessions/"

// shareHistory repacks the store of key to exactly what keep and its
// refs/aether refs reach beyond the fork-point tree, which it then borrows
// from repo under a pin (repackHistory). With repo empty, a repo that lacks
// part of the tree, or a pack that lacks another object those refs reach,
// the store keeps all of it and borrows nothing; with ownOnly, an object
// counts only where the store's own object files hold it intact. Older
// packs, and loose
// objects a pack holds, go, so a caller that can gives every tree the event
// log recorded a ref first. The caller holds repoMaintenanceMu, so no
// evidence prune that started before the pin can drop the tree, and then the
// snapshot lock of key.
func (e *Engine) shareHistory(ctx context.Context, key domain.RunID, store, repo string, ownOnly bool, keep ...string) (err error) {
	base, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/aether/base")
	if err != nil {
		return err
	}
	base = strings.TrimSpace(base)
	if repo != "" && !e.holdsTree(ctx, repo, base) {
		repo = ""
	}
	roots, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", "refs/aether/")
	if err != nil {
		return err
	}
	for _, id := range keep {
		roots += id + "\n"
	}
	if repo != "" {
		pin := historyPinRoot + string(key)
		if _, err = e.git(ctx, repo, "update-ref", pin, base); err != nil {
			return err
		}
		defer func() {
			if borrowed, _ := e.borrowedRepo(store); err != nil && borrowed != repo {
				_, unpinErr := e.git(context.WithoutCancel(ctx), repo, "update-ref", "-d", pin)
				err = errors.Join(err, unpinErr)
			}
		}()
	}
	packs := filepath.Join(store, "objects", "pack")
	old, err := os.ReadDir(packs)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	lender, err := e.borrowedRepo(store)
	if err != nil {
		return err
	}
	name, lend, replaced, err := e.repackHistory(ctx, key, store, strings.Fields(roots), base, lender, repo, ownOnly)
	if err == nil && repo != "" && lend == "" {
		_, err = e.git(ctx, repo, "update-ref", "-d", historyPinRoot+string(key))
	}
	if err != nil {
		return err
	}
	if err = e.switchAlternates(ctx, store, lend, key); err != nil {
		return err
	}
	if lend != "" {
		if err = os.WriteFile(filepath.Join(store, sharedChecked), nil, 0o600); err != nil {
			return fmt.Errorf("gitengine: mark the history of session %s checked: %w", key, err)
		}
	}
	if lender != "" {
		// The store holds its own copy now of all but the fork-point tree,
		// which the pin above keeps, so nothing it reads needs the held pin.
		release, fenceErr := e.fenceRepo(ctx, lender)
		if fenceErr != nil {
			return fenceErr
		}
		_, err = e.git(ctx, lender, "update-ref", "-d", heldPinRoot+string(key))
		release()
		if err != nil {
			return err
		}
		e.forgetHeldPin(key)
	}
	// The new pack is in place before the old ones go, as in git repack -d.
	for _, entry := range old {
		if name == "" || !strings.HasPrefix(entry.Name(), "pack-"+name+".") {
			if err = os.Remove(filepath.Join(packs, entry.Name())); err != nil {
				return err
			}
		}
	}
	for _, ext := range []string{".pack", ".idx", ".rev"} {
		if replaced == "" {
			break
		}
		if err = os.Remove(filepath.Join(packs, "pack-"+replaced+ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_, _, err = e.gitBareBounded(ctx, store, 0, "prune-packed")
	return err
}

// holdsTree reports whether repo has every object of tree.
func (e *Engine) holdsTree(ctx context.Context, repo, tree string) bool {
	_, _, err := e.gitBareBounded(ctx, repo, 0, "rev-list", "--objects", "--quiet", tree)
	return err == nil
}

// switchAlternates makes the store borrow repo's objects, or nothing when
// repo is "". The path is relative, so a moved data directory keeps it, and
// runs between real paths because git resolves it from the store's real
// objects directory. One that git does not follow leaves the store as it was.
func (e *Engine) switchAlternates(ctx context.Context, store, repo string, key domain.RunID) error {
	locks := e.storeLocksOf(key)
	locks.alternates.Lock()
	defer locks.alternates.Unlock()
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
// beyond the tree borrowed, the whole history with borrowed "". An object
// stored as a delta against one the pack leaves out is written whole.
func (e *Engine) reserveShare(ctx context.Context, store, borrowed string) (func(), error) {
	roots, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", "refs/aether/")
	if err != nil {
		return nil, err
	}
	if borrowed != "" {
		roots += "^" + borrowed + "\n"
	}
	objects, err := e.gitInput(ctx, store, e.gitEnv(), []byte(roots), "rev-list", "--objects", "--no-object-names", "--stdin")
	if err != nil {
		return nil, err
	}
	sizes, err := e.gitInput(ctx, store, e.gitEnv(), []byte(objects), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return nil, err
	}
	var size int64
	for field := range strings.FieldsSeq(sizes) {
		n, parseErr := strconv.ParseInt(field, 10, 64)
		if parseErr != nil {
			return nil, fmt.Errorf("gitengine: size of a history object: %w", parseErr)
		}
		size += n
	}
	grant, err := e.reserveVMReceive(store, size)
	if err != nil {
		return nil, err
	}
	if grant < size {
		e.releaseVMReceive(grant)
		return nil, fmt.Errorf("%w: the server has too little free disk", ErrSnapshotStorageLimit)
	}
	return func() { e.releaseVMReceive(grant) }, nil
}

// unpinHistory drops the pins of key, its fork point's and its held
// content's, in repo, the workspace repository its store borrows from, if
// it borrows from one.
func (e *Engine) unpinHistory(ctx context.Context, key domain.RunID, repo string) error {
	if repo == "" {
		return nil
	}
	if _, err := os.Stat(repo); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	unpin := "start\ndelete " + historyPinRoot + string(key) + "\ndelete " + heldPinRoot + string(key) + "\nprepare\ncommit\n"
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
	release, err := e.reserveShare(ctx, store, "")
	if err != nil {
		return err
	}
	defer release()
	return e.shareHistory(ctx, key, store, "", false)
}

// ShareDetachedHistory shares the fork point of each removed checkout's store
// that still holds its own copy, as servers before shareHistory left them,
// with the repository of the workspace workspaceOf names for it, "" for none.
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

func (e *Engine) shareDetachedStore(ctx context.Context, key domain.RunID, workspaceOf func(context.Context, domain.RunID) (domain.WorkspaceID, error)) error {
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
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	lock := e.snapshotLock(key)
	lock.Lock()
	defer lock.Unlock()
	// A checkout still there detaches its own store; a store that borrows
	// already shares.
	for _, path := range []string{checkout, filepath.Join(store, "objects", "info", "alternates")} {
		if _, statErr := os.Stat(path); statErr == nil {
			return nil
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return statErr
		}
	}
	// A first snapshot refused before staging leaves a store with no HEAD.
	if _, err = os.Stat(filepath.Join(store, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	base, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/aether/base")
	if err != nil {
		return err
	}
	base = strings.TrimSpace(base)
	if !e.holdsTree(ctx, repo, base) {
		return nil
	}
	release, err := e.reserveShare(ctx, store, base)
	if err != nil {
		return err
	}
	defer release()
	return e.shareHistory(ctx, key, store, repo, false)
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
		recorded, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", "refs/aether/")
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

// keepOwnHistory is what the store of key keeps when shareHistory failed
// with cause: it borrows nothing from then on, and holds, in packs it
// indexes itself, the objects its refs reach that its own object files or
// checkout's hold intact under their ids, and the fork-point tree as repo
// lists it. The history may then lack objects; it never reads one through
// repo. Each step that fails is logged, and the store still borrows
// nothing.
func (e *Engine) keepOwnHistory(ctx context.Context, key domain.RunID, store, checkout, repo string, cause error) {
	slog.Warn("gitengine: a session's history keeps only what it holds intact and borrows nothing", "run", string(key), "error", cause)
	fail := func(err error) {
		slog.Warn("gitengine: a session's history may lack objects", "run", string(key), "error", err)
	}
	if err := e.switchAlternates(ctx, store, "", key); err != nil {
		fail(err)
		return
	}
	if err := e.unpinHistory(ctx, key, repo); err != nil {
		fail(err)
	}
	roots, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", "refs/aether/")
	if err != nil || roots == "" {
		fail(err)
		return
	}
	base, _, baseErr := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/aether/base")
	scratch, err := e.ownObjectsScratch(ctx, key, store, checkout, len(strings.Fields(roots)[0]))
	if err != nil {
		fail(err)
		return
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	var listed []string
	if err = e.eachObject(ctx, scratch, e.gitEnv(), strings.Fields(roots), func(id string) {
		listed = append(listed, strings.TrimPrefix(id, "?"))
	}, "--missing=print"); err != nil {
		fail(err)
	}
	held := make(map[string]bool)
	if err = e.hashObjects(ctx, scratch, listed, held); err != nil {
		fail(err)
	}
	var fork []string
	if repo != "" && baseErr == nil {
		wanted := make(map[string]bool, len(listed))
		for _, id := range listed {
			wanted[id] = !held[id]
		}
		err = e.sharedObjects(ctx, repo, []string{strings.TrimSpace(base)}, func(id string) {
			if wanted[id] {
				fork = append(fork, id)
			}
		})
		if err != nil {
			fail(err)
		}
	}
	packs := filepath.Join(store, "objects", "pack")
	old, err := os.ReadDir(packs)
	if err != nil {
		fail(err)
		return
	}
	own, _, err := e.packOwn(ctx, scratch, e.gitEnv(), store, slices.Sorted(maps.Keys(held)))
	if err != nil {
		fail(err)
		return
	}
	shared, _, err := e.packOwn(ctx, repo, e.gitEnv(), store, fork)
	if err != nil {
		fail(err)
		return
	}
	for _, entry := range old {
		if kept := slices.ContainsFunc([]string{own, shared}, func(name string) bool {
			return name != "" && strings.HasPrefix(entry.Name(), "pack-"+name+".")
		}); !kept {
			if err = os.Remove(filepath.Join(packs, entry.Name())); err != nil {
				fail(err)
			}
		}
	}
	if _, _, err = e.gitBareBounded(ctx, store, 0, "prune-packed"); err != nil {
		fail(err)
	}
}
