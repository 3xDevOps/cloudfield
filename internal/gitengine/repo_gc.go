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
	evidencePruneDelay   = 30 * time.Second
	evidencePruneTimeout = 5 * time.Minute
	// compactIdle is how long a workspace repository must go without a
	// write before it is compacted.
	compactIdle = 10 * time.Minute
	// compactTimeout bounds a compaction, and so how long it holds
	// fileWriteMu, which every file save, mirror refresh and evidence
	// capture takes. Packing 50,000 loose objects took 2 to 4 s on a
	// loaded 8-CPU host.
	compactTimeout = time.Minute
	// compactLoose is how many loose objects a compaction waits for before
	// it packs them, git's gc.auto default; compactBatch is the most one
	// compaction packs, as git maintenance's loose-objects task does.
	compactLoose = 6700
	compactBatch = 50000
)

// errCompactLater leaves a compaction for later: its workspace is in use,
// or it has more loose objects than one compaction packs.
var errCompactLater = errors.New("gitengine: compaction left for later")

// repoGC is one workspace's pending gc of one kind. A request while the
// gc runs sets again, which schedules one more gc after it.
type repoGC struct {
	timer   *time.Timer
	running bool
	again   bool
}

// repoGCs is one kind of gc: the evidence prune or the compaction. A
// request while the gc waits starts the wait over.
type repoGCs struct {
	pending map[domain.WorkspaceID]*repoGC
	delay   time.Duration
	timeout time.Duration
	run     func(context.Context, domain.WorkspaceID) error
	failed  string
}

// compactAfterWrite records a write into ws's repository and schedules its
// compaction for once the repository has had none for the compaction's
// delay.
func (e *Engine) compactAfterWrite(ws domain.WorkspaceID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastWrite[ws] = time.Now()
	e.scheduleRepoGCLocked(&e.compactions, ws)
}

// scheduleRepoGCLocked runs gcs's gc of ws after its delay. The caller
// holds e.mu.
func (e *Engine) scheduleRepoGCLocked(gcs *repoGCs, ws domain.WorkspaceID) {
	if e.closed {
		return
	}
	p := gcs.pending[ws]
	switch {
	case p == nil:
		p = &repoGC{}
		p.timer = time.AfterFunc(gcs.delay, func() { e.runRepoGC(gcs, ws, p) })
		gcs.pending[ws] = p
	case p.running:
		p.again = true
	// Stop fails only once the timer fired. That callback is waiting for
	// e.mu and its gc starts after this request, so it covers this
	// request too.
	case p.timer.Stop():
		p.timer.Reset(gcs.delay)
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
	later := errors.Is(err, errCompactLater)
	if err != nil && !later && !errors.Is(err, ErrRepoNotFound) && e.pruneCtx.Err() == nil {
		slog.Warn(gcs.failed, "workspace", string(ws), "error", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	p.running = false
	if (p.again || later) && !e.closed {
		p.timer.Reset(gcs.delay)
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

// compactRepo packs the loose objects that writes leave in ws's
// repository, since gitEnv turns off the gc and maintenance that fetch and
// push would start. It runs only on an idle repository: no session uses it
// (Config.WorkspaceIdle), no session checkout of it is watched, and nothing
// was written into it for compactIdle. It holds the evidence prune's locks.
//
// Once there are compactLoose loose objects it packs up to compactBatch of
// them, reachable or not, into one pack without deltas, which is fast and
// bounded, and prune-packed deletes their loose copies. It deletes no
// object, so nothing a session's history or a fetch that finds an old
// commit already present relies on can go; the evidence prune's gc folds
// the packs together.
func (e *Engine) compactRepo(ctx context.Context, ws domain.WorkspaceID) error {
	if e.cfg.WorkspaceIdle != nil {
		idle, err := e.cfg.WorkspaceIdle(ctx, ws)
		if err != nil {
			return err
		}
		if !idle {
			return errCompactLater
		}
	}
	unlock, err := e.lockRepoRewrite(ctx, ws, &e.fileWriteMu, &e.repoMaintenanceMu)
	if err != nil {
		return err
	}
	defer unlock()
	if e.repoInUse(ws) {
		return errCompactLater
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	ids, err := looseObjectIDs(ctx, repo, compactBatch)
	if err != nil || len(ids) < compactLoose {
		return err
	}
	list := []byte(strings.Join(ids, "\n") + "\n")
	if err = e.runRepoGit(ctx, repo, e.gitEnv(), list, "pack-objects", "--quiet", "--window=0", filepath.Join("objects", "pack", "pack")); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: git pack-objects: %w", err)
	}
	if err = e.runRepoGit(ctx, repo, e.gitEnv(), nil, "prune-packed", "--quiet"); err != nil {
		return fmt.Errorf("gitengine: compact workspace repository: git prune-packed: %w", err)
	}
	if len(ids) == compactBatch {
		return errCompactLater
	}
	return nil
}

// repoInUse reports a write into ws's repository within compactIdle, or a
// watched session checkout of it. The caller holds the repository's lock,
// so neither can start a write that a compaction then races.
func (e *Engine) repoInUse(ws domain.WorkspaceID) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Since(e.lastWrite[ws]) < e.compactions.delay {
		return true
	}
	for run := range e.watches {
		if e.registry[run].workspace == ws {
			return true
		}
	}
	return false
}

// looseObjectIDs lists up to limit of repo's loose objects.
func looseObjectIDs(ctx context.Context, repo string, limit int) ([]string, error) {
	objects := filepath.Join(repo, "objects")
	dirs, err := os.ReadDir(objects)
	if err != nil {
		return nil, fmt.Errorf("gitengine: list loose objects: %w", err)
	}
	var ids []string
	for _, dir := range dirs {
		name := dir.Name()
		if !dir.IsDir() || len(name) != 2 {
			continue
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		files, readErr := os.ReadDir(filepath.Join(objects, name))
		if readErr != nil {
			return nil, fmt.Errorf("gitengine: list loose objects: %w", readErr)
		}
		for _, file := range files {
			if id := name + file.Name(); validObjectID(id) {
				if ids = append(ids, id); len(ids) == limit {
					return ids, nil
				}
			}
		}
	}
	return ids, nil
}

// runRepoGit runs a git that rewrites repo's object store, with stdin as
// its input.
func (e *Engine) runRepoGit(ctx context.Context, repo string, env []string, stdin []byte, args ...string) error {
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, append([]string{"-C", repo, "-c", "safe.directory=*"}, args...)...)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// Its repack, pack-objects and prune children outlive a killed git and
	// would keep rewriting the repository after the locks are released.
	if err := runInProcessGroup(cmd); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
