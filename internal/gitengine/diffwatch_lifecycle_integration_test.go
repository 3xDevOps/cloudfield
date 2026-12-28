//go:build integration

package gitengine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func awaitWatchPatch(t *testing.T, e *Engine, diffs events.Subscription, run domain.RunID, addedLine string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ev, ok := nextEvent(t, diffs, time.Until(deadline))
		if !ok {
			t.Fatalf("no snapshot patch containing %q", addedLine)
		}
		payload := ev.Payload.(events.RunDiffPayload)
		patch, err := e.RunPatch(t.Context(), run, PatchRequest{From: payload.ParentTree, To: payload.Tree})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(patch.Text, addedLine) {
			return
		}
	}
}

func TestDiffWatchResumesSwitchedCheckoutAtSameTip(t *testing.T) {
	ctx := t.Context()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	base := bareRevParse(t, e, "ws1", "refs/heads/main")
	// The source branch is a file where the backup's parent directory
	// would be. Only the bare workspace needs that directory.
	checkout, backup, err := e.CreateContinuingCheckout(ctx, "ws1", "run1", base, "main", "cloudfield/", "cloudfield", "", false)
	if err != nil {
		t.Fatal(err)
	}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	start := func() {
		t.Helper()
		if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
			t.Fatal(err)
		}
	}
	wantBranch := func(name string) {
		t.Helper()
		ev, ok := nextEvent(t, diffs, 5*time.Second)
		if !ok {
			t.Fatalf("no switch to %s reported", name)
		}
		if p := ev.Payload.(events.RunDiffPayload); p.WorkingBranch != name || p.Head != base {
			t.Fatalf("want %s at %s, got %+v", name, base, p)
		}
	}
	start()
	gitc(t, checkout, "switch", "-c", "topic/fix")
	wantBranch("topic/fix")
	e.StopDiffWatch("run1")
	start()
	gitc(t, checkout, "switch", "cloudfield")
	wantBranch("cloudfield")
	e.StopDiffWatch("run1")
	gitc(t, checkout, "switch", "--detach")
	start()
	wantBranch("HEAD")
	gitc(t, checkout, "switch", "topic/fix")
	wantBranch("topic/fix")
	branches := subscribeTypes(t, bus, events.TypeGitBranch)
	tip := gitc(t, checkout, "commit-tree", "HEAD^{tree}", "-p", base, "-m", "commit only")
	gitc(t, checkout, "update-ref", "refs/heads/topic/fix", tip, base)
	ev, ok := nextEvent(t, branches, 5*time.Second)
	if !ok || ev.Payload.(events.GitBranchPayload).Commit != tip || bareRevParse(t, e, "ws1", "refs/heads/"+backup) != tip {
		t.Fatalf("a ref-only update on the switched branch did not reach %s: %+v", backup, ev.Payload)
	}
}

func TestDiffWatchContinuesAfterBackendError(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	const run = "run-watch-error"
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", run, "main", "watch error", "")
	if err != nil {
		t.Fatal(err)
	}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	if err = e.StartDiffWatch(t.Context(), "ws1", run); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	watch := e.watches[run]
	e.mu.Unlock()
	select {
	case watch.(*diffWatch).watcher.Errors <- fsnotify.ErrEventOverflow:
	case <-time.After(time.Second):
		t.Fatal("backend error delivery blocked the watcher")
	}
	if err = os.WriteFile(filepath.Join(checkout, "after-error.txt"), []byte("still observed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+still observed")
	if err = os.WriteFile(filepath.Join(checkout, "after-error.txt"), []byte("still observed\nsubsequent edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+subsequent edit")
}

func TestDiffWatchFollowsRecreatedDirectoryInodes(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	e.cfg.QuietPeriod = 200 * time.Millisecond
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	const run = "run-watch-recreate"
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", run, "main", "watch recreate", "")
	if err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(checkout, "live")
	if err = os.MkdirAll(filepath.Join(live, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(live, "nested", "note.txt"), []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepared := filepath.Join(t.TempDir(), "prepared")
	if err = os.MkdirAll(filepath.Join(prepared, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(prepared, "nested", "note.txt"), []byte("replacement\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	if err = e.StartDiffWatch(t.Context(), "ws1", run); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(live, filepath.Join(t.TempDir(), "moved-away")); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(prepared, live); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+replacement")
	if err = os.WriteFile(filepath.Join(live, "nested", "note.txt"), []byte("replacement\nnew inode observed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+new inode observed")
}

// TestDiffWatchPollsWhenTheKernelRefusesAWatcher covers a host whose inotify
// budget is spent: the watch must start anyway, because a failed
// StartDiffWatch fails the whole launch, and snapshots and file activity
// must keep arriving. The kernel can refuse the instance itself or, once the
// instance exists, the checkout's watches.
func TestDiffWatchPollsWhenTheKernelRefusesAWatcher(t *testing.T) {
	refusals := map[string]func() (*fsnotify.Watcher, error){
		"instance": func() (*fsnotify.Watcher, error) {
			return nil, fmt.Errorf("couldn't initialize inotify: %w", syscall.EMFILE)
		},
		"watches": func() (*fsnotify.Watcher, error) {
			watcher, err := fsnotify.NewWatcher()
			if err != nil {
				return nil, err
			}
			return watcher, watcher.Close()
		},
	}
	for name, refuse := range refusals {
		t.Run(name, func(t *testing.T) {
			newWatcher = refuse
			t.Cleanup(func() { newWatcher = fsnotify.NewWatcher })

			bus, err := events.NewInProc(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bus.Close() })
			e := newTestEngine(t, bus)
			url := serveTransport(t, e)
			seedWorkspace(t, e, url, "ws1")
			const run = "run-watch-polling"
			checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", run, "main", "watch polling", "")
			if err != nil {
				t.Fatal(err)
			}
			diffs := subscribeTypes(t, bus, events.TypeRunDiff)
			if err = e.StartDiffWatch(t.Context(), "ws1", run); err != nil {
				t.Fatalf("StartDiffWatch without a kernel watcher: %v", err)
			}
			if err = os.WriteFile(filepath.Join(checkout, "polled.txt"), []byte("first poll\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			awaitWatchPatch(t, e, diffs, run, "+first poll")
			if _, ok := e.LastFileChange(run); !ok {
				t.Error("a polled change was not recorded as file activity")
			}
			if err = os.WriteFile(filepath.Join(checkout, "polled.txt"), []byte("first poll\nsecond poll\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			awaitWatchPatch(t, e, diffs, run, "+second poll")
			e.StopDiffWatch(run)
		})
	}
}

// TestDiffWatchPollsForASubtreeItCannotWatch covers the kernel refusing one
// directory watch while the rest of the checkout is watched: edits confined
// to that subtree must still reach a snapshot.
func TestDiffWatchPollsForASubtreeItCannotWatch(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws1")
	const run = "run-watch-subtree"
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", run, "main", "watch subtree", "")
	if err != nil {
		t.Fatal(err)
	}
	// inotify cannot watch a directory the server cannot read. Root can read
	// everything, so there the subtree is simply watched.
	blind := filepath.Join(checkout, "blind")
	if err = os.Mkdir(blind, 0o000); err != nil {
		t.Fatal(err)
	}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	if err = e.StartDiffWatch(t.Context(), "ws1", run); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(blind, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(blind, "note.txt"), []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+first")
	if err = os.WriteFile(filepath.Join(blind, "note.txt"), []byte("first\nunwatched edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitWatchPatch(t, e, diffs, run, "+unwatched edit")
}
