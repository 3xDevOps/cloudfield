package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// snapshotStoreSuffix names the per-run object store that holds diff
// snapshot trees. It sits beside the run checkout rather than inside it,
// the same sidecar convention runMetaPath uses: only <CheckoutsDir>/<runID>
// is mounted into the run container, and the checkout's .git belongs to the
// run's user.
const snapshotStoreSuffix = ".diffsnap"

// lastTreeFile is the pre-retention published-tip marker. Existing stores
// migrate it to Git refs on their first capture or historical range read.
const lastTreeFile = "last"

// MaxEvidenceInputBytes bounds the content one evidence capture may add to
// the workspace repository: the blobs of the captured tree that repository
// does not already hold.
const MaxEvidenceInputBytes = 64 << 20

// MaxSnapshotInputBytes bounds the content one snapshot may stage that the
// workspace repository does not already hold, not live filesystem use.
const MaxSnapshotInputBytes = 128 << 20

func (e *Engine) checkStagedBounds(ctx context.Context, run domain.RunID, checkout, index string) error {
	tree, _, err := e.gitStaged(ctx, checkout, index, 256, "write-tree")
	if err != nil {
		return err
	}
	held, err := e.heldRepo(run)
	if err != nil {
		return err
	}
	return e.checkStagedTree(ctx, checkout, filepath.Dir(index), held, strings.TrimSpace(tree), MaxSnapshotInputBytes, ErrSnapshotStorageLimit, true, 0)
}

// snapshotStorePath validates run and returns its snapshot store path
// without checking existence.
func (e *Engine) snapshotStorePath(run domain.RunID) (string, error) {
	path, err := e.checkoutPath(run)
	if err != nil {
		return "", err
	}
	return path + snapshotStoreSuffix, nil
}

func (e *Engine) snapshotLock(run domain.RunID) ctxMutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.snapshotLocks == nil {
		e.snapshotLocks = make(map[domain.RunID]ctxMutex)
	}
	lock := e.snapshotLocks[run]
	if lock == nil {
		lock = make(ctxMutex, 1)
		e.snapshotLocks[run] = lock
	}
	return lock
}

// checkCaptureBounds is the live-checkout preflight for the files `git add
// -A` into index is about to read. Git supplies the set, while the rooted
// checkout API supplies file metadata and content without following
// symlinks or opening special files. The immutable tree is checked again
// after staging.
//
// With no workspace repository it sums every tracked and untracked file, as
// the checkout's own index lists them. Otherwise it takes the untracked
// files and the tracked ones whose stat differs from index, which git add
// must read: their sum may not pass the free disk, and when it passes limit
// it counts the ones whose content the workspace repository lacks, so a
// file that is only stat-dirty counts nothing. keepIDs keeps the blob ids it
// read for the next capture of run; only a caller holding run's snapshot
// lock sets it, so a checkout removal, which deletes them under that lock,
// cannot race a write.
//
// At ErrSnapshotStorageLimit, once the sum passes limit, the files that
// alone pass it and that the checkout's own index does not track are taken
// out of the sum unread and returned: the caller stages without them
// (stageCheckout).
func (e *Engine) checkCaptureBounds(ctx context.Context, run domain.RunID, checkout, index string, held heldContent, limit uint64, limitErr error, keepIDs bool) ([]treeEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if got, err := e.checkoutRunID(checkout); err != nil {
		return nil, err
	} else if got != run {
		return nil, fmt.Errorf("gitengine: checkout %s does not match session %s", checkout, run)
	}
	free, err := disk.Free(checkout)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot inspect free disk", limitErr)
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkout for session %s: %w", run, err)
	}
	defer func() { _ = root.Close() }()
	listingLimit := int(limit) + (1 << 20)
	var paths []string
	if held.none() {
		listing, over, listErr := e.gitCheckoutBounded(ctx, run, checkout, listingLimit,
			"ls-files", "-z", "--cached", "--others", "--exclude-standard")
		if listErr != nil {
			return nil, fmt.Errorf("gitengine: list evidence input for session %s: %w", run, listErr)
		}
		if over {
			return nil, fmt.Errorf("%w: staged file listing exceeds %d bytes", limitErr, listingLimit)
		}
		paths = strings.Split(listing, "\x00")
	} else if paths, err = e.changedFiles(ctx, run, root, checkout, index, listingLimit, limitErr); err != nil {
		return nil, err
	}
	var total uint64
	var files []treeEntry
	seen := make(map[string]struct{})
	for _, path := range paths {
		if path == "" {
			continue
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		if err = checkStagedPath(path); err != nil {
			return nil, err
		}
		info, statErr := root.Lstat(filepath.FromSlash(path))
		if errors.Is(statErr, os.ErrNotExist) || statErr != nil && underNonDirectory(root, path) {
			continue
		}
		if statErr != nil {
			return nil, fmt.Errorf("gitengine: inspect staged file %q: %w", path, statErr)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		info, statErr = regularFile(root, path)
		if statErr != nil {
			return nil, statErr
		}
		if info == nil {
			continue
		}
		size := uint64(info.Size())
		if held.none() && size > limit-total {
			return nil, fmt.Errorf("%w: retained Git input exceeds %d bytes", limitErr, limit)
		}
		total += size
		files = append(files, treeEntry{path: path, size: size, stat: statOf(info)})
	}
	var leftOut []treeEntry
	if limitErr == ErrSnapshotStorageLimit && total > limit {
		leave, leaveErr := e.untrackedOver(ctx, run, checkout, files, limit)
		if leaveErr != nil {
			return nil, leaveErr
		}
		files = slices.DeleteFunc(files, func(file treeEntry) bool {
			if leave[file.path] {
				leftOut = append(leftOut, file)
				total -= file.size
			}
			return leave[file.path]
		})
	}
	if total > free {
		return nil, fmt.Errorf("%w: insufficient free disk for staged input", limitErr)
	}
	if total <= limit {
		return leftOut, nil
	}
	e.mu.Lock()
	known := e.captureIDs[run]
	e.mu.Unlock()
	format, err := e.checkoutObjectFormat(checkout)
	if err != nil {
		return nil, err
	}
	need, found, ids, err := e.newFileBytes(ctx, root, held, format, files, limit, known)
	if err != nil {
		return nil, unanswered(err, limitErr, limit)
	}
	if keepIDs {
		e.mu.Lock()
		e.captureIDs[run] = ids
		e.mu.Unlock()
	}
	if need > limit {
		return nil, newContentError(limitErr, held, need, limit, found, true)
	}
	return leftOut, nil
}

// regularFile stats the regular file at path in root; nil for a missing
// path, a symlink, a special file or a path under a symlink or a file,
// which git add treats as gone.
func regularFile(root *os.Root, path string) (os.FileInfo, error) {
	file, err := rootfs.Open(root, path)
	if errors.Is(err, fs.ErrNotExist) || err != nil && underNonDirectory(root, path) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gitengine: open staged file %q: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("gitengine: stat staged file %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	if info.Size() < 0 {
		return nil, fmt.Errorf("gitengine: negative file size for %q", path)
	}
	return info, nil
}

// checkStagedPath refuses a path Git listed that is not a plain relative path
// inside the checkout: absolute, ".", or with a ".." component.
func checkStagedPath(path string) error {
	rel := filepath.FromSlash(path)
	if !filepath.IsLocal(rel) || rel == "." || slices.Contains(strings.Split(rel, string(filepath.Separator)), "..") {
		return fmt.Errorf("gitengine: Git returned an invalid staged path %q", path)
	}
	return nil
}

// underNonDirectory reports whether a parent of path in root is not a
// directory, such as a directory replaced by a symlink to another one.
func underNonDirectory(root *os.Root, path string) bool {
	for dir := filepath.Dir(filepath.FromSlash(path)); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		if info, err := root.Lstat(dir); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// checkTreeBounds checks a tree in the Git directory dir, whose objects env
// may point elsewhere: the blobs it names that held's repository lacks may
// not pass limit, or with no repository all of its blobs. It streams
// `ls-tree -r -t -l -z` and stops git the moment the raw listing passes a
// bound above limit, so a tree whose recursive expansion is huge (few
// objects, deep fan-out) fails fast. -t
// prints every subtree it descends into, so even a bomb of empty folders
// that holds no blob still drives the listing past the bound. The first
// listing keeps only a sum; only a tree over limit is listed again to look
// up its distinct blobs. It does not look at free disk, as the server's
// check of a VM's tree never did.
func (e *Engine) checkTreeBounds(ctx context.Context, dir string, env []string, held heldContent, tree string, limit uint64, limitErr error) error {
	_, err := e.treeNeed(ctx, dir, env, held, tree, limit, limitErr, false)
	return err
}

// checkStagedTree is checkTreeBounds for a tree just staged from checkout
// into dir, counting regular files only when regular is set, as main's
// staged check did. copied, the bytes of copies staging wrote of objects
// already held (copiedBytes), counts against limit beside them. It refuses
// when the bytes it counts pass the checkout's free disk.
func (e *Engine) checkStagedTree(ctx context.Context, checkout, dir string, held heldContent, tree string, limit uint64, limitErr error, regular bool, copied uint64) error {
	need, err := e.treeNeed(ctx, dir, nil, held, tree, limit, limitErr, regular)
	if err != nil {
		return err
	}
	if need+copied > limit {
		return fmt.Errorf("%w: retained Git input exceeds %d bytes", limitErr, limit)
	}
	need += copied
	free, err := disk.Free(checkout)
	if err != nil {
		return fmt.Errorf("%w: cannot inspect free disk", limitErr)
	}
	if need > free {
		return fmt.Errorf("%w: insufficient free disk for staged input", limitErr)
	}
	return nil
}

// treeBytes is the sum checkTreeBounds takes of tree, or of a commit's,
// counting every blob, as for a VM's tree.
func (e *Engine) treeBytes(ctx context.Context, store, tree string, limit uint64, limitErr error) (uint64, error) {
	if !validObjectID(tree) {
		return 0, ErrInvalidObjectID
	}
	w, err := e.listTree(ctx, store, nil, tree, limit, limitErr, true, false, false)
	if err != nil {
		return 0, err
	}
	return w.total, nil
}

// treeNeed is checkTreeBounds's count: the bytes of the tree's blobs it
// takes as new, all of them while they do not pass limit. regular counts
// only regular files.
func (e *Engine) treeNeed(ctx context.Context, dir string, env []string, held heldContent, tree string, limit uint64, limitErr error, regular bool) (uint64, error) {
	if !validObjectID(tree) {
		return 0, ErrInvalidObjectID
	}
	w, err := e.listTree(ctx, dir, env, tree, limit, limitErr, held.none(), false, regular)
	if err != nil {
		return 0, err
	}
	need := w.total
	if need > limit {
		if w, err = e.listTree(ctx, dir, env, tree, limit, limitErr, false, true, regular); err != nil {
			return 0, err
		}
		ids := make([]string, 0, len(w.blobs))
		for id := range w.blobs {
			ids = append(ids, id)
		}
		missing, missingErr := e.lacked(ctx, held, ids)
		if missingErr != nil {
			return 0, unanswered(missingErr, limitErr, limit)
		}
		need = 0
		var found []treeEntry
		for id, entry := range w.blobs {
			if missing[id] {
				need += entry.size
				found = append(found, entry)
			}
		}
		if need > limit {
			return 0, newContentError(limitErr, held, need, limit, largest(found), false)
		}
	}
	return need, nil
}

// listTree runs one bounded listing of tree, with env, or the engine's own
// environment when env is nil. refuse stops it once its blobs pass limit;
// collect keeps its distinct blobs; regular skips every blob that is not a
// regular file.
func (e *Engine) listTree(ctx context.Context, dir string, env []string, tree string, limit uint64, limitErr error, refuse, collect, regular bool) (*treeBoundWriter, error) {
	listCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := &treeBoundWriter{limit: limit, refuse: refuse, regular: regular, listingLimit: limit + (1 << 20), limitErr: limitErr, cancel: cancel}
	if collect {
		w.blobs = make(map[string]treeEntry)
	}
	cmd, err := e.repoCommand(listCtx, dir, "-C", dir, "-c", "safe.directory=*", "-c", "core.quotePath=false",
		"ls-tree", "-r", "-t", "-l", "-z", tree, "--")
	if err != nil {
		return nil, err
	}
	cmd.Env = env
	if env == nil {
		cmd.Env = e.gitEnv()
	}
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if w.err != nil {
		return nil, w.err
	}
	if runErr != nil {
		return nil, fmt.Errorf("gitengine: list snapshot input: %w: %s", runErr, strings.TrimSpace(stderr.String()))
	}
	return w, nil
}

// treeBoundWriter parses a streamed NUL-delimited ls-tree listing and cancels
// its command once the listing passes its bound. git then exits on the
// cancelled context rather than finishing the (possibly enormous) listing.
type treeBoundWriter struct {
	limit        uint64
	refuse       bool
	regular      bool
	listingLimit uint64
	limitErr     error
	cancel       context.CancelFunc
	seen         uint64
	total        uint64
	blobs        map[string]treeEntry
	rest         []byte
	err          error
}

func (w *treeBoundWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return len(p), nil
	}
	if w.seen += uint64(len(p)); w.seen > w.listingLimit {
		w.fail(fmt.Errorf("%w: snapshot listing exceeds %d bytes", w.limitErr, w.listingLimit))
		return len(p), nil
	}
	data := p
	if len(w.rest) > 0 {
		data = append(w.rest, p...)
	}
	for {
		i := bytes.IndexByte(data, 0)
		if i < 0 {
			break
		}
		if err := w.record(data[:i]); err != nil {
			w.fail(err)
			return len(p), nil
		}
		data = data[i+1:]
	}
	w.rest = append(w.rest[:0], data...)
	return len(p), nil
}

// record adds one listing entry's blob to the sum, and keeps it when the
// writer collects blobs.
func (w *treeBoundWriter) record(rec []byte) error {
	tab := bytes.IndexByte(rec, '\t')
	if tab < 0 {
		return nil
	}
	fields := strings.Fields(string(rec[:tab]))
	if len(fields) != 4 || fields[1] != "blob" {
		return nil
	}
	if w.regular && fields[0] != "100644" && fields[0] != "100755" {
		return nil
	}
	size, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return fmt.Errorf("gitengine: parse snapshot size %q: %w", fields[3], err)
	}
	if w.refuse && size > w.limit-w.total {
		return fmt.Errorf("%w: retained Git input exceeds %d bytes", w.limitErr, w.limit)
	}
	w.total += size
	if _, ok := w.blobs[fields[2]]; w.blobs != nil && !ok {
		w.blobs[fields[2]] = treeEntry{id: fields[2], path: string(rec[tab+1:]), size: size}
	}
	return nil
}

func (w *treeBoundWriter) fail(err error) {
	w.err = err
	w.cancel()
}

func (e *Engine) writeSnapshotTreeLocked(ctx context.Context, run domain.RunID, checkout string) (string, error) {
	tree, _, _, err := e.stageSnapshotTreeLocked(ctx, run, checkout, MaxSnapshotInputBytes, ErrSnapshotStorageLimit)
	return tree, err
}

// stageSnapshotTreeLocked stages the checkout into the run's snapshot store
// and retains the tree, refusing with limitErr when the content the
// workspace repository lacks passes limit; fresh reports that the tree had
// no history ref before, and leftOut the files checkCaptureBounds left out
// of it. The caller holds the run's snapshot lock.
func (e *Engine) stageSnapshotTreeLocked(ctx context.Context, run domain.RunID, checkout string, limit uint64, limitErr error) (result string, fresh bool, leftOut []treeEntry, resultErr error) {
	held, err := e.heldRepo(run)
	if err != nil {
		return "", false, nil, err
	}
	if held.none() {
		// Counting every file needs no staging index, so a refusal leaves
		// the store untouched.
		if _, err = e.checkCaptureBounds(ctx, run, checkout, "", held, limit, limitErr, false); err != nil {
			return "", false, nil, err
		}
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", false, nil, err
	}
	if err = e.initSnapshotStore(ctx, run, checkout, store); err != nil {
		return "", false, nil, err
	}
	index, err := e.scratchIndex(ctx, store, checkout, run)
	if err != nil {
		return "", false, nil, err
	}
	defer func() {
		if resultErr == nil {
			return
		}
		// Discard the failed staging index, but never prune objects: legacy
		// recorded intervals may predate the durable per-tree catalog.
		if removeErr := os.Remove(index); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			resultErr = errors.Join(resultErr, removeErr)
		}
	}()
	// Every writer holds snapshotLock, so an index lock here is stale:
	// left by a git killed at the snapshot timeout or by a server crash.
	if rmErr := os.Remove(index + ".lock"); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return "", false, nil, fmt.Errorf("gitengine: clear stale index lock for session %s: %w", run, rmErr)
	}
	if !held.none() {
		if leftOut, err = e.checkCaptureBounds(ctx, run, checkout, index, held, limit, limitErr, true); err != nil {
			return "", false, nil, err
		}
	}
	before, err := storeLooseObjects(store)
	if err != nil {
		return "", false, nil, err
	}
	if err = e.stageCheckout(ctx, checkout, index, leftOut); err != nil {
		return "", false, nil, err
	}
	// A tree id is 64 bytes at most; the cap only keeps a surprising reply
	// from being kept whole.
	out, _, err := e.gitStaged(ctx, checkout, index, 256, "write-tree")
	if err != nil {
		return "", false, nil, err
	}
	copied, err := e.copiedBytes(ctx, store, held, before)
	if err != nil {
		return "", false, nil, unanswered(err, limitErr, limit)
	}
	tree := strings.TrimSpace(out)
	if !validObjectID(tree) {
		return "", false, nil, fmt.Errorf("gitengine: git write-tree for session %s returned %q, not an object id", run, tree)
	}
	// Container evidence is copied by retainNewObjects, which charges every
	// blob the workspace repository lacks, symlinks included; counting the
	// same set here refuses before the tree is retained. The server counts a
	// VM's tree again the same way.
	everyBlob := held.relay != "" || held.repo != "" && limitErr == ErrEvidenceStorageLimit
	if err = e.checkStagedTree(ctx, checkout, store, held, tree, limit, limitErr, !everyBlob, copied); err != nil {
		return "", false, nil, err
	}
	if fresh, err = e.retainSnapshot(ctx, store, tree); err != nil {
		return "", false, nil, err
	}
	return tree, fresh, leftOut, nil
}

// storeLooseObjects is the size of each loose object in store, by id.
func storeLooseObjects(store string) (map[string]int64, error) {
	objects := filepath.Join(store, "objects")
	sizes := map[string]int64{}
	folders, err := os.ReadDir(objects)
	if err != nil {
		return nil, fmt.Errorf("gitengine: list the objects of %s: %w", store, err)
	}
	for _, folder := range folders {
		if len(folder.Name()) != 2 || !folder.IsDir() {
			continue
		}
		files, readErr := os.ReadDir(filepath.Join(objects, folder.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("gitengine: list the objects of %s: %w", store, readErr)
		}
		for _, file := range files {
			if info, infoErr := file.Info(); infoErr == nil && info.Mode().IsRegular() {
				sizes[folder.Name()+file.Name()] = info.Size()
			}
		}
	}
	return sizes, nil
}

// copiedBytes is the size of the loose objects staging wrote into store
// since before that held's repository already holds: copies git writes
// when a view keeps it from refreshing an object's time, which the count of
// new content does not see. With nothing held, every staged file was
// counted already. Without a view git writes no such copies; a server that
// cannot say what it holds leaves them uncounted rather than refusing.
func (e *Engine) copiedBytes(ctx context.Context, store string, held heldContent, before map[string]int64) (uint64, error) {
	if e.view == nil || held.none() {
		return 0, nil
	}
	after, err := storeLooseObjects(store)
	if err != nil {
		return 0, err
	}
	var ids []string
	for id := range after {
		if _, ok := before[id]; !ok && validObjectID(id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	missing, err := e.lacked(ctx, held, ids)
	if errors.Is(err, ErrServerOutdated) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var copied uint64
	for _, id := range ids {
		if !missing[id] {
			copied += uint64(after[id])
		}
	}
	return copied, nil
}

// lastSnapshotTree reads the published boundary, including legacy stores.
func (e *Engine) lastSnapshotTree(run domain.RunID) string {
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	if tree, _, err := e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", snapshotPublishedRef); err == nil {
		return strings.TrimSpace(tree)
	}
	data, _ := os.ReadFile(filepath.Join(store, lastTreeFile))
	tree := strings.TrimSpace(string(data))
	if validObjectID(tree) {
		return tree
	}
	return ""
}

// writeWatchSnapshot keeps the last durable interval and a bounded inflight
// interval pinned through event publication and ref acknowledgement. A failed
// acknowledgement retries the same interval before accepting another watch
// tree; unrelated evidence staging may safely move the generic latest ref.
// base, when set, is the commit the interval's stats are measured against;
// its tree is pinned with the interval and becomes refs/cloudfield/upstream in
// the same transaction that publishes the tree, so the two never split.
// publish is given the largest files staging left out of the tree; none for
// a recovered inflight tree, which no staging made this time.
func (e *Engine) writeWatchSnapshot(ctx context.Context, run domain.RunID, checkout, base, head string, publish func(string, string, []events.DiffLeftOut) error) (string, error) {
	var leftOut []events.DiffLeftOut
	return e.recordWatchSnapshot(ctx, 0, run, base, head, func() (string, bool, error) {
		tree, fresh, files, err := e.stageSnapshotTreeLocked(ctx, run, checkout, MaxSnapshotInputBytes, ErrSnapshotStorageLimit)
		for _, file := range largest(files) {
			leftOut = append(leftOut, events.DiffLeftOut{Path: file.path, Size: int64(file.size)})
		}
		return tree, fresh, err
	}, func(tree, observed string) error { return publish(tree, observed, leftOut) })
}

// recordWatchSnapshot is writeWatchSnapshot with the tree of the interval
// coming from stage, which runs under the run's snapshot lock and reports
// whether it gave the tree its history ref. Its own steps, the lock wait and
// each ref update among them, each run within step unless it is zero.
func (e *Engine) recordWatchSnapshot(ctx context.Context, step time.Duration, run domain.RunID, base, head string, stage func() (string, bool, error), publish func(string, string) error) (string, error) {
	next, end := recordSteps(ctx, step)
	defer end()
	lock := e.snapshotLock(run)
	if err := lock.LockContext(next()); err != nil {
		return "", fmt.Errorf("gitengine: wait for the snapshot lock of session %s: %w", run, err)
	}
	defer lock.Unlock()
	ctx = next()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(store, 0o700); err != nil {
		return "", err
	}
	if err = clearSnapshotLocks(store, "packed-refs", snapshotInflightParentRef, snapshotInflightTreeRef,
		snapshotInflightFreshRef, snapshotInflightHeadRef, snapshotInflightUpstreamRef,
		snapshotPublishedRef, snapshotPublishedHeadRef, snapshotUpstreamRef, "refs/cloudfield/previous"); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(store, "history-gap"), []byte("1\n"), 0o600); err != nil {
		return "", err
	}
	if err = os.Remove(filepath.Join(store, "packed-refs.new")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("gitengine: clear interrupted packed refs: %w", err)
	}
	const clearInflight = "start\ndelete " + snapshotInflightHeadRef + "\ndelete " + snapshotInflightParentRef + "\ndelete " + snapshotInflightTreeRef +
		"\ndelete " + snapshotInflightUpstreamRef + "\ndelete " + snapshotInflightFreshRef + "\n"
	var tree, previous, upstream, freshTree, observed string
	if _, err = os.Stat(filepath.Join(store, "HEAD")); err == nil {
		refs, _, refsErr := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(refname) %(objectname)", "refs/cloudfield/inflight/")
		if refsErr != nil {
			return "", refsErr
		}
		for _, line := range strings.Split(strings.TrimSpace(refs), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 2 {
				continue
			}
			switch fields[0] {
			case snapshotInflightHeadRef:
				observed = fields[1]
			case snapshotInflightParentRef:
				previous = fields[1]
			case snapshotInflightTreeRef:
				tree = fields[1]
			case snapshotInflightUpstreamRef:
				upstream = fields[1]
			case snapshotInflightFreshRef:
				freshTree = fields[1]
			}
		}
		// Git commits loose refs one at a time. Without both endpoints
		// replay is impossible. Keep the gap and restage from published.
		if (tree == "" || previous == "") && (tree != "" || previous != "" || observed != "" || upstream != "" || freshTree != "") {
			if _, err = e.gitInput(next(), store, e.gitEnv(), []byte(clearInflight+"prepare\ncommit\n"), "update-ref", "--stdin"); err != nil {
				return "", err
			}
			tree, previous, observed, upstream, freshTree = "", "", "", "", ""
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	fresh := tree != "" && freshTree == tree
	if tree == "" {
		observed = head
		tree, fresh, err = stage()
		if err != nil {
			return "", err
		}
		ctx = next()
		previous, _, err = e.gitBareBounded(ctx, store, 256, "for-each-ref", "--format=%(objectname)", snapshotPublishedRef)
		if err != nil {
			return "", err
		}
		previous = strings.TrimSpace(previous)
		if previous == "" {
			previous, _, err = e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", "refs/cloudfield/base")
			if err != nil {
				return "", err
			}
			previous = strings.TrimSpace(previous)
		}
		if base != "" {
			upstream, _, err = e.gitBareBounded(ctx, store, 256, "rev-parse", "--verify", base+"^{tree}")
			if err != nil {
				return "", err
			}
			upstream = strings.TrimSpace(upstream)
		}
		// Install the pins before Publish so a delivered event followed by
		// a ref-lock failure retries exactly the same interval after restart.
		transaction := "start\nupdate " + snapshotInflightParentRef + " " + previous +
			"\nupdate " + snapshotInflightTreeRef + " " + tree + "\n"
		if observed != "" {
			transaction += "update " + snapshotInflightHeadRef + " " + observed + "\n"
		}
		if upstream != "" {
			transaction += "update " + snapshotInflightUpstreamRef + " " + upstream + "\n"
		}
		if fresh {
			transaction += "update " + snapshotInflightFreshRef + " " + tree + "\n"
		}
		transaction += "prepare\ncommit\n"
		if _, pinErr := e.gitInput(next(), store, e.gitEnv(), []byte(transaction), "update-ref", "--stdin"); pinErr != nil {
			return "", pinErr
		}
	}
	if publish != nil {
		if publishErr := vmErr(publish(tree, observed)); publishErr != nil {
			if errors.Is(publishErr, ErrSnapshotStorageLimit) {
				// The server refused the tree for its size, so retrying it
				// cannot succeed: the next change stages a tree afresh. The
				// history ref this staging gave it goes too; one an earlier,
				// accepted interval gave it stays.
				unpin := clearInflight
				if fresh {
					unpin += "delete " + snapshotHistoryRoot + tree + "\n"
				}
				if tree != previous {
					unpin += "update refs/cloudfield/latest " + previous + "\n"
				}
				if lockErr := clearSnapshotLocks(store, "refs/cloudfield/latest", snapshotHistoryRoot+tree); lockErr != nil {
					return "", errors.Join(publishErr, lockErr)
				}
				unpin += "prepare\ncommit\n"
				if _, unpinErr := e.gitInput(next(), store, e.gitEnv(), []byte(unpin), "update-ref", "--stdin"); unpinErr != nil {
					return "", errors.Join(publishErr, unpinErr)
				}
			}
			return "", publishErr
		}
	}
	// A crash or ref-lock failure must leave the complete old interval, not
	// a new previous paired with an old published tip. If the event succeeds
	// but this transaction fails, the gap remains for conservative replay.
	transaction := "start\n"
	if previous != "" && previous != tree {
		transaction += "update refs/cloudfield/previous " + previous + "\n"
		if err = clearSnapshotLocks(store, snapshotHistoryRoot+previous, snapshotHistoryRoot+tree); err != nil {
			return "", err
		}
		// Older stores may have retained these endpoints only through the
		// interval pins. Give both durable refs before releasing the pins.
		for _, endpoint := range []string{previous, tree} {
			transaction += "update " + snapshotHistoryRoot + endpoint + " " + endpoint + "\n"
		}
	}
	if upstream != "" {
		transaction += "update " + snapshotUpstreamRef + " " + upstream +
			"\ndelete " + snapshotInflightUpstreamRef + "\n"
	}
	// The staged branch can advance independently of the file watcher.
	// A retried interval must keep the HEAD seen when its tree was staged.
	if observed != "" {
		transaction += "update " + snapshotPublishedHeadRef + " " + observed + "\ndelete " + snapshotInflightHeadRef + "\n"
	} else {
		transaction += "delete " + snapshotPublishedHeadRef + "\n"
	}
	transaction += "update " + snapshotPublishedRef + " " + tree +
		"\ndelete " + snapshotInflightParentRef + "\ndelete " + snapshotInflightTreeRef +
		"\ndelete " + snapshotInflightFreshRef + "\nprepare\ncommit\n"
	if _, acknowledgeErr := e.gitInput(next(), store, e.gitEnv(), []byte(transaction), "update-ref", "--stdin"); acknowledgeErr != nil {
		return "", acknowledgeErr
	}
	if removeErr := os.Remove(filepath.Join(store, "history-gap")); removeErr != nil {
		return tree, removeErr
	}
	return tree, nil
}

// removeRunHistory explicitly deletes the run's checkout, identity and diff
// history. Unlike RemoveRunCheckout it does not first pack the snapshot store,
// which is deleted too. The checkout goes first: while it exists, rendering a
// live patch recreates the store. It stops the watcher and serializes with
// captures and readers; missing paths are safe.
func (e *Engine) removeRunHistory(ctx context.Context, run domain.RunID) error {
	checkout, err := e.checkoutPath(run)
	if err != nil {
		return err
	}
	meta, err := e.runMetaPath(run)
	if err != nil {
		return err
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	e.stopDiffWatch(run, false)
	e.forgetChecks(run)
	// Unpinning rewrites packed-refs, which an evidence prune's gc locks.
	e.repoMaintenanceMu.Lock()
	defer e.repoMaintenanceMu.Unlock()
	lock := e.snapshotLock(run)
	lock.Lock()
	defer lock.Unlock()
	if contextErr := ctx.Err(); contextErr != nil {
		return contextErr
	}
	// The checkout goes after every git reading its index copy; the store
	// locks are let go before the fence, which a fence holder may take them
	// under.
	unlock, err := e.holdIndexCopies(ctx, run)
	if err != nil {
		return err
	}
	removeErr := e.cfg.RemoveCheckout(ctx, checkout)
	unlock()
	if removeErr != nil {
		return fmt.Errorf("gitengine: remove checkout for session %s: %w", run, removeErr)
	}
	e.mu.Lock()
	delete(e.captureIDs, run)
	e.mu.Unlock()
	if err = e.forgetForkPoint(ctx, run); err != nil {
		return fmt.Errorf("gitengine: forget the fork point of session %s: %w", run, err)
	}
	if metaErr := os.Remove(meta); metaErr != nil && !errors.Is(metaErr, os.ErrNotExist) {
		return fmt.Errorf("gitengine: remove session metadata for %s: %w", run, metaErr)
	}
	// A held pin made between the unpin and the store's removal would
	// outlive both.
	lender, err := e.borrowedRepo(store)
	if err != nil {
		return fmt.Errorf("gitengine: release the fork point of session %s: %w", run, err)
	}
	release, err := e.fenceRepo(ctx, lender)
	if err != nil {
		return err
	}
	defer release()
	if unpinErr := e.unpinHistory(ctx, run, lender); unpinErr != nil {
		return fmt.Errorf("gitengine: release the fork point of session %s: %w", run, unpinErr)
	}
	if unlock, err = e.holdIndexCopies(ctx, run); err != nil {
		return err
	}
	removeErr = os.RemoveAll(store)
	unlock()
	if removeErr != nil {
		return fmt.Errorf("gitengine: remove snapshot store for session %s: %w", run, removeErr)
	}
	return e.forgetNotCurrent(ctx, run)
}

// requireSnapshotTree checks that id names a tree object the run's snapshot
// store can resolve. An id the store no longer holds is
// ErrSnapshotTreeMissing: git rev-parse --verify --quiet exits 1 for that,
// which is an answer, not a failure, so it is not confused with a git that
// broke. An id that resolves to something else - a commit from the history
// the checkout was cloned with, say - is ErrInvalidObjectID: the ends of a
// range are snapshot trees off run.diff events, and peeling a committish
// here would render diffs the timeline never offered. cat-file cannot carry
// the existence check on its own; it exits 128 on a missing object, which
// is indistinguishable from a real git failure.
func (e *Engine) requireSnapshotTree(ctx context.Context, store, id string) error {
	// The ^{object} peel is what forces the lookup: rev-parse --verify on a
	// bare full-length id echoes it back without asking the database
	// anything, so the all-zero id would sail through.
	if _, _, err := e.gitBareBounded(ctx, store, 0, "rev-parse", "--verify", "--quiet", id+"^{object}"); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return fmt.Errorf("%w: %s", ErrSnapshotTreeMissing, id)
		}
		return err
	}
	out, _, err := e.gitBareBounded(ctx, store, 64, "cat-file", "-t", id)
	if err != nil {
		return err
	}
	if kind := strings.TrimSpace(out); kind != "tree" {
		return fmt.Errorf("%w: %s is a %s, not a snapshot tree", ErrInvalidObjectID, id, kind)
	}
	return nil
}

// scratchObjects lays out a git scratch object store at dir for the given
// checkout and returns the index path inside it, which callers pass to
// gitStaged as GIT_INDEX_FILE. The file itself is not created: a command
// that only reads objects (a tree-to-tree diff, an object-type check) never
// touches it. Both the patch renderer's temporary store and a run's
// persistent snapshot store use this layout.
//
// The checkout's objects are read from its reader (checkoutReader), brought
// up to date first, which the scratch directory's alternates file names,
// not GIT_ALTERNATE_OBJECT_DIRECTORIES: that env var is colon-split with no
// quoting, so a data dir containing ':' would break it apart. Nothing under
// the checkout's .git is written - crucial because run provisioning chowned
// it to the run's user, and objects or fan-out directories created here as
// the server user would leave the agent unable to commit.
//
// A store that borrows a workspace repository's objects is the history of a
// removed checkout and is left as it is: a checkout read racing that removal
// must not point it at objects that are about to go.
func (e *Engine) scratchObjects(ctx context.Context, dir, checkout string, run domain.RunID) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	locks := e.storeLocksOf(run)
	if err := locks.alternates.LockContext(ctx); err != nil {
		return "", fmt.Errorf("gitengine: wait for the checkout reader of session %s: %w", run, err)
	}
	defer locks.alternates.Unlock()
	if repo, err := e.borrowedRepo(dir); err != nil || repo != "" {
		return filepath.Join(dir, "index"), err
	}
	return e.borrowCheckoutReader(ctx, dir, checkout, run)
}

// borrowCheckoutReader points dir's objects at run's checkout reader, which
// is up to date once it returns. The caller holds run's alternates lock.
func (e *Engine) borrowCheckoutReader(ctx context.Context, dir, checkout string, run domain.RunID) (string, error) {
	objects, err := e.checkoutReader(ctx, run, checkout)
	if err != nil {
		return "", err
	}
	return borrowObjects(dir, objects, run)
}

// borrowObjects is scratchObjects for any object database to borrow from.
func borrowObjects(dir, borrowed string, run domain.RunID) (string, error) {
	// Repo discovery checks that the overriding object directory exists.
	objects := filepath.Join(dir, "objects")
	if err := os.MkdirAll(filepath.Join(objects, "info"), 0o700); err != nil {
		return "", fmt.Errorf("gitengine: scratch objects for session %s: %w", run, err)
	}
	alternates := filepath.Join(objects, "info", "alternates")
	want := []byte(borrowed + "\n")
	// Checked before writing, and installed by rename when it has to be
	// written: a persistent store is read by patch requests while the watch
	// goroutine is staging into it, and a git that opened the file mid
	// O_TRUNC would see no alternate at all and report the run's own trees
	// as gone.
	if cur, readErr := os.ReadFile(alternates); readErr == nil && bytes.Equal(cur, want) {
		return filepath.Join(dir, "index"), nil
	}
	tmp, err := os.CreateTemp(filepath.Join(objects, "info"), "alternates-*.tmp")
	if err != nil {
		return "", fmt.Errorf("gitengine: scratch alternates for session %s: %w", run, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(want); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("gitengine: scratch alternates for session %s: %w", run, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("gitengine: scratch alternates for session %s: %w", run, err)
	}
	if err := os.Rename(tmp.Name(), alternates); err != nil {
		return "", fmt.Errorf("gitengine: scratch alternates for session %s: %w", run, err)
	}
	return filepath.Join(dir, "index"), nil
}

// scratchIndex is scratchObjects plus a staging index, for the commands
// that write one.
func (e *Engine) scratchIndex(ctx context.Context, dir, checkout string, run domain.RunID) (string, error) {
	index, err := e.scratchObjects(ctx, dir, checkout, run)
	if err != nil {
		return "", err
	}
	read, err := e.readCheckoutIndex(checkout)
	if err != nil {
		return "", err
	}
	// A persistent store keeps its own index, with the stat cache every
	// snapshot refreshes, until the checkout's index changes. It records
	// the sum of the index its seed copied, which the read above may not be.
	seeded := filepath.Join(dir, "index-seed")
	if was, readErr := os.ReadFile(seeded); readErr == nil && string(was) == indexSum(read) {
		if _, statErr := os.Stat(index); statErr == nil {
			return index, nil
		}
	}
	if e.beforeIndexSeed != nil {
		e.beforeIndexSeed()
	}
	sum, err := e.seedCheckoutIndex(ctx, run, checkout, index)
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(seeded, []byte(sum), 0o600); err != nil {
		return "", fmt.Errorf("gitengine: record the index seed of session %s: %w", run, err)
	}
	return index, nil
}

// validObjectID reports whether id is a full git object id: 40 hex digits
// (SHA-1) or 64 (SHA-256), lowercase. Client-supplied ids reach git only
// through this check and only inside the run's own snapshot store.
func validObjectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}
