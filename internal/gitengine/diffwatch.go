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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// Tests can exhaust the instance or directory budget without changing the host.
var newWatcher = fsnotify.NewWatcher
var addDirectoryWatch = (*fsnotify.Watcher).Add

// snapshotTimeout bounds the git work of a single diff snapshot.
const snapshotTimeout = 30 * time.Second

// vmSnapshotTimeout bounds a diff snapshot in a VM, which also waits for
// the server to record it.
const vmSnapshotTimeout = 4 * time.Minute
const diffWarnInterval = time.Minute

// watcher is a running watch of one checkout: a diffWatch on the server's
// disk, or a vmWatch of a checkout in a VM.
type watcher interface {
	stop(final bool)
	changedAt() (time.Time, bool)
	snapshotNow(ctx context.Context)
}

// diffWatch watches one run checkout for file changes and captures diff
// snapshots on quiescence (§6.4 of the Wave 1 contract): a snapshot fires
// QuietPeriod after the last change, at least MinInterval after the
// previous snapshot, and unconditionally after MaxInterval of sustained
// churn. It goes quiet when the tree is quiet.
type diffWatch struct {
	e        *Engine
	run      domain.RunID
	checkout string
	base     string
	// baseBranch names the upstream branch effectiveBase tracks; empty for
	// checkouts that predate it.
	baseBranch string
	watcher    *fsnotify.Watcher
	refresh    chan bool // true if any pending watcher error was an overflow
	stopErrors chan struct{}
	// polling is set when the kernel refused the watcher or a directory
	// watch, and makes loop attempt a snapshot every MaxInterval. watcher is
	// nil when the checkout root could not be watched at all.
	polling    bool
	historyGap bool

	// gitIgnoredDirs is the repository-relative set of ignored directories
	// reported by git. visibleFiles and visibleDirs are the tracked or
	// otherwise unignored paths that must remain reachable below an ignored
	// directory. Keeping this state from git, rather than matching only
	// directory names, preserves tracked files and negated rules.
	// watchedDirs is the set of directories currently registered with
	// fsnotify. metadataDirs are deliberately retained across ignore-state
	// reconciliation: Git metadata drives branch and ignore invalidation even
	// though it is outside the worktree's visible file set.
	watchedDirs  map[string]struct{}
	metadataDirs map[string]struct{}
	refDir       string // watched parent of the current symbolic HEAD's loose ref

	gitIgnoredDirs map[string]struct{}
	visibleFiles   map[string]struct{}
	visibleDirs    map[string]struct{}

	// ignoreRefreshPending coalesces filesystem events that can change Git's
	// answer. In particular, a new file below an ignored directory may be
	// re-included by a negation that did not exist at startup.
	ignoreRefreshPending bool
	ignoreRefreshAt      time.Time

	lastChange atomic.Int64 // unix nanos of the last fsnotify event; 0 = none

	stopOnce sync.Once
	// ctx bounds every snapshot and timer check the watch runs. FinishWatch
	// ends it when its caller gives up on the last snapshot, and in a VM a
	// stop without a last snapshot ends it at once.
	ctx    context.Context
	cancel context.CancelFunc
	// final is written before done closes and read by loop after it.
	final    bool
	done     chan struct{}
	finished chan struct{}
	// now asks loop to snapshot the changes it has seen; loop closes the
	// channel sent once it has.
	now chan chan struct{}

	// loop-goroutine state
	dirty            bool
	headDirty        bool
	lastEvent        time.Time
	headEvent        time.Time
	headRetryAt      time.Time
	lastSnap         time.Time
	lastHead         string
	snapHead         string // the HEAD the last snapshot read
	lastBranch       string
	lastTree         string
	subjectHead      string
	subject          string
	lastSnapshotWarn time.Time
	lastPublishWarn  time.Time
	lastTreeWarn     time.Time
	// lastBase is the effective base the published stats were measured
	// against, and lastTip the origin/<baseBranch> commit last read. A fetch
	// can move the base without touching the worktree.
	lastBase string
	lastTip  string
	// checking is when the watch first met a check still running; zero once
	// a snapshot passed or failed for another reason.
	checking time.Time
	// notCurrent is the not-current state last published; nil while the
	// published diff is current.
	notCurrent *events.DiffNotCurrent
	// noted is whether the engine's Refusals holds whether notCurrent is a
	// refusal; false from the watch's start until it is noted.
	noted bool
	// leftOut is the files the last published tree left out.
	leftOut []events.DiffLeftOut
}

// startDiffWatch begins diff-snapshot watching for a run's checkout,
// scoping published events to workspace. It also registers the run in the
// watch registry (run -> workspace/branch), which outlives StopDiffWatch
// and is what allows git.branch events to carry a workspace scope.
// Idempotent while a watch is already active.
// startDiffWatch with catchUp takes a snapshot once the checkout is quiet,
// even with no change seen.
func (e *Engine) startDiffWatch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, catchUp bool) error {
	checkout, err := e.existingCheckoutPath(run)
	if err != nil {
		return err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return err
	}
	if meta.VM {
		return e.startVMWatch(ctx, workspace, run, meta)
	}
	if active, regErr := e.registerWatch(workspace, run, meta); regErr != nil || active {
		return regErr
	}

	// In a VM the server already owns the published interval. The guest
	// reports its first checked HEAD and tree even at the fork point. Don't
	// make boot wait for the same object checks to read them here too.
	var head, lastTree, lastBase, published string
	if e.cfg.Relay == nil {
		head, err = e.checkoutHead(ctx, run, checkout)
		if err != nil {
			slog.Warn("gitengine: diff snapshot failed", "run", string(run), "error", err)
		}
		lastTree = e.lastSnapshotTree(run)
		if lastTree == "" {
			lastTree, _ = e.gitCheckout(ctx, run, checkout, "rev-parse", meta.Base+"^{tree}")
		}
		// Republish even an unchanged tree when the base has moved.
		lastBase, err = e.effectiveBase(ctx, run, checkout, head, meta.Base, meta.BaseBranch)
		var prior string
		if err == nil {
			prior, err = e.publishedBaseTree(ctx, run)
		}
		if err != nil {
			// Leave the watch dirty so the snapshot reports and retries
			// the error without blocking a launch or wake.
			slog.Warn("gitengine: read initial diff base", "run", string(run), "error", err)
			lastBase = ""
		} else if prior != "" {
			if tree, _ := e.gitCheckout(ctx, run, checkout, "rev-parse", lastBase+"^{tree}"); tree != prior {
				lastBase = ""
			}
		}
		if published, err = e.branchPublished(ctx, run, meta, head); err != nil {
			published = ""
		}
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	w := &diffWatch{
		e:            e,
		run:          run,
		ctx:          watchCtx,
		cancel:       cancel,
		checkout:     checkout,
		base:         meta.Base,
		baseBranch:   meta.BaseBranch,
		watchedDirs:  make(map[string]struct{}),
		metadataDirs: make(map[string]struct{}),
		done:         make(chan struct{}),
		finished:     make(chan struct{}),
		now:          make(chan chan struct{}),
		// Nothing has been published yet, so the MinInterval floor must not
		// delay the first snapshot: only QuietPeriod gates it.
		lastSnap:   time.Now().Add(-e.cfg.MinInterval),
		lastHead:   published,
		lastBranch: cmp.Or(meta.WorkingBranch, meta.Branch),
		headDirty:  e.cfg.Relay != nil || published != head,
		headEvent:  time.Now(),
		lastTree:   lastTree,
		lastBase:   lastBase,
		lastTip:    e.upstreamTip(checkout, meta.BaseBranch),
	}
	_, gapErr := os.Stat(filepath.Join(checkout+snapshotStoreSuffix, "history-gap"))
	w.historyGap = !errors.Is(gapErr, os.ErrNotExist)
	if data, readErr := os.ReadFile(filepath.Join(checkout+snapshotStoreSuffix, notCurrentFile)); readErr == nil {
		w.notCurrent = new(events.DiffNotCurrent)
		_ = json.Unmarshal(data, w.notCurrent)
	}
	if data, readErr := os.ReadFile(filepath.Join(checkout+snapshotStoreSuffix, leftOutFile)); readErr == nil {
		_ = json.Unmarshal(data, &w.leftOut)
	}
	// Launch metadata doesn't track subsequent switches. Resume from the
	// name last acknowledged by the server, even for a same-tree switch.
	if data, readErr := os.ReadFile(filepath.Join(checkout+snapshotStoreSuffix, workingBranchFile)); readErr == nil {
		w.lastBranch = string(data)
	}
	if err := w.watchCheckout(ctx); err != nil {
		// The kernel caps inotify instances and watches per user, and run
		// containers draw on the same budget. A run must still launch when
		// that budget is spent, so the watch polls instead.
		slog.Warn("gitengine: cannot watch checkout for file changes; polling for diff snapshots instead",
			"run", string(run), "interval", e.cfg.MaxInterval, "error", err)
	}
	// Read after installing the HEAD watch so a switch during setup isn't
	// missed. A packed branch need not have a loose ref directory yet.
	ref, current, refErr := e.checkoutHEADRef(checkout)
	if refErr == nil {
		w.watchRef(ref)
	}
	if refErr != nil || strings.TrimPrefix(ref, "refs/heads/") != w.lastBranch {
		// Reconcile even if HEAD switches back before the first snapshot.
		w.lastBranch = ""
	}
	w.dirty = w.historyGap || lastBase == "" || catchUp || w.notCurrent != nil || current != head || w.lastBranch == ""
	if w.dirty {
		w.lastEvent = time.Now()
	}

	e.mu.Lock()
	if e.closed || e.watches[run] != nil {
		e.mu.Unlock()
		cancel()
		if w.watcher != nil {
			w.closeWatcher()
		}
		return nil
	}
	e.watches[run] = w
	e.mu.Unlock()

	go w.loop()
	return nil
}

// registerWatch records the scope run's events publish under and reports
// whether a watch of run is already active.
func (e *Engine) registerWatch(workspace domain.WorkspaceID, run domain.RunID, meta runMeta) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false, fmt.Errorf("gitengine: engine closed")
	}
	info := runInfo{workspace: workspace, branch: meta.Branch}
	if parent, extra := domain.ParentRun(run); extra {
		info = runInfo{workspace: meta.Workspace, branch: meta.Branch, extra: parent, scope: workspace}
	}
	e.registry[run] = info
	_, active := e.watches[run]
	return active, nil
}

// watchCheckout registers the checkout and its Git metadata with a new
// fsnotify watcher, or switches the watch to polling when it cannot.
func (w *diffWatch) watchCheckout(ctx context.Context) error {
	watcher, err := newWatcher()
	if err != nil {
		w.polling = true
		return fmt.Errorf("gitengine: start watcher: %w", err)
	}
	w.watcher = watcher
	w.refresh = make(chan bool)
	w.stopErrors = make(chan struct{})
	go w.readWatchErrors()
	// Watch each directory before setup can write into it. In a VM the
	// loop prunes ignored subtrees once Git has checked the objects.
	if w.e.cfg.Relay == nil {
		if ignoreErr := w.loadIgnoreState(ctx); ignoreErr != nil {
			slog.Warn("gitengine: cannot load git ignore state; watching all directories",
				"run", string(w.run), "error", ignoreErr)
		}
	}
	// Reserve the indispensable watches first. Ignored directories can
	// exhaust the remaining slots before the first pruning pass.
	for _, dir := range []string{w.checkout, filepath.Join(w.checkout, ".git"), filepath.Join(w.checkout, ".git", "info")} {
		if err = w.addWatch(dir, dir != w.checkout); err != nil {
			err = fmt.Errorf("gitengine: watch %s: %w", dir, err)
			break
		}
	}
	if err == nil {
		err = w.addRecursive(w.checkout)
	}
	if err != nil {
		w.closeWatcher()
		w.watcher = nil
		w.refresh = nil
		w.polling = true
		clear(w.watchedDirs)
		clear(w.metadataDirs)
	}
	return err
}

// Inotify can hold the lock Add, Remove and Close need while sending an error.
// Keep receiving even during setup, a burst of errors or a final snapshot.
func (w *diffWatch) readWatchErrors() {
	defer close(w.refresh)
	var notify chan bool
	var overflow bool
	for {
		select {
		case <-w.stopErrors:
			return
		case err, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			slog.Warn("gitengine: diff watcher error; refreshing checkout",
				"run", string(w.run), "error", err)
			overflow = overflow || errors.Is(err, fsnotify.ErrEventOverflow)
			notify = w.refresh
		case notify <- overflow:
			notify = nil
			overflow = false
		}
	}
}

func (w *diffWatch) closeWatcher() {
	if err := w.watcher.Close(); err != nil {
		slog.Warn("gitengine: close diff watcher", "run", string(w.run), "error", err)
	}
	close(w.stopErrors)
	// Join the reader even if a refresh was ready when we stopped it.
	for range w.refresh {
	}
}

func (e *Engine) stopDiffWatch(run domain.RunID, final bool) {
	e.mu.Lock()
	w := e.watches[run]
	delete(e.watches, run)
	e.mu.Unlock()
	if w != nil {
		w.stop(final)
	}
}

// lastFileChange reports the wall-clock time of the last file-change event
// observed in the run's checkout; false when the run has no active watch or
// no change has been seen yet.
func (e *Engine) lastFileChange(run domain.RunID) (time.Time, bool) {
	e.mu.Lock()
	w := e.watches[run]
	e.mu.Unlock()
	if w == nil {
		return time.Time{}, false
	}
	return w.changedAt()
}

func (w *diffWatch) changedAt() (time.Time, bool) {
	nanos := w.lastChange.Load()
	if nanos == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, nanos), true
}

func (w *diffWatch) stop(final bool) {
	w.stopOnce.Do(func() {
		w.final = final
		close(w.done)
	})
	// In a VM a snapshot may run for minutes; a watch stopped without a
	// last snapshot does not wait for it.
	if !final && w.e.cfg.Relay != nil {
		w.cancel()
	}
	<-w.finished
}

// underGit reports whether path is the .git directory or one of its children.
func (w *diffWatch) underGit(path string) bool {
	rel, err := filepath.Rel(filepath.Join(w.checkout, ".git"), path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ignored reports whether path (absolute) falls outside the watched tree,
// is a file save's staged file, or is inside a git-ignored directory
// that has no tracked or otherwise unignored descendant. Git supplies the
// ignore state; the visible-path sets keep tracked files and negations
// reachable even when their parent directory itself is ignored.
func (w *diffWatch) ignored(path string) bool {
	rel, err := filepath.Rel(w.checkout, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return true
	}
	if rel == "." {
		return false
	}
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if part == ".git" || strings.HasPrefix(part, stagedFilePrefix) {
			return true
		}
	}
	return w.gitIgnoredPath(rel)
}

// gitIgnoredPath applies the current Git ignore snapshot to a
// checkout-relative path. A directory with a visible descendant is never
// pruned: a tracked file remains watchable even when its directory matches
// an ignore rule, and a path re-included by a negated rule appears in the
// visible set as an untracked file. The snapshot is refreshed after
// coalesced changes to ignore files, the index, or a new path below a
// pruned directory.
func (w *diffWatch) gitIgnoredPath(path string) bool {
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(w.checkout, path)
		if err != nil {
			return true
		}
		path = rel
	}
	if len(w.gitIgnoredDirs) == 0 {
		return false
	}
	rel := filepath.ToSlash(filepath.Clean(path))
	if rel == "." || rel == "" {
		return false
	}
	for cur := rel; cur != "." && cur != ""; {
		if _, ignored := w.gitIgnoredDirs[cur]; ignored {
			if _, visible := w.visibleFiles[rel]; visible {
				return false
			}
			if _, visible := w.visibleDirs[rel]; visible {
				return false
			}
			return true
		}
		slash := strings.LastIndexByte(cur, '/')
		if slash < 0 {
			break
		}
		cur = cur[:slash]
	}
	return false
}

// ignoreStateEvent identifies events whose contents can change Git's ignore
// answer. The index matters too: `git add -f` makes an existing ignored file
// visible without changing the working tree.
func (w *diffWatch) ignoreStateEvent(path string) bool {
	rel, err := filepath.Rel(w.checkout, path)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == ".git/index" || strings.HasPrefix(rel, ".git/index.") {
		return true
	}
	if rel == ".git/info" || strings.HasPrefix(rel, ".git/info/exclude") {
		return true
	}
	return filepath.Base(rel) == ".gitignore"
}

// requestIgnoreRefresh coalesces invalidation events into one Git query
// after the current quiet period. It deliberately does not reset an already
// pending deadline: a burst of generated-file events stays one refresh.
func (w *diffWatch) requestIgnoreRefresh(now time.Time) {
	if w.ignoreRefreshPending {
		return
	}
	w.ignoreRefreshPending = true
	w.ignoreRefreshAt = now.Add(w.e.cfg.QuietPeriod)
}

// reconcileIgnoreState refreshes Git's prune decision and then reconciles the
// actual fsnotify set against one walk using the new state. On query failure,
// stale prune state is cleared before restoring a full walk: missing events
// are safer than silently leaving a newly visible subtree unwatched.
func (w *diffWatch) reconcileIgnoreState(ctx context.Context) {
	if err := w.loadIgnoreState(ctx); err != nil {
		if w.ctx.Err() != nil {
			return
		}
		if w.e.cfg.Relay != nil && w.polling && w.gitIgnoredDirs == nil && errors.Is(err, ErrObjectsChecking) {
			w.requestIgnoreRefresh(time.Now())
			return
		}
		w.gitIgnoredDirs = nil
		w.visibleFiles = nil
		w.visibleDirs = nil
		slog.Warn("gitengine: cannot refresh git ignore state; watching all directories",
			"run", string(w.run), "error", err)
	} else {
		slog.Debug("gitengine: refreshed git ignore state", "run", string(w.run))
	}
	if err := w.reconcileWatches(); err != nil && !errors.Is(err, fs.ErrNotExist) && w.ctx.Err() == nil {
		slog.Warn("gitengine: diff watch cannot reconcile subtree; its changes may not produce snapshots",
			"run", string(w.run), "error", err)
	}
}

// loadIgnoreState asks git for both sides of the prune decision. The
// ignored-directory listing lets the walk skip a generated tree without
// visiting every child; the visible listing keeps all tracked files and
// files re-included by negation reachable below an ignored parent.
func (w *diffWatch) loadIgnoreState(ctx context.Context) error {
	visible, _, err := w.e.gitCheckoutBounded(ctx, w.run, w.checkout, -1,
		"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--")
	if err != nil {
		return fmt.Errorf("gitengine: list visible paths: %w", err)
	}
	ignored, _, err := w.e.gitCheckoutBounded(ctx, w.run, w.checkout, -1,
		"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory", "--")
	if err != nil {
		return fmt.Errorf("gitengine: list ignored directories: %w", err)
	}

	visibleFiles := make(map[string]struct{})
	visibleDirs := make(map[string]struct{})
	for item := range strings.SplitSeq(visible, "\x00") {
		item = strings.TrimSuffix(item, "/")
		if item == "" {
			continue
		}
		item = filepath.ToSlash(filepath.Clean(item))
		visibleFiles[item] = struct{}{}
		for dir := item; ; {
			slash := strings.LastIndexByte(dir, '/')
			if slash < 0 {
				break
			}
			dir = dir[:slash]
			if dir == "" {
				break
			}
			visibleDirs[dir] = struct{}{}
		}
	}

	ignoredDirs := make(map[string]struct{})
	for item := range strings.SplitSeq(ignored, "\x00") {
		if !strings.HasSuffix(item, "/") {
			continue
		}
		item = strings.TrimSuffix(item, "/")
		if item == "" {
			continue
		}
		item = filepath.ToSlash(filepath.Clean(item))
		ignoredDirs[item] = struct{}{}
	}
	// Both listings leave linked worktrees out, so they are pruned here.
	worktrees, err := w.e.linkedWorktreeDirs(w.checkout)
	if err != nil {
		return err
	}
	for _, dir := range worktrees {
		ignoredDirs[dir] = struct{}{}
	}
	w.visibleFiles = visibleFiles
	w.visibleDirs = visibleDirs
	w.gitIgnoredDirs = ignoredDirs
	return nil
}

// addWatch registers one directory exactly once and records successful
// registrations so reconciliation can remove obsolete descendants.
func (w *diffWatch) addWatch(path string, metadata bool) error {
	if _, ok := w.watchedDirs[path]; ok {
		if metadata {
			w.metadataDirs[path] = struct{}{}
		}
		return nil
	}
	if err := addDirectoryWatch(w.watcher, path); err != nil {
		return err
	}
	w.watchedDirs[path] = struct{}{}
	if metadata {
		w.metadataDirs[path] = struct{}{}
	}
	return nil
}

// watchRef follows the checkout's branch, not the independent backup ref.
// For a packed ref, watch the nearest existing parent until Git creates
// the loose ref. Detached HEAD is covered by the watch on .git itself.
func (w *diffWatch) watchRef(ref string) {
	if w.watcher == nil {
		return
	}
	gitDir := filepath.Join(w.checkout, ".git")
	dir := filepath.Dir(filepath.Join(gitDir, ref))
	for dir != gitDir {
		err := w.addWatch(dir, true)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			w.warnSnapshot(fmt.Errorf("gitengine: watch %s: %w", dir, err))
			return
		}
		dir = filepath.Dir(dir)
	}
	if dir == gitDir {
		dir = ""
	}
	if w.refDir != "" && w.refDir != dir {
		delete(w.metadataDirs, w.refDir)
		if _, watched := w.watchedDirs[w.refDir]; watched {
			w.removeWatch(w.refDir)
		}
	}
	w.refDir = dir
}

func (w *diffWatch) removeWatch(path string) {
	if err := w.watcher.Remove(path); err != nil &&
		!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fsnotify.ErrNonExistentWatch) {
		slog.Warn("gitengine: diff watch cannot remove directory watch",
			"run", string(w.run), "dir", path, "error", err)
	}
	delete(w.watchedDirs, path)
}

// reachableDirs returns the directories that should be watched for the
// current ignore snapshot. Ignored directories remain sentinels, while
// visible and tracked/reincluded ancestry is traversed normally.
func (w *diffWatch) reachableDirs() (map[string]struct{}, error) {
	reachable := make(map[string]struct{}, len(w.watchedDirs))
	for path := range w.metadataDirs {
		reachable[path] = struct{}{}
	}
	err := filepath.WalkDir(w.checkout, func(path string, d fs.DirEntry, err error) error {
		if canceled := w.ctx.Err(); canceled != nil {
			return canceled
		}
		if err != nil {
			if path == w.checkout {
				return err
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		reachable[path] = struct{}{}
		if path != w.checkout && w.ignored(path) {
			return filepath.SkipDir
		}
		return nil
	})
	return reachable, err
}

// reconcileWatches removes directories no longer reachable under the current
// Git ignore state before adding newly reachable ones. Metadata watches are
// included in the desired set so .git/info and branch refs survive pruning.
func (w *diffWatch) reconcileWatches() error {
	reachable, err := w.reachableDirs()
	if err != nil {
		return err
	}
	for path := range w.watchedDirs {
		if canceled := w.ctx.Err(); canceled != nil {
			return canceled
		}
		if _, keep := reachable[path]; keep {
			continue
		}
		w.removeWatch(path)
	}
	// Retry the directories that did not fit before the first pruning.
	if w.e.cfg.Relay != nil {
		w.polling = false
	}
	for path := range reachable {
		if canceled := w.ctx.Err(); canceled != nil {
			return canceled
		}
		if _, watched := w.watchedDirs[path]; watched {
			continue
		}
		if err := w.addWatch(path, false); err != nil {
			if path == w.checkout {
				return fmt.Errorf("gitengine: watch %s: %w", path, err)
			}
			if !errors.Is(err, fs.ErrNotExist) && !os.IsNotExist(err) {
				w.polling = true
				slog.Warn("gitengine: diff watch cannot observe subtree; polling for its changes",
					"run", string(w.run), "dir", path, "error", err)
			}
		}
	}
	return nil
}

// addRecursive watches root and every directory below it, skipping ignored
// subtrees. Directories vanishing mid-walk are tolerated. A failed watch on
// a subdirectory (typically inotify watch exhaustion) degrades that subtree
// to blindness, so it is logged loudly rather than swallowed.
func (w *diffWatch) addRecursive(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && w.ignored(path) {
			// Keep a watch on the ignored directory itself. A future Create or
			// Rename may be re-included by a negated rule; watching only the
			// root gives reconciliation a chance to discover it without
			// paying for every ignored descendant.
			if err := w.addWatch(path, false); err != nil &&
				!errors.Is(err, fs.ErrNotExist) && !os.IsNotExist(err) {
				slog.Warn("gitengine: diff watch cannot observe ignored directory",
					"run", string(w.run), "dir", path, "error", err)
			}
			return filepath.SkipDir
		}
		if err := w.addWatch(path, false); err != nil {
			if path == root {
				return fmt.Errorf("gitengine: watch %s: %w", path, err)
			}
			if w.e.cfg.Relay != nil && errors.Is(err, syscall.ENOSPC) {
				w.polling = true
				return filepath.SkipAll
			}
			if !errors.Is(err, fs.ErrNotExist) && !os.IsNotExist(err) {
				w.polling = true
				slog.Warn("gitengine: diff watch cannot observe subtree; polling for its changes",
					"run", string(w.run), "dir", path, "error", err)
			}
		}
		return nil
	})
}

func (w *diffWatch) loop() {
	defer close(w.finished)
	defer w.cancel()

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()

	// Without a watcher both channels stay nil and never deliver, leaving
	// the timer as the only source of snapshots.
	var fsEvents chan fsnotify.Event
	if w.watcher != nil {
		defer w.closeWatcher()
		fsEvents = w.watcher.Events
		if w.e.cfg.Relay != nil {
			select {
			case <-w.done:
			default:
				ctx, cancel := context.WithTimeout(w.ctx, snapshotTimeout)
				w.reconcileIgnoreState(ctx)
				cancel()
			}
		}
	}
	w.arm(timer, time.Now())

	for {
		select {
		case ev, ok := <-fsEvents:
			if !ok {
				return
			}
			now := time.Now()
			if ev.Op.Has(fsnotify.Remove) || ev.Op.Has(fsnotify.Rename) {
				// Descendant watches follow their old inodes across a rename.
				// Remove them before the same paths can name replacement dirs.
				prefix := ev.Name + string(filepath.Separator)
				for path := range w.watchedDirs {
					if path == ev.Name || strings.HasPrefix(path, prefix) {
						w.removeWatch(path)
						w.requestIgnoreRefresh(now)
					}
				}
			}
			if w.underGit(ev.Name) {
				w.headDirty = true
				if ev.Name == filepath.Join(w.checkout, ".git", "HEAD") {
					w.dirty, w.lastEvent = true, now
				}
				w.headEvent = now
				w.headRetryAt = time.Time{}
				if w.ignoreStateEvent(ev.Name) {
					w.requestIgnoreRefresh(now)
				}
				w.arm(timer, now)
				continue
			}
			newDir := false
			if ev.Op.Has(fsnotify.Create) || ev.Op.Has(fsnotify.Rename) {
				if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() {
					newDir = true
				}
			}
			if w.ignoreStateEvent(ev.Name) {
				w.requestIgnoreRefresh(now)
			}
			// A new directory was absent from the previous Git listing, so
			// its old visibility is unknowable. Add only its root sentinel,
			// refresh Git's state, and recurse after classification; otherwise
			// a newly-created ignored tree would be watched in full forever.
			if newDir {
				w.requestIgnoreRefresh(now)
				if err := w.addWatch(ev.Name, false); err != nil &&
					!errors.Is(err, fs.ErrNotExist) && !os.IsNotExist(err) {
					w.polling = true
					slog.Warn("gitengine: diff watch cannot observe new directory; polling for its changes",
						"run", string(w.run), "dir", ev.Name, "error", err)
				}
				w.arm(timer, now)
				continue
			}
			// An ignored directory is watched as a sentinel. A Create or
			// Rename below it may be made visible by a negated rule, so
			// reconcile once for the burst rather than querying Git here.
			if ev.Op.Has(fsnotify.Create) || ev.Op.Has(fsnotify.Rename) {
				if w.ignored(ev.Name) {
					w.requestIgnoreRefresh(now)
				}
			}
			if w.ignored(ev.Name) {
				if w.ignoreRefreshPending {
					w.arm(timer, now)
				}
				continue
			}
			w.lastChange.Store(now.UnixNano())
			w.lastEvent = now
			w.dirty = true
			w.arm(timer, now)
		case overflow, ok := <-w.refresh:
			if !ok {
				return
			}
			if overflow {
				for path := range w.watchedDirs {
					w.removeWatch(path)
				}
			}
			now := time.Now()
			w.requestIgnoreRefresh(now)
			w.arm(timer, now)
		case <-timer.C:
			now := time.Now()
			if w.polling && !now.Before(w.lastSnap.Add(w.e.cfg.MaxInterval)) {
				w.dirty = true
			}
			if w.ignoreRefreshPending && !w.ignoreRefreshAt.After(now) {
				w.ignoreRefreshPending = false
				w.ignoreRefreshAt = time.Time{}
				ctx, cancel := context.WithTimeout(w.ctx, snapshotTimeout)
				w.reconcileIgnoreState(ctx)
				cancel()
				// The ignore/index transition can reveal a path whose
				// directory was previously pruned. Treat the reconciliation
				// as a change; tree equality still suppresses empty events.
				w.lastChange.Store(now.UnixNano())
				w.lastEvent = now
				w.dirty = true
			}
			if w.headDirty && !now.Before(w.headEvent.Add(w.e.cfg.QuietPeriod)) && !now.Before(w.headRetryAt) {
				if tip := w.e.upstreamTip(w.checkout, w.baseBranch); tip != w.lastTip {
					w.lastTip = tip
					w.lastEvent = now
					w.dirty = true
				}
				// Files changed with a HEAD move publish before its git.branch,
				// ahead of the MinInterval floor, once per HEAD: a refused publish
				// leaves lastHead behind.
				if w.dirty && w.earlyAllowed(now) {
					ctx, cancel := context.WithTimeout(w.ctx, snapshotTimeout)
					head, err := w.e.checkoutHead(ctx, w.run, w.checkout)
					cancel()
					if err == nil && head != w.snapHead {
						w.dirty = false
						w.snapshot()
						w.lastSnap = time.Now()
					}
				}
				ctx, cancel := context.WithTimeout(w.ctx, snapshotTimeout)
				if w.checkHead(ctx) {
					w.headDirty = false
					w.headRetryAt = time.Time{}
				} else {
					retry := w.e.cfg.QuietPeriod
					if retry < w.e.cfg.MinInterval {
						retry = w.e.cfg.MinInterval
					}
					w.headRetryAt = time.Now().Add(retry)
				}
				cancel()
			}
			if w.dirty {
				quiet := now.Sub(w.lastEvent) >= w.e.cfg.QuietPeriod
				rested := now.Sub(w.lastSnap) >= w.e.cfg.MinInterval
				overdue := now.Sub(w.lastSnap) >= w.e.cfg.MaxInterval
				if (quiet && rested) || overdue {
					w.dirty = false
					w.snapshot()
					w.lastSnap = time.Now()
				}
			}
			w.arm(timer, time.Now())
		case reply := <-w.now:
			// A polling watch marks no change between polls, and the timer
			// counts a pending ignore refresh as one: a file written in a new
			// folder before its watch was added has no event of its own.
			if (w.dirty || w.polling || w.ignoreRefreshPending) && w.earlyAllowed(time.Now()) {
				w.dirty = false
				w.snapshot()
				w.lastSnap = time.Now()
			}
			close(reply)
			w.arm(timer, time.Now())
		case <-w.done:
			if w.final {
				w.snapshot()
				// The first capture may only have republished a recovered
				// interval, or failed; either leaves the watch dirty.
				if w.dirty {
					w.snapshot()
				}
			}
			return
		}
	}
}

// arm resets the timer to the earliest instant a snapshot could fire:
// max(lastEvent+QuietPeriod, lastSnap+MinInterval), capped at
// lastSnap+MaxInterval (the sustained-churn bound). A HEAD-only event is
// gated by headEvent and does not affect the tree-change deadline.
func (w *diffWatch) arm(timer *time.Timer, now time.Time) {
	var deadline time.Time
	if w.dirty {
		deadline = w.lastEvent.Add(w.e.cfg.QuietPeriod)
		if floor := w.lastSnap.Add(w.e.cfg.MinInterval); deadline.Before(floor) {
			deadline = floor
		}
		if churn := w.lastSnap.Add(w.e.cfg.MaxInterval); deadline.After(churn) {
			deadline = churn
		}
	}
	if w.headDirty {
		headDeadline := w.headEvent.Add(w.e.cfg.QuietPeriod)
		if w.headRetryAt.After(headDeadline) {
			headDeadline = w.headRetryAt
		}
		if deadline.IsZero() || headDeadline.Before(deadline) {
			deadline = headDeadline
		}
	}
	if w.ignoreRefreshPending && (deadline.IsZero() || w.ignoreRefreshAt.Before(deadline)) {
		deadline = w.ignoreRefreshAt
	}
	if poll := w.lastSnap.Add(w.e.cfg.MaxInterval); w.polling && (deadline.IsZero() || poll.Before(deadline)) {
		deadline = poll
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	if !deadline.IsZero() {
		timer.Reset(max(0, deadline.Sub(now)))
	}
}

// snapshot records the checkout's content as a git tree, captures its diff
// stats against the recorded base, and publishes run.diff when either moved
// since the last snapshot.
func (w *diffWatch) snapshot() {
	limit := snapshotTimeout
	if w.e.cfg.Relay != nil {
		// Polling sees no HEAD event, so in a VM HEAD is reported here,
		// before a snapshot that may fail or wait on the server.
		if w.polling {
			ctx, cancel := context.WithTimeout(w.ctx, snapshotTimeout)
			w.checkHead(ctx)
			cancel()
		}
		limit = w.e.vmSnapshot
	}
	ctx, cancel := context.WithTimeout(w.ctx, limit)
	defer cancel()

	ref, head, headErr := w.e.checkoutHEADRef(w.checkout)
	if headErr == nil {
		head, headErr = w.e.checkedHead(ctx, w.run, w.checkout, head)
	}
	branch := strings.TrimPrefix(ref, "refs/heads/")
	switched := branch != w.lastBranch && headErr == nil && validWorkingBranch(branch)
	if headErr != nil {
		head = ""
		w.warnSnapshot(headErr)
	} else if head != w.subjectHead {
		subject, subjectErr := w.e.headSubject(ctx, w.run, head)
		if subjectErr != nil {
			w.warnSnapshot(subjectErr)
		} else {
			w.subjectHead, w.subject = head, subject
		}
	}
	var relayHead string
	if w.e.cfg.Relay != nil {
		relayHead = head
	}
	headChanged := relayHead != "" && w.snapHead != head
	w.snapHead = head
	headSubject := ""
	if head != "" && head == w.subjectHead {
		headSubject = w.subject
	}
	base, err := w.e.effectiveBase(ctx, w.run, w.checkout, head, w.base, w.baseBranch)
	if err == nil && w.e.cfg.Relay == nil && w.lastBase == "" {
		_, err = w.e.publishedBaseTree(ctx, w.run)
	}
	// In a VM the server computes the file set from the tree and drops the
	// one sent.
	var files []events.FileDiffStat
	var truncated bool
	if err == nil && w.e.cfg.Relay == nil {
		files, truncated, err = w.e.diffStats(ctx, w.run, w.checkout, base)
	}
	if err != nil {
		w.warnSnapshot(err)
		w.dirty, w.lastEvent = true, time.Now()
		if !w.awaitsCheck(err) {
			w.publishNotCurrent(err)
		}
		return
	}
	publish := func(payload events.RunDiffPayload) error {
		if w.polling {
			w.lastChange.Store(time.Now().UnixNano())
		}
		if w.notCurrent != nil || !w.noted {
			err := w.e.noteRefusal(w.run, nil, time.Time{})
			if w.noted = err == nil; err != nil {
				w.warnSnapshot(err)
			}
		}
		if switched {
			payload.WorkingBranch = branch
		}
		if err := w.e.publishRunDiff(ctx, w.run, payload); err != nil {
			if switched {
				// The name may have reached the server before the event failed.
				w.lastBranch = ""
			}
			return err
		}
		if switched {
			w.lastBranch = branch
			if err := writeFileAtomic(filepath.Join(w.checkout+snapshotStoreSuffix, workingBranchFile), []byte(branch)); err != nil {
				w.warnSnapshot(err)
			}
		}
		if w.notCurrent != nil {
			w.notCurrent = nil
			if err := os.Remove(filepath.Join(w.checkout+snapshotStoreSuffix, notCurrentFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
				w.warnSnapshot(err)
			}
		}
		return nil
	}
	attempted := false
	tree, treeErr := w.e.writeWatchSnapshot(ctx, w.run, w.checkout, base, relayHead, func(tree, observed string, leftOut []events.DiffLeftOut) error {
		if w.e.cfg.Relay == nil {
			observed = head
		} else {
			w.snapHead = observed
		}
		// Only a durable unchanged boundary suppresses publication. A failed
		// append must retry even if the checkout has not changed again.
		if !switched && !headChanged && tree == w.lastTree && base == w.lastBase && !w.historyGap && w.notCurrent == nil && slices.Equal(leftOut, w.leftOut) {
			return nil
		}
		attempted = true
		subject := headSubject
		if observed != head {
			subject = ""
		}
		if err := publish(events.RunDiffPayload{
			Files: files, Truncated: truncated, Base: base, Head: observed, HeadSubject: subject,
			Tree: tree, ParentTree: w.lastTree, HistoryGap: w.historyGap, LeftOut: leftOut,
		}); err != nil {
			return err
		}
		if !slices.Equal(leftOut, w.leftOut) {
			// A restarted watch reads it back, so the snapshot that clears the
			// list publishes even over an unchanged tree.
			path := filepath.Join(w.checkout+snapshotStoreSuffix, leftOutFile)
			data, err := json.Marshal(leftOut)
			if len(leftOut) == 0 {
				err = os.Remove(path)
			} else if err == nil {
				err = os.WriteFile(path, data, 0o600)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				w.warnSnapshot(err)
			}
		}
		w.leftOut = leftOut
		return nil
	})
	// Acknowledgement cleanup can fail after both the event and ref pair
	// committed. Keep the in-memory parent aligned with that durable pair.
	if tree != "" {
		w.lastTree = tree
	}
	if treeErr != nil {
		w.warnTree(treeErr)
		w.historyGap = true
		// Retry failed captures/publications on the normal watch timer, even
		// when no further filesystem event arrives.
		w.dirty = true
		w.lastEvent = time.Now()
		if !w.awaitsCheck(treeErr) && (!attempted || errors.Is(treeErr, ErrSnapshotStorageLimit)) {
			payload := events.RunDiffPayload{
				Files: files, Truncated: truncated, Base: base, Head: head, HeadSubject: headSubject, HistoryGap: true,
				SnapshotError: "Snapshot history unavailable; current change statistics remain live.",
			}
			if errors.Is(treeErr, ErrSnapshotStorageLimit) {
				payload.SnapshotError = "Snapshot history unavailable: visible input exceeds 128 MiB or free disk headroom."
			}
			if w.e.cfg.Relay != nil {
				payload.NotCurrent = &events.DiffNotCurrent{Error: reportedText(treeErr), Refused: Refused(treeErr)}
			}
			if err := publish(payload); err != nil {
				w.warnSnapshot(err)
			}
		}
	} else {
		w.lastBase = base
		// A recovered inflight tree may predate the current checkout. Take
		// one more normal-timer snapshot, even if that checkout is now quiet.
		w.dirty = w.historyGap
		if w.dirty {
			w.lastEvent = time.Now()
		}
		w.historyGap = false
		w.checking = time.Time{}
	}
	w.checkHead(ctx)
}

// awaitsCheck reports whether err is a check of the session's objects still
// running that the watch first met less than checkGrace ago, so the next
// snapshot retries without a failure published. The final snapshot waits
// for none: no later one would say that the diff is not current.
func (w *diffWatch) awaitsCheck(err error) bool {
	if !errors.Is(err, ErrObjectsChecking) {
		w.checking = time.Time{}
		return false
	}
	if w.checking.IsZero() {
		w.checking = time.Now()
	}
	select {
	case <-w.done:
		return false
	default:
		return time.Since(w.checking) < checkGrace
	}
}

// publishNotCurrent publishes that the diff stopped being current when a
// snapshot first fails, and again when the error or whether it is a
// refusal changes, which it notes first. A state the watch read back is
// noted once, a refusal since that state's time. A refusal noted late, read
// back or after its note failed, is published again once noted. In a VM
// the guest publishes none: the server records the state itself
// (vmWatch.notCurrent).
func (w *diffWatch) publishNotCurrent(cause error) {
	if w.e.cfg.Relay != nil {
		return
	}
	refused, reason := Refused(cause), cause.Error()
	if errors.Is(cause, ErrObjectsRefused) {
		reason = ReasonText(cause)
	}
	readBack := !w.noted && w.notCurrent != nil && w.notCurrent.Error == reason
	state := w.notCurrent
	same := state != nil && state.Error == reason && state.Refused == refused
	switch {
	case same && w.noted:
		return
	case same:
		err := w.e.noteRefusal(w.run, state, state.Since)
		if w.noted = err == nil; err != nil || !refused {
			if err != nil {
				w.warnSnapshot(err)
			}
			return
		}
	default:
		if refused {
			slog.Warn("gitengine: a refusal stopped the diff", "run", string(w.run), "error", cause)
		}
		state = &events.DiffNotCurrent{Since: time.Now().UTC(), Error: reason, Refused: refused}
		refusedAt := state.Since
		if w.notCurrent != nil && !w.notCurrent.Since.IsZero() {
			state.Since = w.notCurrent.Since
		}
		if readBack {
			refusedAt = state.Since
		}
		err := w.e.noteRefusal(w.run, state, refusedAt)
		if w.noted = err == nil; err != nil {
			w.warnSnapshot(err)
		}
	}
	// The failed snapshot may have spent its own deadline.
	ctx, cancel := context.WithTimeout(context.Background(), snapshotTimeout)
	defer cancel()
	if err := w.e.publishRunDiff(ctx, w.run, events.RunDiffPayload{NotCurrent: state}); err != nil {
		w.warnSnapshot(err)
		return
	}
	w.notCurrent = state
	// A restarted watch reads it to publish the next snapshot even over an
	// unchanged tree. A store that cannot take it is often the failure itself.
	if data, err := json.Marshal(state); err == nil {
		_ = os.WriteFile(filepath.Join(w.checkout+snapshotStoreSuffix, notCurrentFile), data, 0o600)
	}
}

// notCurrentFile, in a run's snapshot store, holds the not-current state its
// watch last published, leftOutFile the left-out files, and workingBranchFile
// the last checkout switch acknowledged by the server.
const (
	notCurrentFile    = "not-current"
	leftOutFile       = "left-out"
	workingBranchFile = "working-branch"
)

// publishRunDiff publishes run.diff for the checkout key under the scope
// its watch registered.
func (e *Engine) publishRunDiff(ctx context.Context, key domain.RunID, payload events.RunDiffPayload) error {
	if e.cfg.Relay != nil {
		return e.cfg.Relay.Snapshot(ctx, key, payload)
	}
	if e.cfg.Bus == nil {
		return nil
	}
	// The registry entry outlives the watch.
	e.mu.Lock()
	info := e.registry[key]
	e.mu.Unlock()
	run, scope, repo := info.events(key)
	payload.Repo = repo
	if payload.WorkingBranch != "" && e.cfg.OnCheckoutBranch != nil {
		if err := e.cfg.OnCheckoutBranch(ctx, run, repo, payload.WorkingBranch); err != nil {
			return err
		}
	}
	_, err := e.cfg.Bus.Publish(ctx, events.Event{
		WorkspaceID: scope,
		RunID:       run,
		Payload:     payload,
	})
	return err
}

// checkHead publishes a moved checkout HEAD. It returns true when checking
// HEAD succeeded, including when it did not move.
func (w *diffWatch) checkHead(ctx context.Context) bool {
	ref, head, err := w.e.checkoutHEADRef(w.checkout)
	if err == nil {
		w.watchRef(ref)
		head, err = w.e.checkedHead(ctx, w.run, w.checkout, head)
	}
	if err != nil {
		w.warnSnapshot(err)
		return false
	}
	if head == w.lastHead {
		return true
	}
	if w.lastHead == "" && w.e.cfg.Relay == nil {
		meta, metaErr := w.e.readRunMeta(w.run)
		if metaErr == nil {
			w.lastHead, metaErr = w.e.branchPublished(ctx, w.run, meta, head)
		}
		if metaErr != nil {
			w.warnPublish(metaErr)
			return false
		}
		if head == w.lastHead {
			return true
		}
	}
	if relay := w.e.cfg.Relay; relay != nil {
		err = relay.BranchMoved(ctx, w.run, head)
	} else {
		// A large pack that keeps arriving may take longer than a snapshot;
		// the publish ends itself once its pack stops arriving. It publishes
		// the HEAD read here, or nothing: a HEAD that moved since is the next
		// check's.
		_, err = w.e.publishRunBranch(context.WithoutCancel(ctx), w.run, head)
	}
	if errors.Is(err, errNotForward) {
		// The branch stays where it is; the next HEAD is published from it.
		w.warnPublish(err)
		w.lastHead = head
		return true
	}
	if err != nil {
		w.warnPublish(err)
		// The server may have staged the refused HEAD, so a return to the
		// HEAD published before is reported too. On the server's disk nothing
		// is staged, and a return to that HEAD publishes nothing: a member
		// may have pushed past it since.
		if w.e.cfg.Relay != nil {
			w.lastHead = ""
		}
		return false
	}
	w.lastHead = head
	return true
}

func (w *diffWatch) warnSnapshot(err error) {
	now := time.Now()
	if !w.lastSnapshotWarn.IsZero() && now.Sub(w.lastSnapshotWarn) < diffWarnInterval {
		return
	}
	w.lastSnapshotWarn = now
	slog.Warn("gitengine: diff snapshot failed", "run", string(w.run), "error", err)
}

func (w *diffWatch) warnPublish(err error) {
	now := time.Now()
	if !w.lastPublishWarn.IsZero() && now.Sub(w.lastPublishWarn) < diffWarnInterval {
		return
	}
	w.lastPublishWarn = now
	slog.Warn("gitengine: publish run branch failed", "run", string(w.run), "error", err)
}

// warnTree reports a snapshot whose tree could not be written. The stat set
// still publishes, so the timeline survives; what is lost is the interval
// diff behind that row.
func (w *diffWatch) warnTree(err error) {
	now := time.Now()
	if !w.lastTreeWarn.IsZero() && now.Sub(w.lastTreeWarn) < diffWarnInterval {
		return
	}
	w.lastTreeWarn = now
	slog.Warn("gitengine: diff snapshot tree could not be written; this interval has no per-interval diff",
		"run", string(w.run), "error", err)
}
