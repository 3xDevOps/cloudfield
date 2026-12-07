package gitengine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

type snapshotRelay struct {
	Relay
	diffs chan events.RunDiffPayload
}

func (r *snapshotRelay) Snapshot(_ context.Context, _ domain.RunID, payload events.RunDiffPayload) error {
	select {
	case r.diffs <- payload:
	default:
	}
	return nil
}

func (r *snapshotRelay) BranchMoved(context.Context, domain.RunID, string) error { return nil }

func (r *snapshotRelay) Missing(_ context.Context, _ domain.RunID, ids []string, _ bool) ([]string, error) {
	return ids, nil
}

// slowAdd makes e's git add -A create <dir>/adding, then sleep the seconds
// <dir>/add holds before it runs, or sleep for a minute instead with
// <dir>/hold present.
func slowAdd(t *testing.T, e *Engine) string {
	t.Helper()
	dir := t.TempDir()
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`d=%q
case " $* " in *" add -A "*)
	: > "$d/adding"
	[ -e "$d/hold" ] && exec /bin/sleep 60
	[ -e "$d/add" ] && /bin/sleep "$(/bin/cat "$d/add")" ;;
esac`, dir))
	return dir
}

// A snapshot in a VM is bounded by its own total, not by the server
// disk's snapshotTimeout, and sends no file stats: the server computes them
// from the tree.
func TestAVMSnapshotGetsItsOwnTotal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		total    time.Duration
		wantTree bool
	}{{"under", time.Second, false}, {"over", 20 * time.Second, true}} {
		t.Run(tc.name, func(t *testing.T) {
			run := domain.RunID("run-vm-total-" + tc.name)
			ws := domain.WorkspaceID("ws-vm-total-" + tc.name)
			e, checkout := gitFilesCheckout(t, ws, run)
			if e.vmSnapshot != vmSnapshotTimeout || e.vmSnapshot <= snapshotTimeout {
				t.Fatalf("a new engine's VM snapshot total = %v, want vmSnapshotTimeout, more than snapshotTimeout %v", e.vmSnapshot, snapshotTimeout)
			}
			relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
			e.cfg.Relay = relay
			e.cfg.QuietPeriod = 50 * time.Millisecond
			dir := slowAdd(t, e)
			writeGitFile(t, filepath.Join(dir, "add"), "3")
			e.vmSnapshot = tc.total
			writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
			if err := e.WatchCheckout(t.Context(), ws, run); err != nil {
				t.Fatal(err)
			}
			defer e.stopDiffWatch(run, false)
			select {
			case payload := <-relay.diffs:
				if (payload.Tree != "") != tc.wantTree || payload.Files != nil {
					t.Fatalf("with a %v total and a 3 s git add the VM's watch sent %+v, want a tree %v and no files", tc.total, payload, tc.wantTree)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the watch sent no snapshot")
			}
		})
	}
}

// A session-end flush that arrives during a long snapshot in a VM stops it
// when the flush's deadline ends, and frees the snapshot lock for the
// commit that follows.
func TestAFlushDuringALongVMSnapshotEndsInItsDeadline(t *testing.T) {
	run := domain.RunID("run-finish")
	e, checkout := gitFilesCheckout(t, "ws-finish", run)
	relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod, e.cfg.MinInterval, e.cfg.MaxInterval = time.Hour, time.Hour, time.Hour
	dir := slowAdd(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	if err := e.StartDiffWatch(t.Context(), "ws-finish", run); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	const deadline = 3 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	start := time.Now()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		e.FinishWatch(ctx, run)
	}()
	select {
	case <-finished:
	case <-time.After(deadline + 10*time.Second):
		t.Fatalf("FinishWatch did not return within 10 s of its %v deadline, while git add was held for 60 s", deadline)
	}
	if _, err := os.Stat(filepath.Join(dir, "adding")); err != nil {
		t.Fatalf("the last snapshot did not reach git add before FinishWatch returned after %v: %v", time.Since(start), err)
	}
	select {
	case payload := <-relay.diffs:
		if payload.Tree != "" {
			t.Fatalf("the stopped snapshot sent a tree: %+v", payload)
		}
	default:
	}
	lock := e.snapshotLock(run)
	if !lock.TryLock() {
		t.Fatal("the snapshot lock is still held after FinishWatch returned")
	}
	lock.Unlock()
}

// FinishWatch keeps its deadline while another holds the snapshot lock,
// as a commit does.
func TestFinishWatchEndsWhileTheSnapshotLockIsHeld(t *testing.T) {
	run := domain.RunID("run-finish-locked")
	e, checkout := gitFilesCheckout(t, "ws-finish-locked", run)
	e.cfg.QuietPeriod, e.cfg.MinInterval, e.cfg.MaxInterval = time.Hour, time.Hour, time.Hour
	if err := e.StartDiffWatch(t.Context(), "ws-finish-locked", run); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	lock := e.snapshotLock(run)
	lock.Lock()
	released := make(chan struct{})
	go func() {
		select {
		case <-released:
		case <-time.After(time.Minute):
		}
		lock.Unlock()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	e.FinishWatch(ctx, run)
	took := time.Since(start)
	close(released)
	if took > 20*time.Second {
		t.Fatalf("FinishWatch with a 1 s context took %s while the snapshot lock was held", took)
	}
}

// headRelay reports each HEAD the watch sends, and holds a snapshot with a
// tree until its context ends while hold is set.
type headRelay struct {
	snapshotRelay
	hold  bool
	heads chan string
}

func (r *headRelay) Snapshot(ctx context.Context, run domain.RunID, payload events.RunDiffPayload) error {
	if r.hold && payload.Tree != "" {
		<-ctx.Done()
		return ctx.Err()
	}
	return r.snapshotRelay.Snapshot(ctx, run, payload)
}

func (r *headRelay) BranchMoved(_ context.Context, _ domain.RunID, head string) error {
	r.heads <- head
	return nil
}

// A polling watch in a VM, which sees no HEAD event, reports a new HEAD
// under its own deadline while the snapshot fails or waits for the server.
func TestAPollingVMWatchReportsHeadBesideASlowSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold bool
	}{{"base-cut", false}, {"unacknowledged", true}} {
		t.Run(tc.name, func(t *testing.T) {
			run := domain.RunID("run-head-" + tc.name)
			e, checkout := gitFilesCheckout(t, domain.WorkspaceID("ws-head-"+tc.name), run)
			relay := &headRelay{snapshotRelay: snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}, hold: tc.hold, heads: make(chan string, 8)}
			e.cfg.Relay = relay
			gitFileTest(t, checkout, "update-ref", "refs/remotes/origin/main", "HEAD")
			meta, err := e.readRunMeta(run)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.hold {
				useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), `case " $* " in *" merge-base "*) exec /bin/sleep 60 ;; esac`)
			}
			e.vmSnapshot = 2 * time.Second
			writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
			gitFileTest(t, checkout, "add", "new.txt")
			gitFileTest(t, checkout, "-c", "user.name=T", "-c", "user.email=t@example.test", "commit", "-q", "-m", "new")
			head := gitOutput(t, checkout, "rev-parse", "HEAD")
			ctx, cancel := context.WithCancel(t.Context())
			w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: ctx, cancel: cancel, polling: true}
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.snapshot()
			}()
			defer func() {
				cancel()
				<-done
			}()
			select {
			case got := <-relay.heads:
				if got != head {
					t.Fatalf("the watch reported HEAD %s, want %s", got, head)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the watch reported no HEAD within 20 s")
			}
		})
	}
}
