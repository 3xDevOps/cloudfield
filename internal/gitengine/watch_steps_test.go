package gitengine

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitview"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// unackedRelay is a server that never acknowledges a snapshot with a tree.
// While copying is set it copies the snapshot's objects every 200 ms, and
// acknowledges once copying has run that long.
type unackedRelay struct {
	snapshotRelay
	e       *Engine
	copying time.Duration
	sent    chan struct{}
	ended   chan error
}

func (r *unackedRelay) Snapshot(ctx context.Context, run domain.RunID, payload events.RunDiffPayload) error {
	if payload.Tree == "" {
		return nil
	}
	select {
	case r.sent <- struct{}{}:
	default:
	}
	for until := time.Now().Add(r.copying); time.Now().Before(until); {
		if err := r.e.PackObjects(ctx, run, []string{payload.Tree}, nil, io.Discard); err != nil {
			r.end(err)
			return err
		}
		select {
		case <-ctx.Done():
			r.end(ctx.Err())
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if r.copying > 0 {
		r.end(nil)
		return nil
	}
	<-ctx.Done()
	r.end(ctx.Err())
	return ctx.Err()
}

func (r *unackedRelay) end(err error) {
	select {
	case r.ended <- err:
	default:
	}
}

// unackedWatch starts a VM watch of a new checkout whose server is relay,
// with ackIdle as the engine's wait for an acknowledgement, and writes a
// file for it to snapshot.
func unackedWatch(t *testing.T, name string, ackIdle, copying time.Duration) (*Engine, domain.RunID, *unackedRelay) {
	t.Helper()
	run := domain.RunID("run-" + name)
	e, checkout := gitFilesCheckout(t, domain.WorkspaceID("ws-"+name), run)
	relay := &unackedRelay{e: e, copying: copying, sent: make(chan struct{}, 8), ended: make(chan error, 8)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod = 50 * time.Millisecond
	e.ackIdle = ackIdle
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	if err := e.WatchCheckout(t.Context(), domain.WorkspaceID("ws-"+name), run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-relay.sent:
	case <-time.After(30 * time.Second):
		t.Fatal("the watch sent no snapshot")
	}
	return e, run, relay
}

// A VM's watch gives up on a snapshot the server neither acknowledges nor
// copies, and lets go of the snapshot lock.
func TestAVMWatchGivesUpOnASilentServer(t *testing.T) {
	e, run, relay := unackedWatch(t, "silent", time.Second, 0)
	defer e.stopDiffWatch(run, false)
	select {
	case <-relay.ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the watch still waits for an acknowledgement 20 s into a 1 s wait")
	}
	lock := e.snapshotLock(run)
	for deadline := time.Now().Add(10 * time.Second); !lock.TryLock(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the snapshot lock is still held after the watch gave up")
		}
	}
	lock.Unlock()
}

// A server that keeps copying the snapshot's objects is waited for past
// the wait for an acknowledgement.
func TestAVMWatchWaitsForAServerThatKeepsCopying(t *testing.T) {
	e, run, relay := unackedWatch(t, "copying", time.Second, 3*time.Second)
	defer e.stopDiffWatch(run, false)
	select {
	case err := <-relay.ended:
		if err != nil {
			t.Fatalf("the watch gave up on a server copying its snapshot: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the snapshot never ended")
	}
}

// A stop that takes no last snapshot ends the one waiting for the server.
func TestANonFinalStopEndsTheSnapshotItWaitsFor(t *testing.T) {
	e, run, _ := unackedWatch(t, "stop", time.Hour, 0)
	stopped := make(chan struct{})
	go func() {
		e.stopDiffWatch(run, false)
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(20 * time.Second):
		t.Fatal("stopping the watch still waits 20 s for a snapshot the server never acknowledges")
	}
}

// A snapshot whose HEAD and base step is cut short publishes nothing, and
// retries with a history gap, rather than measure the change from the fork
// point.
func TestABaseStepCutShortPublishesNothing(t *testing.T) {
	run := domain.RunID("run-base-cut")
	e, checkout := gitFilesCheckout(t, "ws-base-cut", run)
	relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
	e.cfg.Relay = relay
	if _, err := snapshotOnce(t, e, run, checkout); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, checkout, "update-ref", "refs/remotes/origin/main", "HEAD")
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case " $* " in *" merge-base "*) [ -e %[1]s/slow ] && touch %[1]s/ran && exec /bin/sleep 60 ;; esac`, dir))
	writeGitFile(t, filepath.Join(dir, "slow"), "")
	e.snapshotStep = 2 * time.Second
	w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: t.Context()}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	w.snapshot()
	if _, err = os.Stat(filepath.Join(dir, "ran")); err != nil {
		t.Fatal("the base step never reached git merge-base")
	}
	select {
	case payload := <-relay.diffs:
		t.Fatalf("a snapshot whose base step was cut short published %+v", payload)
	default:
	}
	if !w.dirty || !w.historyGap {
		t.Fatalf("after the cut-short base step dirty = %t, history gap = %t; want both, to retry", w.dirty, w.historyGap)
	}
	if err = os.Remove(filepath.Join(dir, "slow")); err != nil {
		t.Fatal(err)
	}
	w.snapshot()
	select {
	case payload := <-relay.diffs:
		if payload.Tree == "" || !payload.HistoryGap || payload.Base != meta.Base {
			t.Fatalf("the retry published %+v, want a tree with a history gap measured from %s", payload, meta.Base)
		}
	default:
		t.Fatal("the retry published nothing")
	}
}

// A watch outside a VM whose HEAD and base step is cut short publishes no
// tree and says the diff is not current, so the dashboard stops showing the
// last one as current.
func TestABaseStepCutShortMarksANonVMDiffNotCurrent(t *testing.T) {
	run := domain.RunID("run-base-cut-local")
	e, checkout := gitFilesCheckout(t, "ws-base-cut-local", run)
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e.cfg.Bus = bus
	e.mu.Lock()
	e.registry[run] = runInfo{workspace: "ws-base-cut-local", branch: "main"}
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
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case " $* " in *" merge-base "*) touch %[1]s/ran && exec /bin/sleep 60 ;; esac`, dir))
	e.snapshotStep = 2 * time.Second
	w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: t.Context()}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	w.snapshot()
	if _, err = os.Stat(filepath.Join(dir, "ran")); err != nil {
		t.Fatal("the base step never reached git merge-base")
	}
	select {
	case ev := <-sub.Events():
		payload := ev.Payload.(events.RunDiffPayload)
		if payload.Tree != "" || payload.NotCurrent == nil || !strings.Contains(payload.NotCurrent.Error, "read HEAD and base") {
			t.Fatalf("published %+v, want no tree and not_current naming the base step", payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a snapshot whose base step was cut short published no not_current")
	}
	if !w.dirty || !w.historyGap {
		t.Fatalf("after the cut-short base step dirty = %t, history gap = %t; want both, to retry", w.dirty, w.historyGap)
	}
}

// The server's checks of a VM's snapshot around the copy of its objects
// each end with their step.
func TestTheServerChecksAVMSnapshotInSteps(t *testing.T) {
	check := func(t *testing.T, r *baseReceive, payload events.RunDiffPayload, want string) {
		t.Helper()
		r.e.snapshotStep = time.Second
		done := make(chan error, 1)
		go func() {
			_, err := r.e.checkVMSnapshot(r.e.steps(context.Background()), baseRun, r.meta, r.store(t), payload, "")
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("checkVMSnapshot = %v, want an error with %q", err, want)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("checkVMSnapshot still runs 20 s into 1 s steps")
		}
	}
	t.Run("the wait for repository maintenance", func(t *testing.T) {
		r := newBaseReceive(t)
		release, err := r.e.fenceRepo(t.Context(), r.repo)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
		check(t, r, events.RunDiffPayload{Tree: tree, Head: gitOutput(t, r.checkout, "rev-parse", "HEAD")}, "wait for the maintenance")
	})
	t.Run("the base check", func(t *testing.T) {
		r := newBaseReceive(t)
		dir := t.TempDir()
		useGitWrapper(t, r.e, filepath.Join(dir, "git"), `case " $* " in *" merge-base "*) exec /bin/sleep 60 ;; esac`)
		head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
		tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
		check(t, r, events.RunDiffPayload{Tree: tree, Head: head, Base: head}, "not between its fork point and HEAD")
	})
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

// A polling watch, which sees no HEAD event, reports a new HEAD under its
// own step while the snapshot fails or waits for the server.
func TestAPollingWatchReportsHeadBesideASlowSnapshot(t *testing.T) {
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
				dir := t.TempDir()
				useGitWrapper(t, e, filepath.Join(dir, "git"), `case " $* " in *" merge-base "*) exec /bin/sleep 60 ;; esac`)
			}
			e.snapshotStep = 2 * time.Second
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

// expiringContext reports its deadline passed once the file expire exists.
// Its Done never closes, so no git it started is killed.
type expiringContext struct {
	context.Context
	expire string
}

func (c expiringContext) Err() error {
	if _, err := os.Stat(c.expire); err == nil {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

// A watch outside a VM whose stats step ends while it counts the lines of
// untracked files says the diff is not current rather than publish the
// files it counted as current, and the retry publishes them all.
func TestAStatsStepCutShortMarksANonVMDiffNotCurrent(t *testing.T) {
	run := domain.RunID("run-stats-cut")
	e, checkout := gitFilesCheckout(t, "ws-stats-cut", run)
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e.cfg.Bus = bus
	e.mu.Lock()
	e.registry[run] = runInfo{workspace: "ws-stats-cut", branch: "main"}
	e.mu.Unlock()
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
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
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case " $* " in *" ls-files --others --exclude-standard -z "*) [ -e %[1]s/arm ] && /bin/rm %[1]s/arm && {
	if [ "$1" = %[2]s ]; then %[3]q "$@"; else %[4]q "$@"; fi
	rc=$?
	: > %[1]s/expire
	exit $rc
} ;; esac`, dir, gitview.Command, self, real))
	e.snapshotStep = 0
	w := &diffWatch{e: e, run: run, checkout: checkout, base: meta.Base, baseBranch: "main", ctx: expiringContext{Context: t.Context(), expire: filepath.Join(dir, "expire")}}
	writeGitFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	writeGitFile(t, filepath.Join(dir, "arm"), "")
	w.snapshot()
	if _, err = os.Stat(filepath.Join(dir, "expire")); err != nil {
		t.Fatalf("the stats step never listed the untracked files: %v", err)
	}
	next := func() events.RunDiffPayload {
		t.Helper()
		select {
		case ev := <-sub.Events():
			return ev.Payload.(events.RunDiffPayload)
		case <-time.After(5 * time.Second):
			t.Fatal("the snapshot published nothing")
			return events.RunDiffPayload{}
		}
	}
	if payload := next(); payload.Tree != "" || payload.NotCurrent == nil || !strings.Contains(payload.NotCurrent.Error, context.DeadlineExceeded.Error()) {
		t.Fatalf("published %+v, want no tree and not_current naming the deadline", payload)
	}
	if !w.dirty {
		t.Fatal("after the cut-short stats step the watch is not dirty; want it to retry")
	}
	w.ctx = t.Context()
	w.snapshot()
	payload := next()
	if payload.Tree == "" || payload.NotCurrent != nil || !slices.ContainsFunc(payload.Files, func(f events.FileDiffStat) bool { return f.Path == "new.txt" }) {
		t.Fatalf("the retry published %+v, want a tree whose files hold new.txt", payload)
	}
}

// askingGuest answers Counted by calling call, then asking once whether the
// workspace repository holds blob.
type askingGuest struct {
	packingGuest
	blob string
	call func()
}

func (g askingGuest) Counted(stream grpc.BidiStreamingServer[guestpb.CountedIn, guestpb.CountedOut]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	g.call()
	if err := stream.Send(&guestpb.CountedOut{Kind: &guestpb.CountedOut_Query{Query: &guestpb.HeldQuery{Ids: []string{g.blob}, Start: true}}}); err != nil {
		return err
	}
	_, err := stream.Recv()
	return err
}

// The server's answer to a VM's question about what it holds ends with its
// step when it waits for repository maintenance.
func TestAHeldAnswerEndsWithItsStep(t *testing.T) {
	var r *baseReceive
	r = newBaseReceiveServing(t, func(checkout string) guestpb.GitServer {
		return askingGuest{packingGuest: packingGuest{checkout: checkout}, blob: gitOutput(t, checkout, "rev-parse", "HEAD:notes.txt"), call: func() {
			release, err := r.e.fenceRepo(context.Background(), r.repo)
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(release)
		}}
	})
	r.e.snapshotStep = time.Second
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	done := make(chan error, 1)
	go func() {
		_, err := r.e.checkVMSnapshot(r.e.steps(context.Background()), baseRun, r.meta, r.store(t), events.RunDiffPayload{Tree: tree, Head: head}, "")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "wait for the maintenance") {
			t.Fatalf("checkVMSnapshot = %v, want the held answer's wait for the maintenance to end", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a held answer still waits for the maintenance 20 s into 1 s steps")
	}
}
