package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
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
	if err != nil && !errors.Is(err, ErrRepoNotFound) && e.pruneCtx.Err() == nil {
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

// lockRepoRewrite takes what a gc that deletes object files of ws's
// repository holds: ws's repository lock alone, which waits for the clones
// of it, and the engine-wide locks in engine, in that order.
//
// It never waits for the workspace's clones while it holds an engine-wide
// lock, nor for an engine-wide lock while it holds back the workspace's
// launches. It waits for each kind holding nothing, only tries the other,
// and goes round again until one try succeeds: a stream of launches leaves
// the engine locks to try, and a busy engine lock leaves the moments the
// workspace has no clone running.
func (e *Engine) lockRepoRewrite(ctx context.Context, ws domain.WorkspaceID, engine ...*sync.Mutex) (unlock func(), err error) {
	lock := e.repoLock(ws)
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
		lock.Lock()
		if tryEngine() {
			break
		}
		lock.Unlock()
		for _, mu := range engine {
			mu.Lock()
		}
		if lock.TryLock() {
			break
		}
		unlockEngine(len(engine))
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
	}
	unlock = func() {
		lock.Unlock()
		unlockEngine(len(engine))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		unlock()
		return nil, ctxErr
	}
	return unlock, nil
}

// compactRepo runs git gc --auto on ws's repository. Since gitEnv turns
// off the gc and maintenance that fetch and push would start, this is
// what packs the loose objects writes leave there. gc --auto does nothing
// until objects/17 holds more than gc.auto/256 loose objects (27 at the
// default 6700), and then keeps every object a ref or reflog reaches and
// every unreachable one younger than gc.pruneExpire (two weeks).
//
// Unlike the evidence prune it takes no fileWriteMu: what a concurrent
// write has just written is younger than that, so no writer loses an
// object to it. It takes repoMaintenanceMu, under which shareHistory
// checks that the repository holds a fork point and then pins it: an
// unreachable fork point older than two weeks could go in between.
func (e *Engine) compactRepo(ctx context.Context, ws domain.WorkspaceID) error {
	unlock, err := e.lockRepoRewrite(ctx, ws, &e.repoMaintenanceMu)
	if err != nil {
		return err
	}
	defer unlock()
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	// A detached gc would go on rewriting the repository after the locks
	// are released.
	if err = e.runGC(ctx, repo, e.gitEnv("gc.autoDetach=false"), "--auto", "--quiet"); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: %w", err)
	}
	return nil
}

func (e *Engine) runGC(ctx context.Context, repo string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, append([]string{"-C", repo, "-c", "safe.directory=*", "gc"}, args...)...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// gc's repack, pack-objects and prune children outlive a killed gc and
	// would keep rewriting the repository after the locks are released.
	if err := runInProcessGroup(cmd); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
