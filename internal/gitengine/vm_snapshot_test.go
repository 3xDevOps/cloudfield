package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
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

// waitForAdd waits until a git add -A held by slowAdd's wrapper in dir has
// started.
func waitForAdd(t *testing.T, dir string) {
	t.Helper()
	waitFor(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "adding"))
		return err == nil
	})
}

// A session-end flush that arrives during a long snapshot in a VM stops it
// when the flush's context ends, and frees the snapshot lock for the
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
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		e.FinishWatch(ctx, run)
	}()
	waitForAdd(t, dir)
	cancel()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("FinishWatch did not return within 10 s of its context ending, while git add was held for 60 s")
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

// A watch in a VM stopped without a last snapshot, as for a spare
// session's switch, ends the snapshot it is running.
func TestForgettingAVMCheckoutEndsItsRunningSnapshot(t *testing.T) {
	run := domain.RunID("run-forget")
	e, checkout := gitFilesCheckout(t, "ws-forget", run)
	e.cfg.Relay = &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
	e.cfg.QuietPeriod = 50 * time.Millisecond
	dir := slowAdd(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	if err := e.WatchCheckout(t.Context(), "ws-forget", run); err != nil {
		t.Fatal(err)
	}
	waitForAdd(t, dir)
	forgot := make(chan error, 1)
	go func() { forgot <- e.ForgetCheckoutHistory(t.Context(), run) }()
	select {
	case err := <-forgot:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ForgetCheckoutHistory did not return within 10 s while the running snapshot's git add was held for 60 s")
	}
}

func TestRetrySnapshotWithStaleLocks(t *testing.T) {
	const run = "run-retry"
	e, checkout := gitFilesCheckout(t, "ws-retry", run)
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.lock", "HEAD.lock", "packed-refs.lock", snapshotPublishedRef + ".lock", snapshotInflightParentRef + ".lock", "refs/cloudfield/base.lock", "refs/cloudfield/latest.lock"} {
		writeTestFile(t, filepath.Join(store, name))
	}
	publish := func(string, string, []events.DiffLeftOut) error { return nil }
	tree, err := e.writeWatchSnapshot(t.Context(), run, checkout, "", "", publish)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(store, snapshotHistoryRoot+tree+".lock"))
	if _, err = e.writeWatchSnapshot(t.Context(), run, checkout, "", "", publish); err != nil {
		t.Fatal(err)
	}
}

func TestRetryRefusedSnapshotClearsStaleUnpinLocks(t *testing.T) {
	const run = "run-refused"
	e, checkout := gitFilesCheckout(t, "ws-refused", run)
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(checkout, "new"))
	interrupted := errors.New("interrupted")
	var pinned string
	_, err = e.writeWatchSnapshot(t.Context(), run, checkout, "", "", func(tree, _ string, _ []events.DiffLeftOut) error {
		pinned = tree
		return interrupted
	})
	if !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	latest := "refs/cloudfield/latest"
	history := snapshotHistoryRoot + pinned
	for _, ref := range []string{latest, history} {
		writeTestFile(t, filepath.Join(store, ref+".lock"))
	}
	_, err = e.recordWatchSnapshot(t.Context(), 0, run, "", "", func() (string, bool, error) {
		t.Fatal("restaged a pinned interval")
		return "", false, nil
	}, func(string, string) error { return ErrSnapshotStorageLimit })
	if !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatal(err)
	}
	if refs := gitOutput(t, store, "for-each-ref", "refs/cloudfield/inflight/", history); refs != "" {
		t.Fatalf("refused tree still pinned after %v: %s", err, refs)
	}
	if gitOutput(t, store, "rev-parse", latest) != gitOutput(t, store, "rev-parse", "refs/cloudfield/base") {
		t.Fatal("latest did not return to the base")
	}
}

func TestRetryInterruptedSHA256Init(t *testing.T) {
	e := newUnitEngine(t)
	checkout, err := e.checkoutPath("run-sha")
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, t.TempDir(), "init", "-q", "--object-format=sha256", checkout)
	store := checkout + snapshotStoreSuffix
	gitOutput(t, t.TempDir(), "init", "-q", "--bare", store)
	writeTestFile(t, filepath.Join(store, "initializing"))
	if err = e.ensureScratchGitDir(t.Context(), store, checkout); err != nil {
		t.Fatal(err)
	}
	if got := gitOutput(t, store, "rev-parse", "--show-object-format"); got != "sha256" {
		t.Fatalf("got %s", got)
	}
}

// A snapshot's record gives up its wait for the snapshot lock when its
// context ends, so FinishWatch keeps its deadline while a commit holds it.
func TestARecordGivesUpOnAHeldSnapshotLock(t *testing.T) {
	run := domain.RunID("run-record-locked")
	e, _ := gitFilesCheckout(t, "ws-record-locked", run)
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
	defer close(released)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	recorded := make(chan error, 1)
	go func() {
		_, err := e.recordWatchSnapshot(ctx, 0, run, "", "",
			func() (string, bool, error) { return "", false, errors.New("staged while another held the lock") },
			func(string, string) error { return nil })
		recorded <- err
	}()
	select {
	case err := <-recorded:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a record with a 1 s context while the lock was held returned %v, want its deadline", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a record with a 1 s context still waited for the held snapshot lock after 10 s")
	}
}

// branchRelay holds each HEAD report until its context ends and says when
// one is held.
type branchRelay struct {
	snapshotRelay
	held chan struct{}
}

func (r *branchRelay) BranchMoved(ctx context.Context, _ domain.RunID, _ string) error {
	select {
	case r.held <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

// A session-end flush keeps its deadline while the watch's timer waits for
// the server to acknowledge a HEAD. A watch in a VM reports its HEAD at its
// first timer check, before any snapshot.
func TestAFlushEndsWhileATimerHeadReportIsHeld(t *testing.T) {
	run := domain.RunID("run-finish-head")
	e, _ := gitFilesCheckout(t, "ws-finish-head", run)
	relay := &branchRelay{snapshotRelay: snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}, held: make(chan struct{}, 1)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod, e.cfg.MinInterval, e.cfg.MaxInterval = 50*time.Millisecond, time.Hour, time.Hour
	if err := e.StartDiffWatch(t.Context(), "ws-finish-head", run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-relay.held:
	case <-time.After(30 * time.Second):
		t.Fatal("the watch's timer reported no HEAD")
	}
	const deadline = 3 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		e.FinishWatch(ctx, run)
	}()
	select {
	case <-finished:
	case <-time.After(deadline + 10*time.Second):
		t.Fatalf("FinishWatch did not return within 10 s of its %v deadline while the timer's HEAD report was held", deadline)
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

type ratedRelay struct {
	snapshotRelay
	server        *vmWatch
	sent, refused atomic.Int32
}

func (r *ratedRelay) Snapshot(context.Context, domain.RunID, events.RunDiffPayload) error {
	r.sent.Add(1)
	if !r.server.allow(&r.server.tokens, &r.server.tokensAt) {
		r.refused.Add(1)
	}
	return nil
}

// A snapshot the server refuses for its rate leaves a history gap, and the
// commit it came with is then reported before its files.
func TestAVMWatchsCommitSnapshotsStayWithinTheServersRate(t *testing.T) {
	run := domain.RunID("run-vm-rate")
	e, checkout := gitFilesCheckout(t, "ws-vm-rate", run)
	e.cfg.QuietPeriod = 100 * time.Millisecond
	e.cfg.MinInterval = 2 * time.Second
	relay := &ratedRelay{server: &vmWatch{e: e, tokens: vmWatchBurst, tokensAt: time.Now()}}
	e.cfg.Relay = relay
	if err := e.WatchCheckout(t.Context(), "ws-vm-rate", run); err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		writeGitFile(t, filepath.Join(checkout, fmt.Sprintf("f%d.txt", i)), "f\n")
		for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "c"}} {
			if out, err := exec.Command("git", append([]string{"-C", checkout}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if n := relay.refused.Load(); n != 0 {
		t.Fatalf("the server's rate refused %d of the snapshots 8 commits half a second apart made", n)
	}
}

// The snapshots a message or publish asks a VM for keep within the server's
// rate too.
func TestAVMWatchsOnDemandSnapshotsStayWithinTheServersRate(t *testing.T) {
	run := domain.RunID("run-vm-now-rate")
	e, checkout := gitFilesCheckout(t, "ws-vm-now-rate", run)
	// Only the snapshots SnapshotNow asks for.
	e.cfg.QuietPeriod, e.cfg.MinInterval, e.cfg.MaxInterval = time.Minute, 2*time.Second, time.Minute
	relay := &ratedRelay{server: &vmWatch{e: e, tokens: vmWatchBurst, tokensAt: time.Now()}}
	e.cfg.Relay = relay
	if err := e.WatchCheckout(t.Context(), "ws-vm-now-rate", run); err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		written := time.Now()
		writeGitFile(t, filepath.Join(checkout, fmt.Sprintf("f%d.txt", i)), "f\n")
		waitFor(t, func() bool { changed, _ := e.LastFileChange(run); return !changed.Before(written) })
		e.SnapshotNow(t.Context(), run)
		time.Sleep(300 * time.Millisecond)
	}
	if sent, refused := relay.sent.Load(), relay.refused.Load(); refused != 0 || sent < 2 {
		t.Fatalf("the server's rate refused %d of the %d snapshots 8 messages 300 ms apart asked for", refused, sent)
	}
}

func TestVMRecordsHeadWhenFilesStayTheSame(t *testing.T) {
	r := newBaseReceive(t)
	w := r.watch(t)
	store := r.store(t)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	record := func() {
		t.Helper()
		_, data := r.reportedSnapshot(t)
		if err := w.record(data); err != nil {
			t.Fatal(err)
		}
		if got := gitOutput(t, store, "rev-parse", snapshotPublishedRef); got != tree {
			t.Fatalf("published tree = %s, want %s", got, tree)
		}
		if got, want := gitOutput(t, store, "rev-parse", snapshotPublishedHeadRef), gitOutput(t, r.checkout, "rev-parse", "HEAD"); got != want {
			t.Fatalf("published HEAD = %s, want %s", got, want)
		}
	}
	record()
	gitOutput(t, r.checkout, append(strings.Fields(testAuthor), "commit", "-q", "--allow-empty", "-m", "same files")...)
	record()
}

func TestRecoverTornSnapshotInterval(t *testing.T) {
	for _, ref := range []string{snapshotInflightParentRef, snapshotInflightTreeRef, snapshotInflightFreshRef} {
		t.Run(filepath.Base(ref), func(t *testing.T) {
			const run = "run-torn"
			e, checkout := gitFilesCheckout(t, "ws-torn", run)
			store, err := e.snapshotStorePath(run)
			if err != nil {
				t.Fatal(err)
			}
			if err = e.initSnapshotStore(t.Context(), run, checkout, store); err != nil {
				t.Fatal(err)
			}
			base := gitOutput(t, store, "rev-parse", "refs/cloudfield/base")
			gitOutput(t, store, "update-ref", ref, base)
			gitOutput(t, store, "update-ref", snapshotInflightUpstreamRef, base)
			gitOutput(t, store, "pack-refs", "--all")
			writeTestFile(t, filepath.Join(store, "packed-refs.new"))
			writeTestFile(t, filepath.Join(store, "packed-refs.lock"))
			writeTestFile(t, filepath.Join(store, ref+".lock"))
			tree := mktree(t, store, "")
			got, err := e.recordWatchSnapshot(t.Context(), 0, run, "", "", func() (string, bool, error) { return tree, true, nil }, nil)
			if err != nil || got != tree {
				t.Fatalf("record = %s, %v", got, err)
			}
			if refs := gitOutput(t, store, "for-each-ref", "refs/cloudfield/inflight/", snapshotUpstreamRef); refs != "" {
				t.Fatalf("stale interval metadata: %s", refs)
			}
		})
	}
}
