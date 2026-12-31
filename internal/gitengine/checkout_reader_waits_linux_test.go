package gitengine

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// readerHolds take a lock that a checkout reader's paths wait for, as
// another operation would hold it, and return its release.
var readerHolds = map[string]func(t *testing.T, e *Engine) (release func()){
	"alternates": func(_ *testing.T, e *Engine) func() {
		locks := e.storeLocksOf(readerRun)
		locks.alternates.Lock()
		return locks.alternates.Unlock
	},
	"copies read": func(_ *testing.T, e *Engine) func() {
		locks := e.storeLocksOf(readerRun)
		locks.copies.RLock()
		return locks.copies.RUnlock
	},
	"pack check": func(t *testing.T, e *Engine) func() {
		checkout, err := e.checkoutPath(readerRun)
		if err != nil {
			t.Fatal(err)
		}
		newPack(t, checkout, 1<<10)
		return holdCheckTurns(t, e)
	},
	"alternates once the checkout is gone": func(_ *testing.T, e *Engine) func() {
		locks := e.storeLocksOf(readerRun)
		var mu sync.Mutex
		var held, released bool
		remove := e.cfg.RemoveCheckout
		e.cfg.RemoveCheckout = func(ctx context.Context, path string) error {
			mu.Lock()
			if !released && !held {
				locks.alternates.Lock()
				held = true
			}
			mu.Unlock()
			return remove(ctx, path)
		}
		return func() {
			mu.Lock()
			defer mu.Unlock()
			released = true
			if held {
				locks.alternates.Unlock()
			}
		}
	},
}

type readerWait struct {
	name  string
	holds []string
	// deadline is how far ahead the running-out deadline is set; paths
	// that run git before their wait get longer to reach it.
	deadline time.Duration
	call     func(ctx context.Context, t *testing.T, e *Engine, checkout, store string) error
	// gone, when set, must not exist once the call is repeated after the
	// hold ends: a removal that gave up is finished by the next one.
	gone func(store string) string
}

func readerDir(store string) string { return filepath.Join(store, checkoutReaderDir) }

// readerWaits are the paths that wait for a checkout reader's locks or its
// pack check. Two
// waits are left out. checkoutIndexCopy's copies.RLock: every writer of
// copies holds alternates, and that RLock is taken under alternates, so it
// never waits. reserveCopy's vmReceiveMu: it is held for short sections
// only.
var readerWaits = []readerWait{
	{name: "scratchObjects", holds: []string{"alternates", "pack check"}, call: func(ctx context.Context, _ *testing.T, e *Engine, checkout, store string) error {
		_, err := e.scratchObjects(ctx, store, checkout, readerRun)
		return err
	}},
	{name: "linkOwnObjects", holds: []string{"alternates", "pack check"}, call: func(ctx context.Context, t *testing.T, e *Engine, checkout, store string) error {
		return e.linkOwnObjects(ctx, readerRun, store, checkout, t.TempDir())
	}},
	{name: "checkoutIndexCopy", holds: []string{"alternates"}, call: func(ctx context.Context, _ *testing.T, e *Engine, checkout, _ string) error {
		_, _, release, err := e.checkoutIndexCopy(ctx, readerRun, checkout)
		if err == nil {
			release()
		}
		return err
	}},
	{name: "seedCheckoutIndex", holds: []string{"alternates"}, call: func(ctx context.Context, t *testing.T, e *Engine, checkout, _ string) error {
		_, err := e.seedCheckoutIndex(ctx, readerRun, checkout, filepath.Join(t.TempDir(), "index"))
		return err
	}},
	{name: "live read", holds: []string{"alternates", "pack check"}, call: func(ctx context.Context, _ *testing.T, e *Engine, checkout, _ string) error {
		_, err := e.gitCheckout(ctx, readerRun, checkout, "rev-parse", "HEAD")
		return err
	}},
	{name: "RunPatch", holds: []string{"alternates", "pack check"}, call: func(ctx context.Context, _ *testing.T, e *Engine, _, _ string) error {
		_, err := e.RunPatch(ctx, readerRun, PatchRequest{})
		return err
	}},
	{name: "holdIndexCopies", holds: []string{"alternates", "copies read"}, call: func(ctx context.Context, _ *testing.T, e *Engine, _, _ string) error {
		unlock, err := e.holdIndexCopies(ctx, readerRun)
		if err == nil {
			unlock()
		}
		return err
	}},
	{name: "removeIndexCopies", holds: []string{"alternates", "copies read"}, call: func(ctx context.Context, _ *testing.T, e *Engine, _, store string) error {
		return e.removeIndexCopies(ctx, readerRun, store)
	}},
	{name: "switchAlternates", holds: []string{"alternates"}, call: func(ctx context.Context, _ *testing.T, e *Engine, _, store string) error {
		return e.switchAlternates(ctx, store, "", "", readerRun)
	}},
	{name: "dropCheckoutReader", holds: []string{"alternates"}, gone: readerDir, call: func(ctx context.Context, _ *testing.T, e *Engine, _, store string) error {
		return e.dropCheckoutReader(ctx, readerRun, store)
	}},
	{name: "ForgetCheckoutHistory", holds: []string{"alternates", "copies read"}, gone: func(store string) string { return store }, call: func(ctx context.Context, _ *testing.T, e *Engine, _, _ string) error {
		return e.ForgetCheckoutHistory(ctx, readerRun)
	}},
	{name: "RemoveRunHistory", holds: []string{"alternates", "copies read"}, gone: func(store string) string { return store }, call: func(ctx context.Context, _ *testing.T, e *Engine, _, _ string) error {
		return e.RemoveRunHistory(ctx, readerRun)
	}},
	{name: "RemoveRunCheckout", holds: []string{"alternates once the checkout is gone"}, deadline: 3 * time.Second, gone: readerDir, call: func(ctx context.Context, _ *testing.T, e *Engine, _, _ string) error {
		return e.RemoveRunCheckout(ctx, readerRun)
	}},
	{name: "detachSnapshotStore", holds: []string{"alternates", "copies read"}, deadline: 3 * time.Second, call: func(ctx context.Context, _ *testing.T, e *Engine, checkout, _ string) error {
		release, err := e.detachSnapshotStore(ctx, readerRun, checkout)
		release()
		return err
	}},
	{name: "restartSpareHistory", holds: []string{"alternates", "copies read"}, deadline: 3 * time.Second, call: func(ctx context.Context, _ *testing.T, e *Engine, _, _ string) error {
		meta, err := e.readRunMeta(readerRun)
		if err != nil {
			return err
		}
		repo, err := e.existingRepoPath(meta.Workspace)
		if err != nil {
			return err
		}
		return e.restartSpareHistory(ctx, readerRun, repo, meta, meta.Base, meta.BaseBranch, func(string) {})
	}},
}

// TestCheckoutReaderWaitsEndAtTheirDeadline holds each lock a checkout
// reader's refresh, read or removal waits for and runs the path with a
// deadline already past, then with one that runs out while it waits.
func TestCheckoutReaderWaitsEndAtTheirDeadline(t *testing.T) {
	const bound = time.Second
	for _, w := range readerWaits {
		for _, held := range w.holds {
			for _, running := range []bool{false, true} {
				deadline := -time.Second
				if running {
					deadline = cmp.Or(w.deadline, 300*time.Millisecond)
				}
				t.Run(w.name+"/"+held+"/"+map[bool]string{false: "passed", true: "running out"}[running], func(t *testing.T) {
					e, checkout := writeCheckout(t, readerWS, readerRun)
					runCheckoutGit(t, checkout, "repack", "-adq")
					readerSnapshot(t, e, checkout)
					putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
					runCheckoutGit(t, checkout, "add", "new.txt")
					store, err := e.snapshotStorePath(readerRun)
					if err != nil {
						t.Fatal(err)
					}
					release := readerHolds[held](t, e)
					start := time.Now()
					ctx, cancel := context.WithDeadline(t.Context(), start.Add(deadline))
					defer cancel()
					done := make(chan error, 1)
					go func() { done <- w.call(ctx, t, e, checkout, store) }()
					select {
					case err = <-done:
						release()
					case <-time.After(max(deadline, 0) + bound):
						release()
						err = <-done
						t.Fatalf("still waiting %s past its deadline with %s held (then: %v)", bound, held, err)
					}
					took := time.Since(start)
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("returned after %s with %v, want its deadline", took.Round(time.Millisecond), err)
					}
					if running && took < deadline {
						t.Fatalf("returned after %s, before its %s deadline: %v", took.Round(time.Millisecond), deadline, err)
					}
					if w.gone == nil {
						return
					}
					if err = w.call(t.Context(), t, e, checkout, store); err != nil {
						t.Fatalf("the next call: %v", err)
					}
					if _, err = os.Stat(w.gone(store)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s is still there after the next call: %v", w.gone(store), err)
					}
				})
			}
		}
	}
}
