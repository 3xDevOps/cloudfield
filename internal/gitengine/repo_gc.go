package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	// repoLockPoll is how often a gc tries a workspace's write lock. It
	// never waits in it: a waiting writer would hold back every new push
	// and publish behind the one it waits for, which may be a long upload.
	repoLockPoll         = 100 * time.Millisecond
	repoGCDelay          = 30 * time.Second
	evidencePruneTimeout = 5 * time.Minute
	// A first compaction of 100,000 loose objects took 44 to 199 s on a
	// loaded 8-CPU host.
	compactTimeout = 15 * time.Minute
)

// repoGC is one workspace's pending gc of one kind. A request while the
// gc runs sets again, which schedules one more gc after it.
type repoGC struct {
	timer   *time.Timer
	running bool
	again   bool
}

// repoGCs is one kind of gc: the evidence prune or the compaction.
type repoGCs struct {
	pending map[domain.WorkspaceID]*repoGC
	// restart makes a request while the gc waits start the wait over, so
	// a burst costs one gc. Without it the waiting gc covers the request,
	// so a steady stream of writes cannot put the gc off for ever.
	restart bool
	timeout time.Duration
	run     func(context.Context, domain.WorkspaceID) error
	failed  string
}

// compactAfterWrite schedules the compaction of ws's repository after a
// write into it.
func (e *Engine) compactAfterWrite(ws domain.WorkspaceID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scheduleRepoGCLocked(&e.compactions, ws)
}

// scheduleRepoGCLocked runs gcs's gc of ws after gcDelay. The caller holds
// e.mu.
func (e *Engine) scheduleRepoGCLocked(gcs *repoGCs, ws domain.WorkspaceID) {
	if e.closed {
		return
	}
	p := gcs.pending[ws]
	switch {
	case p == nil:
		p = &repoGC{}
		p.timer = time.AfterFunc(e.gcDelay, func() { e.runRepoGC(gcs, ws, p) })
		gcs.pending[ws] = p
	case p.running:
		p.again = true
	case !gcs.restart:
	// Stop fails only once the timer fired. That callback is waiting for
	// e.mu and its gc starts after this request, so it covers this
	// request too.
	case p.timer.Stop():
		p.timer.Reset(e.gcDelay)
	}
}

func (e *Engine) runRepoGC(gcs *repoGCs, ws domain.WorkspaceID, p *repoGC) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	p.running, p.again = true, false
	e.prunesRunning.Add(1)
	e.mu.Unlock()
	defer e.prunesRunning.Done()

	ctx, cancel := context.WithTimeout(e.pruneCtx, gcs.timeout)
	err := gcs.run(ctx, ws)
	cancel()
	if err != nil && !errors.Is(err, ErrRepoNotFound) && !errors.Is(err, errRepoRemoving) && e.pruneCtx.Err() == nil {
		slog.Warn(gcs.failed, "workspace", string(ws), "error", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	p.running = false
	if p.again && !e.closed {
		p.timer.Reset(e.gcDelay)
		return
	}
	delete(gcs.pending, ws)
}

// errRepoRemoving stops a gc of a workspace repository that
// ReserveWorkspaceRepoRemoval reserved for removal.
var errRepoRemoving = errors.New("gitengine: workspace repository is being removed")

// lockRepoRewrite takes what a gc that deletes object files of ws's
// repository holds: ws's write lock and its clone lock alone, so no push,
// publish or clone of it runs, and the engine-wide locks in engine, in that
// order.
//
// It only tries the write lock, every repoLockPoll. Holding it, it waits
// for the clone lock, which clones hold only while they copy files, and
// only tries the engine-wide locks; failing those, it lets both go and
// waits for them holding nothing. It fails with errRepoRemoving once the
// repository is reserved for removal.
func (e *Engine) lockRepoRewrite(ctx context.Context, ws domain.WorkspaceID, engine ...*sync.Mutex) (unlock func(), err error) {
	write, lock := e.repoWriteLock(ws), e.repoLock(ws)
	unlockEngine := func(n int) {
		for i := n - 1; i >= 0; i-- {
			engine[i].Unlock()
		}
	}
	tryEngine := func() bool {
		for i, mu := range engine {
			if !mu.TryLock() {
				unlockEngine(i)
				return false
			}
		}
		return true
	}
	for {
		if write.TryLock() {
			lock.Lock()
			if tryEngine() {
				break
			}
			lock.Unlock()
			write.Unlock()
			for _, mu := range engine {
				mu.Lock()
			}
			if write.TryLock() {
				if lock.TryLock() {
					break
				}
				write.Unlock()
			}
			unlockEngine(len(engine))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(repoLockPoll):
		}
	}
	unlock = func() {
		lock.Unlock()
		write.Unlock()
		unlockEngine(len(engine))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		unlock()
		return nil, ctxErr
	}
	e.mu.Lock()
	removing := e.repoRemovals[ws] > 0
	e.mu.Unlock()
	if removing {
		unlock()
		return nil, errRepoRemoving
	}
	return unlock, nil
}

// ReserveWorkspaceRepoRemoval keeps every later compaction and evidence
// prune of ws from starting until release, so a workspace deletion that
// holds it never meets one in RemoveWorkspaceRepo. It fails with
// ErrRepoBusy while a gc, clone, push or publish holds the repository, so
// the deletion can refuse before it deletes anything.
func (e *Engine) ReserveWorkspaceRepoRemoval(ws domain.WorkspaceID) (release func(), err error) {
	unlock, busy := e.tryRepoLocks(ws)
	e.mu.Lock()
	e.repoRemovals[ws]++
	e.mu.Unlock()
	release = sync.OnceFunc(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.repoRemovals[ws]--; e.repoRemovals[ws] == 0 {
			delete(e.repoRemovals, ws)
		}
	})
	if busy {
		release()
		return nil, fmt.Errorf("%w: %s", ErrRepoBusy, ws)
	}
	unlock()
	return release, nil
}

// tryRepoLocks tries ws's write lock and then its clone lock, both alone,
// and reports busy when either is held.
func (e *Engine) tryRepoLocks(ws domain.WorkspaceID) (unlock func(), busy bool) {
	write, lock := e.repoWriteLock(ws), e.repoLock(ws)
	if !write.TryLock() {
		return nil, true
	}
	if !lock.TryLock() {
		write.Unlock()
		return nil, true
	}
	return func() {
		lock.Unlock()
		write.Unlock()
	}, false
}

// compactRepo packs the loose objects that writes leave in ws's
// repository, since gitEnv turns off the gc and maintenance that fetch and
// push would start. It never deletes an object, only loose copies of
// packed ones and packs whose objects it has repacked, so nothing a writer,
// a session's history or a fetch that finds an old commit already present
// relies on can go:
//
//   - git gc --auto packs the reachable loose objects once objects/17
//     holds more than gc.auto/256 of them (27 at the default 6700), and
//     folds more than gc.autoPackLimit (50) packs into one, with
//     unreachable objects in a cruft pack. gc.pruneExpire=never keeps it
//     from pruning.
//   - The unreachable objects it leaves loose, git maintenance's
//     loose-objects task packs once there are maintenance.loose-objects.auto
//     loose objects, up to 50,000 a run. Run after the gc, it finds only
//     what the gc left.
//   - That task deletes the loose copies it packs only on its next run, so
//     prune-packed deletes them now.
//
// It takes no engine-wide lock. Only the evidence prune deletes objects.
func (e *Engine) compactRepo(ctx context.Context, ws domain.WorkspaceID) error {
	unlock, err := e.lockRepoRewrite(ctx, ws)
	if err != nil {
		return err
	}
	defer unlock()
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	// git maintenance run --auto quietly does nothing while this lock file
	// exists, and nothing else runs maintenance here, so one that exists
	// is stale and would stop every compaction.
	lock := filepath.Join(repo, "objects", "maintenance.lock")
	if _, statErr := os.Stat(lock); statErr == nil {
		return fmt.Errorf("gitengine: compact workspace repository: %s exists and stops git maintenance; remove it", lock)
	}
	// A detached gc would go on rewriting the repository after the locks
	// are released.
	// Without pack-refs and reflog expire the gc takes no ref lock, which
	// a ref update or deletion would otherwise wait for and fail on
	// (builtin/gc.c, gc_config and gc_before_repack).
	env := e.gitEnv("gc.autoDetach=false", "gc.pruneExpire=never", "gc.packRefs=false",
		"gc.reflogExpire=never", "gc.reflogExpireUnreachable=never", "maintenance.loose-objects.auto=6700")
	for _, args := range [][]string{
		{"gc", "--auto", "--quiet"},
		{"maintenance", "run", "--auto", "--quiet", "--task=loose-objects"},
		{"prune-packed", "--quiet"},
	} {
		if err = e.runRepoGit(ctx, repo, env, args...); err != nil {
			return fmt.Errorf("gitengine: compact workspace repository: git %s: %w", strings.Join(args, " "), err)
		}
	}
	return nil
}

// runRepoGit runs a git that rewrites repo's object store.
func (e *Engine) runRepoGit(ctx context.Context, repo string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, append([]string{"-C", repo, "-c", "safe.directory=*"}, args...)...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// Its repack, pack-objects and prune children outlive a killed git and
	// would keep rewriting the repository after the locks are released.
	if err := runInProcessGroup(cmd); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
