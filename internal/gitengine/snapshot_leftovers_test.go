package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitview"
)

// countingContext counts its Err calls once the file armed exists and
// reports its deadline passed from the limit-th on; with limit 0 it never
// does. Its Done never closes, so no git it started is killed.
type countingContext struct {
	context.Context
	armed string
	calls *int
	limit int
}

func (c countingContext) Err() error {
	if _, err := os.Stat(c.armed); err != nil {
		return c.Context.Err()
	}
	*c.calls++
	if c.limit > 0 && *c.calls >= c.limit {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

// A stats step whose deadline passes once the untracked files spent the
// read budget ends with the deadline; one still live counts what is left
// as truncated.
func TestAStatsStepPastTheReadBudgetEndsWithItsDeadline(t *testing.T) {
	run := domain.RunID("run-stats-budget")
	e, checkout := gitFilesCheckout(t, "ws-stats-budget", run)
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	for i := range MaxSnapshotInputBytes / countBytesCap {
		if err = os.WriteFile(filepath.Join(checkout, fmt.Sprintf("a%02d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err = os.Truncate(filepath.Join(checkout, fmt.Sprintf("a%02d", i)), countBytesCap); err != nil {
			t.Fatal(err)
		}
	}
	real, err := exec.LookPath(e.cfg.GitPath)
	if err != nil {
		t.Fatal(err)
	}
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	armed := filepath.Join(dir, "armed")
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case " $* " in *" ls-files --others --exclude-standard -z "*)
	if [ "$1" = %[2]s ]; then %[3]q "$@"; else %[4]q "$@"; fi
	rc=$?
	: > %[1]q
	exit $rc ;; esac`, armed, gitview.Command, self, real))
	stats := func(limit int) (int, []events.FileDiffStat, bool, error) {
		t.Helper()
		if removeErr := os.Remove(armed); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			t.Fatal(removeErr)
		}
		calls := 0
		files, truncated, statsErr := e.diffStats(countingContext{Context: t.Context(), armed: armed, calls: &calls, limit: limit}, run, checkout, meta.Base)
		return calls, files, truncated, statsErr
	}
	calls, _, truncated, err := stats(0)
	if err != nil || truncated {
		t.Fatalf("stats over files that spend the whole budget: truncated %t, %v", truncated, err)
	}
	writeGitFile(t, filepath.Join(checkout, "b"), "b\n")
	if _, _, _, err = stats(calls + 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a stats step whose deadline passed after the read budget ran out returned %v, want the deadline", err)
	}
	_, files, truncated, err := stats(0)
	if err != nil || !truncated || !slices.ContainsFunc(files, func(f events.FileDiffStat) bool { return f.Path == "b" }) {
		t.Fatalf("a live stats step past the budget: truncated %t, files %d, %v; want b counted as truncated", truncated, len(files), err)
	}
}

// The first capture of a checkout with no index of its own completes
// beside the staging index's lock a killed git left in the store.
func TestAStaleIndexLockDoesNotStopAFirstCapture(t *testing.T) {
	run := domain.RunID("run-stale-index-lock")
	e, checkout := gitFilesCheckout(t, "ws-stale-index-lock", run)
	if err := os.Remove(filepath.Join(checkout, ".git", "index")); err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "new.txt"), []byte("new\n"))
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(store, "index.lock"), "")
	if _, err = snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatalf("a first capture beside a stale index lock: %v", err)
	}
}

// The locks a git killed at its step's end leaves on the snapshot's refs,
// and packed-refs.lock, stop neither the next snapshot nor the server's
// record of a VM's.
func TestStaleRefLocksDoNotStopTheNextSnapshot(t *testing.T) {
	run := domain.RunID("run-stale-ref-locks")
	e, checkout := gitFilesCheckout(t, "ws-stale-ref-locks", run)
	first, err := snapshotOnce(t, e, run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	plant := func() {
		t.Helper()
		for _, name := range []string{"packed-refs", "refs/aether/base", "refs/aether/latest", "refs/aether/published",
			"refs/aether/inflight/tree", snapshotHistoryRoot + first} {
			path := filepath.Join(store, filepath.FromSlash(name)) + ".lock"
			if mkdirErr := os.MkdirAll(filepath.Dir(path), 0o700); mkdirErr != nil {
				t.Fatal(mkdirErr)
			}
			writeGitFile(t, path, "")
		}
	}
	plant()
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	second, err := snapshotOnce(t, e, run, checkout)
	if err != nil || second == first {
		t.Fatalf("the snapshot after stale ref locks: %s, %v; want a new tree", second, err)
	}
	plant()
	tree, err := e.recordWatchSnapshot(e.steps(t.Context()), run, "", func() (string, bool, error) {
		fresh, retainErr := e.retainSnapshot(t.Context(), store, first)
		return first, fresh, retainErr
	}, func(string) error { return nil })
	if err != nil || tree != first {
		t.Fatalf("recording a VM's snapshot after stale ref locks: %s, %v; want %s", tree, err, first)
	}
	// A capture that records no interval, as evidence and a commit stage.
	plant()
	if _, err = e.writeSnapshotTreeLocked(t.Context(), run, checkout); err != nil {
		t.Fatalf("a capture after stale ref locks: %v", err)
	}
}

// Taking out what an ignore rule leaves out ends with its step.
func TestDropIgnoredEndsWithItsStep(t *testing.T) {
	run := domain.RunID("run-drop-ignored-step")
	e, checkout := gitFilesCheckout(t, "ws-drop-ignored-step", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	index, base, err := e.keptIndex(t.Context(), store, checkout, run)
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(checkout, "new.txt"), []byte("new\n"))
	if err = e.stageBatches(sameContext(t.Context()), checkout, index, []treeEntry{{path: "new.txt", size: 4}}); err != nil {
		t.Fatal(err)
	}
	expire := filepath.Join(t.TempDir(), "expire")
	writeGitFile(t, expire, "")
	if err = e.dropIgnored(expiringContext{Context: t.Context(), expire: expire}, checkout, store, base, index); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dropIgnored past its step's end returned %v, want the deadline", err)
	}
}

// An init killed with its step, which leaves config.lock and HEAD.lock,
// runs again.
func TestAKilledInitRunsAgain(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-killed-init", "run-killed-init")
	dir := t.TempDir()
	for _, name := range []string{"config.lock", "HEAD.lock"} {
		writeGitFile(t, filepath.Join(dir, name), "")
	}
	if err := e.ensureScratchGitDir(t.Context(), dir, checkout); err != nil {
		t.Fatalf("an init beside the locks of a killed one: %v", err)
	}
}

// Listing the store's loose objects ends with its step, and a snapshot
// removes a partly written object a killed git left.
func TestStoreLooseObjectsEndsWithItsStepAndDropsPartObjects(t *testing.T) {
	run := domain.RunID("run-part-objects")
	e, checkout := gitFilesCheckout(t, "ws-part-objects", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(store, "objects", "ab", "tmp_obj_killed")
	if err = os.MkdirAll(filepath.Dir(part), 0o700); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, part, "part")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = storeLooseObjects(ctx, store); !errors.Is(err, context.Canceled) {
		t.Fatalf("listing the loose objects with its step ended returned %v, want the step's end", err)
	}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	if _, err = snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the partly written object is still there after a snapshot: %v", err)
	}
}

// Leaving the index's gitlinks out of git add -A ends with its step.
func TestLeavingOutGitlinksEndsWithItsStep(t *testing.T) {
	run := domain.RunID("run-gitlinks-step")
	e, checkout := gitFilesCheckout(t, "ws-gitlinks-step", run)
	nestedRepo(t, filepath.Join(checkout, "inner"), "one")
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(store, "index")
	entries, err := e.indexEntries(t.Context(), store, index)
	if err != nil || entries["inner"].mode != "160000" {
		t.Fatalf("the staging index holds %+v at inner, %v; want a gitlink", entries["inner"], err)
	}
	call, err := e.worktreeGit(t.Context(), checkout, store, index, filepath.Join(store, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	expire := filepath.Join(t.TempDir(), "expire")
	writeGitFile(t, expire, "")
	if _, _, err = e.leaveOutGitlinks(expiringContext{Context: t.Context(), expire: expire}, checkout, call, nil, []string{"add", "-A"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("leaving out gitlinks past its step's end returned %v, want the deadline", err)
	}
}

// A held pin a step killed leaves its ref's lock; a later pin goes ahead
// once the lock is older than a step.
func TestAStaleHeldPinLockDoesNotStopAPin(t *testing.T) {
	run := domain.RunID("run-held-pin-lock")
	e, checkout := gitFilesCheckout(t, "ws-held-pin-lock", run)
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(repo, filepath.FromSlash(heldPinRoot+string(run))) + ".lock"
	if err = os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, lock, "")
	old := time.Now().Add(-2 * snapshotTimeout)
	if err = os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if err = e.pinHeld(t.Context(), repo, run, map[string]string{meta.Base: "commit"}); err != nil {
		t.Fatalf("a pin beside the stale lock of a killed one: %v", err)
	}
}

// A watch outside a VM stopped on purpose during its HEAD and base step,
// or while it stages, publishes nothing: no not_current and no failed
// snapshot for the snapshot the stop cut short.
func TestAStoppedWatchPublishesNoNotCurrent(t *testing.T) {
	for name, step := range map[string]string{"base step": "merge-base", "staging": "add -A"} {
		t.Run(name, func(t *testing.T) {
			run := domain.RunID("run-stopped")
			e, checkout := gitFilesCheckout(t, "ws-stopped", run)
			bus, err := events.NewInProc(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bus.Close() })
			e.cfg.Bus = bus
			e.mu.Lock()
			e.registry[run] = runInfo{workspace: "ws-stopped", branch: "main"}
			e.mu.Unlock()
			sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sub.Close() })
			gitFileTest(t, checkout, "update-ref", "refs/remotes/origin/main", "HEAD")
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			ran := filepath.Join(dir, "ran")
			useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case " $* " in *" %s "*) : > %q && exec /bin/sleep 60 ;; esac`, step, ran))
			ctx, cancel := context.WithCancel(t.Context())
			w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: ctx, cancel: cancel}
			go func() {
				for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
					if _, statErr := os.Stat(ran); statErr == nil {
						break
					}
				}
				w.cancel()
			}()
			writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
			w.snapshot()
			if _, err = os.Stat(ran); err != nil {
				t.Fatalf("the snapshot never reached git %s", step)
			}
			select {
			case ev := <-sub.Events():
				t.Fatalf("a watch stopped during git %s published %+v", step, ev.Payload)
			case <-time.After(2 * time.Second):
			}
			if _, err = os.Stat(filepath.Join(checkout+snapshotStoreSuffix, notCurrentFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a watch stopped during git %s kept a not-current state: %v", step, err)
			}
		})
	}
}
