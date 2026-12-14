package gitengine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CheckoutObservation is what one read of a checkout found: the commit
// HEAD names, and whether the checkout's files and index are exactly that
// commit's.
type CheckoutObservation struct {
	Head  string
	Clean bool
}

// ObservedCheckout is a run's last finished checkout read and when it
// finished.
type ObservedCheckout struct {
	CheckoutObservation
	At time.Time
}

// LastObservation returns run's last checkout read that finished without
// an error since this server started. It runs no git and takes no lock git
// work takes.
func (e *Engine) LastObservation(run domain.RunID) (ObservedCheckout, bool) {
	seen, ok := e.observed.Load(run)
	if !ok {
		return ObservedCheckout{}, false
	}
	return seen.(ObservedCheckout), true
}

var (
	// ErrObserveExtraRepos refuses to observe a session with extra
	// repositories, whose state one commit cannot name.
	ErrObserveExtraRepos = errors.New("gitengine: the session has extra repositories")
	// ErrObserveNestedRepos refuses to observe a checkout with a
	// repository at a gitlink path, whose changes the read cannot see.
	ErrObserveNestedRepos = errors.New("gitengine: the checkout has a repository at a gitlink path")
	// ErrObserveBusy refuses a read while maxObservesPerRun reads of the
	// session's checkout are still running.
	ErrObserveBusy = errors.New("gitengine: earlier reads of the session's checkout are still running")
	// ErrObserveWaits refuses a read that would wait for a lock other git
	// work on the session holds.
	ErrObserveWaits = errors.New("gitengine: other git work on the session holds what the read needs")
)

type observeKey struct{}

// lockForRead takes m, or, in a read ObserveRun started, fails at once
// with ErrObserveWaits while another holds it.
func lockForRead(ctx context.Context, m ctxMutex) error {
	if ctx.Value(observeKey{}) == nil {
		return m.LockContext(ctx)
	}
	if !m.TryLock() {
		return ErrObserveWaits
	}
	return nil
}

// maxObservesPerRun bounds the reads of one session's checkout that run at
// once, including those whose caller stopped waiting.
const maxObservesPerRun = 2

// ObserveRun reads run's checkout now, on the host or through its VM's
// guest, and returns once ctx ends even when the read goes on. Every
// failure is an error, never a guess: a session with extra repositories
// or a repository at a gitlink path, a guest older than the read, a VM
// that is not running, a commit the server cannot confirm, a HEAD that
// moved during the read, too many reads still running, a lock other git
// work holds (ErrObserveWaits), or ctx ending.
func (e *Engine) ObserveRun(ctx context.Context, run domain.RunID) (CheckoutObservation, error) {
	e.mu.Lock()
	if e.observing[run] >= maxObservesPerRun {
		e.mu.Unlock()
		return CheckoutObservation{}, ErrObserveBusy
	}
	if e.observing == nil {
		e.observing = make(map[domain.RunID]int)
	}
	e.observing[run]++
	e.mu.Unlock()
	type result struct {
		seen CheckoutObservation
		err  error
	}
	done := make(chan result, 1)
	// The read is cancelled, never past its deadline, when the caller's
	// context ends: work that outlives a deadline (checkoutReader) stops
	// only on cancellation, and it holds the run's alternates lock.
	readCtx, cancel := context.WithCancel(context.WithValue(context.WithoutCancel(ctx), observeKey{}, true))
	stop := context.AfterFunc(ctx, cancel)
	go func() {
		defer stop()
		defer cancel()
		defer func() {
			e.mu.Lock()
			if e.observing[run]--; e.observing[run] == 0 {
				delete(e.observing, run)
			}
			e.mu.Unlock()
		}()
		seen, err := e.observeRun(readCtx, run)
		if err == nil {
			e.observed.Store(run, ObservedCheckout{CheckoutObservation: seen, At: time.Now()})
		}
		done <- result{seen, err}
	}()
	select {
	case r := <-done:
		return r.seen, r.err
	case <-ctx.Done():
		return CheckoutObservation{}, ctx.Err()
	}
}

func (e *Engine) observeRun(ctx context.Context, run domain.RunID) (CheckoutObservation, error) {
	extras, err := e.extraKeys(run, false)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if len(extras) > 0 {
		return CheckoutObservation{}, ErrObserveExtraRepos
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if !meta.VM {
		return e.ObserveCheckout(ctx, run)
	}
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return CheckoutObservation{}, err
	}
	head, clean, err := g.Observe(ctx, string(run))
	if err != nil {
		return CheckoutObservation{}, vmErr(err)
	}
	if !validObjectID(head) || len(head) != len(meta.Base) {
		return CheckoutObservation{}, fmt.Errorf("gitengine: observe %s: the guest named no commit", run)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if kind, _, kindErr := e.gitBareBounded(ctx, store, 64, "cat-file", "-t", head); kindErr != nil || strings.TrimSpace(kind) != "commit" {
		return CheckoutObservation{}, fmt.Errorf("gitengine: observe %s: the guest named %s, which the server holds no commit for: %v", run, head, kindErr)
	}
	return CheckoutObservation{Head: head, Clean: clean}, nil
}

// ObserveCheckout reads key's checkout on this machine's disk: HEAD; then
// whether git status over HEAD's tree, with the checkout's ignore rules,
// lists anything; then whether a copy of the checkout's own index differs
// from HEAD or names a repository at a gitlink path; then HEAD again, which
// must not have moved.
func (e *Engine) ObserveCheckout(ctx context.Context, key domain.RunID) (CheckoutObservation, error) {
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return CheckoutObservation{}, err
	}
	head, err := e.checkoutHead(ctx, key, checkout)
	if err != nil {
		return CheckoutObservation{}, err
	}
	store, err := e.snapshotStorePath(key)
	if err != nil {
		return CheckoutObservation{}, err
	}
	dirty, err := e.worktreeDirty(ctx, key, checkout, store, "", head)
	if err != nil {
		return CheckoutObservation{}, err
	}
	staged, err := e.indexDiffers(ctx, key, checkout, head)
	if err != nil {
		return CheckoutObservation{}, err
	}
	again, err := e.checkoutHead(ctx, key, checkout)
	if err != nil {
		return CheckoutObservation{}, err
	}
	if again != head {
		return CheckoutObservation{}, fmt.Errorf("gitengine: observe %s: HEAD moved from %s to %s", key, head, again)
	}
	return CheckoutObservation{Head: head, Clean: !dirty && !staged}, nil
}

// indexDiffers reports whether a copy of key's index differs from head,
// unmerged entries included, and refuses one naming a repository at a
// gitlink path.
func (e *Engine) indexDiffers(ctx context.Context, key domain.RunID, checkout, head string) (bool, error) {
	call, release, err := e.checkoutGit(ctx, key, checkout)
	if err != nil {
		return false, err
	}
	defer release()
	gitlinks, err := e.indexGitlinks(ctx, call)
	if err != nil {
		return false, err
	}
	if len(gitlinks) > 0 {
		tree, treeErr := e.openCheckoutTree(checkout)
		if treeErr != nil {
			return false, treeErr
		}
		defer func() { _ = tree.root.Close() }()
		for _, gitlink := range gitlinks {
			if _, repo := tree.repoAt(gitlink.path); repo {
				return false, fmt.Errorf("%w: %s", ErrObserveNestedRepos, gitlink.path)
			}
		}
	}
	out, _, err := e.runGitWith(ctx, call, nil, 256, "diff-index", "--cached", "--name-only", head)
	return out != "", err
}
