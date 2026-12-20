package scheduler

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// holdsOn gives a scheduler built without them the operator's holds.
func holdsOn(e *testEnv) {
	e.sched.cfg.Holds = e.db
	recovered(e.sched)
}

// asAdmin is an admin's resume of run, let through its detector's hold,
// and the admin whose release ends that hold.
func asAdmin(ctx context.Context, e *testEnv, run domain.RunID) (context.Context, HoldActor) {
	hold, _ := e.sched.OperatorHold(run)
	return WithAdminResume(ctx, hold), HoldActor{Member: e.member.ID, Via: "cli", Hold: hold}
}

// heldWithACutPause holds a session and leaves its record as a server that
// stopped inside the hold's pause left it, with that server closed.
func heldWithACutPause(t *testing.T) (*testEnv, *domain.Run, *fakeContainer) {
	t.Helper()
	e := newHoldEnv(t)
	run, c := e.launchFake(t, "task")
	record := e.sched.sidecarPath(run.ID)
	var cut []byte
	e.rt.mu.Lock()
	e.rt.pauseErr = errors.New("the server stopped")
	e.rt.pauseHook = func() { cut, _ = os.ReadFile(record) }
	e.rt.mu.Unlock()
	if err := e.sched.HoldForOperator(t.Context(), run.ID, store.HoldProvider, "report 13"); !errors.Is(err, ErrHoldNotFrozen) {
		t.Fatalf("hold whose freeze failed: %v", err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if len(cut) == 0 {
		t.Fatal("the pause never reached the runtime")
	}
	if err := os.WriteFile(record, cut, 0o600); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.pauseErr, e.rt.pauseHook = nil, nil
	e.rt.mu.Unlock()
	return e, run, c
}

func TestAHoldIsFrozenAgainAfterARestartCutItsPause(t *testing.T) {
	t.Parallel()
	e, run, c := heldWithACutPause(t)
	ctx := t.Context()
	next := e.newScheduler(t, e.rt, newFakePTY())
	if err := next.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	recovered(next)
	next.enforceOperatorHolds(ctx)
	if c.currentState() != "paused" || !next.Paused(run.ID) {
		t.Fatalf("after the restart the held session's sandbox is %q, paused %v", c.currentState(), next.Paused(run.ID))
	}
}

func TestARestartDoesNotRunASandboxToConfirmItsPause(t *testing.T) {
	t.Parallel()
	e, run, c := heldWithACutPause(t)
	ctx := t.Context()
	var resumes atomic.Int32
	e.rt.resumeHook = func() { resumes.Add(1) }
	e.rt.mu.Lock()
	e.rt.pauseErr = errors.New("the runtime does not answer")
	e.rt.mu.Unlock()
	next := e.newScheduler(t, e.rt, newFakePTY())
	if err := next.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	recovered(next)
	next.enforceOperatorHolds(ctx)
	if resumes.Load() != 0 {
		t.Fatalf("the restart resumed the held sandbox %d times", resumes.Load())
	}
	if err := next.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 13"); !errors.Is(err, ErrHoldNotFrozen) {
		t.Fatalf("hold of a session whose freeze is not proved: %v", err)
	}

	e.rt.mu.Lock()
	e.rt.pauseErr = nil
	e.rt.mu.Unlock()
	next.enforceOperatorHolds(ctx)
	if c.currentState() != "paused" || !next.Paused(run.ID) || resumes.Load() != 0 {
		t.Fatalf("after the sweep: %q, paused %v, %d resumes", c.currentState(), next.Paused(run.ID), resumes.Load())
	}
	if err := next.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 13"); err != nil {
		t.Fatalf("hold of the frozen session: %v", err)
	}
}

// createdGate runs created once a session's row is written.
type createdGate struct {
	storetest.Unscoped
	created func(domain.RunID)
}

func (g createdGate) CreateRun(ctx context.Context, run *domain.Run) error {
	if err := g.Unscoped.CreateRun(ctx, run); err != nil {
		return err
	}
	g.created(run.ID)
	return nil
}

func TestAHoldAnsweredAsDoneOnALaunchingSessionFrozeIt(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	answered := make(chan error, 1)
	e.sched.cfg.Store = createdGate{Unscoped: e.sched.cfg.Store.(storetest.Unscoped), created: func(run domain.RunID) {
		go func() { answered <- e.sched.HoldForOperator(ctx, run, store.HoldProvider, "report 14") }()
		// The hold reads the session while its launch has only written the row.
		time.Sleep(300 * time.Millisecond)
	}}
	run, c := e.launchFake(t, "task")
	switch err := <-answered; {
	case err == nil:
		if c.currentState() != "paused" {
			t.Fatalf("the hold was answered as done with the sandbox %q", c.currentState())
		}
	case errors.Is(err, ErrHoldNotFrozen):
		e.sched.enforceOperatorHolds(ctx)
		if c.currentState() != "paused" || !e.sched.Paused(run.ID) {
			t.Fatalf("after the sweep: %q, paused %v", c.currentState(), e.sched.Paused(run.ID))
		}
	default:
		t.Fatalf("hold of a launching session: %v", err)
	}
}

func TestAHeldHaltedVMIsNotRunAgainToSaveIt(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	holdsOn(e)
	ctx := t.Context()
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if err := e.sched.HoldForOperator(ctx, run, store.HoldProvider, "report 15"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err := e.sched.unloadIdle(ctx, e.entryOf(run)); !errors.Is(err, errStayAwake) || hr.unhalts.Load() != 0 || !hr.Halted(ctx, cid) {
		t.Fatalf("the save of a held VM: %v, %d unhalts, halted %v", err, hr.unhalts.Load(), hr.Halted(ctx, cid))
	}
}

// A hold set after the sweep chose a halted VM also keeps it from the stop
// that takes the place of a save past the disk limit. The stop comes once
// the hold is released.
func TestIdleVMDiskAllowanceAcrossAnOperatorHold(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	var hr *haltRuntime
	var stops atomic.Int32
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		mr.stopHook = func() { stops.Add(1) }
		hr = &haltRuntime{memoryRuntime: mr}
		return hr
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
		cfg.RunDiskBytes, cfg.SessionDisks = 10*gib, sizes.read
	})
	holdsOn(e)
	ctx := t.Context()
	cid := e.launchVM(t, mr, "say pong", 2<<30)
	run := e.runOf(t, cid)
	sizes.set(run, 9*gib)
	e.sched.guardVMDisks(ctx)
	e.sleepRun(t, run)
	entry := e.entryOf(run)
	if !hr.Halted(ctx, cid) || !e.sched.saveOverLimit(entry, 2<<30) {
		t.Fatalf("before the hold: halted %v, save past the limit %v; want both", hr.Halted(ctx, cid), e.sched.saveOverLimit(entry, 2<<30))
	}
	if err := e.sched.HoldForOperator(ctx, run, store.HoldProvider, "report 19"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err := e.sched.unloadIdle(ctx, entry); !errors.Is(err, errStayAwake) || stops.Load() != 0 || hr.unhalts.Load() != 0 || mr.saveCount() != 0 || !hr.Halted(ctx, cid) {
		t.Fatalf("the unload of a held VM: %v, %d stops, %d unhalts, %d saves, halted %v; want it left halted",
			err, stops.Load(), hr.unhalts.Load(), mr.saveCount(), hr.Halted(ctx, cid))
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if !hr.Halted(ctx, cid) {
		t.Fatal("the release ran the halted VM again")
	}
	if err := e.sched.unloadIdle(ctx, entry); err != nil {
		t.Fatalf("the unload after the release: %v", err)
	}
	if state := containerState(e.container(t, run)); stops.Load() != 1 || state != "stopped" || mr.saveCount() != 0 || e.sched.Sleep(run).Saved {
		t.Fatalf("after the release: %d stops, the VM %s, %d saves, asleep %+v; want it stopped, not saved",
			stops.Load(), state, mr.saveCount(), e.sched.Sleep(run))
	}
}

func TestAHeldSessionsSandboxIsNotReleased(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	holdsOn(e)
	ctx := t.Context()
	run := e.idleSession(t)
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 16"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	err := e.sched.releaseOpen(ctx, run.ID, e.member.ID, nil)
	if !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "the operator") {
		t.Fatalf("release of a held session's sandbox: %v", err)
	}
	if got := e.sched.Sandbox(run.ID).State; got == protocol.SandboxReleasing || got == protocol.SandboxNone {
		t.Fatalf("sandbox of a held session = %q", got)
	}
}

func TestEndingAHeldHaltedVMDoesNotRunIt(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.VMUnloadAfter = time.Hour
		cfg.Runtime = &haltingVMs{checkoutVMs: cfg.Runtime.(*checkoutVMs)}
	})
	holdsOn(e)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	if err := e.sched.HoldForOperator(t.Context(), run.ID, store.HoldProvider, "report 17"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatalf("close: %v", err)
	}
	e.waitEnded(t, run.ID)
	if vr.boots.Load() != 0 {
		t.Fatalf("the end of a held session booted its VM %d times", vr.boots.Load())
	}
}

func TestAnAdminsResumeEndsOnlyTheHoldItWasAllowedFor(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldDetector, "review A"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	allowed, admin := asAdmin(ctx, e, run.ID)
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldDetector, "review B"); err != nil {
		t.Fatalf("the later hold: %v", err)
	}
	var refusal *HeldError
	if err := e.sched.Resume(allowed, run.ID, e.member.ID); !errors.As(err, &refusal) || c.currentState() != "paused" {
		t.Fatalf("a resume allowed for the earlier hold: %v, sandbox %q", err, c.currentState())
	}
	_ = e.sched.ReleaseOperatorHold(ctx, run.ID, admin, "")
	if h, held := e.sched.OperatorHold(run.ID); !held || h.Reason != "review B" {
		t.Fatalf("the later hold after the earlier one's release: %+v, held %v", h, held)
	}
}

func TestAnAdminsResumeDoesNotPassTheSameHoldSetAgain(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	at := time.Now().UTC()
	e.sched.cfg.Now = func() time.Time { return at }
	run, c := e.launchFake(t, "task")
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldDetector, "review"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	allowed, admin := asAdmin(ctx, e, run.ID)
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldDetector, "review"); err != nil {
		t.Fatalf("the same hold again: %v", err)
	}
	var refusal *HeldError
	if err := e.sched.Resume(allowed, run.ID, e.member.ID); !errors.As(err, &refusal) || c.currentState() != "paused" {
		t.Fatalf("a resume allowed for the earlier hold: %v, sandbox %q", err, c.currentState())
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run.ID, admin, ""); !errors.As(err, &refusal) {
		t.Fatalf("a release for the earlier hold: %v", err)
	}
	if _, held := e.sched.OperatorHold(run.ID); !held {
		t.Fatal("the later hold was ended for the earlier one")
	}
}

func TestAHoldDuringAMembersPauseLeavesThePauseTheirs(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.pauseHook = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	e.rt.mu.Unlock()
	paused, held := make(chan error, 1), make(chan error, 1)
	go func() { paused <- e.sched.Pause(ctx, run.ID, e.member.ID) }()
	<-entered
	go func() { held <- e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 18") }()
	for range 40 {
		if _, ok := e.sched.OperatorHold(run.ID); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	if err := errors.Join(<-paused, <-held); err != nil {
		t.Fatalf("the pause and the hold: %v", err)
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run.ID, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if c.currentState() != "paused" || !e.sched.Paused(run.ID) {
		t.Fatalf("the release lifted the member's pause: %q, paused %v", c.currentState(), e.sched.Paused(run.ID))
	}
}

func TestAnAdminsWakeOfAHeldSleepingSessionShowsItResumed(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
	}, withHolds)
	recovered(e.sched)
	ctx := t.Context()
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run)
	if err := e.sched.HoldForOperator(ctx, run, store.HoldDetector, "review 19"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	sub := e.subscribe(t)
	allowed, admin := asAdmin(ctx, e, run)
	if err := e.sched.WakeRun(allowed, run, e.member.ID); err != nil {
		t.Fatalf("an admin's wake: %v", err)
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run, admin, ""); err != nil {
		t.Fatalf("an admin's release: %v", err)
	}
	waitTimelineEvent(t, sub, run, events.TimelineResume)
	if e.sched.Paused(run) || e.sched.Sleep(run).AsleepSince != nil {
		t.Fatalf("after the admin's resume: paused %v, asleep %v", e.sched.Paused(run), e.sched.Sleep(run).AsleepSince != nil)
	}
}

func TestAnEndedHeldSessionShowsTheOperatorsReason(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ended := createStatusRun(t, e, domain.RunMerged)
	if err := e.sched.HoldForOperator(t.Context(), ended.ID, store.HoldProvider, "report 20"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if got := e.sched.Warning(ended.ID, ""); got != "Paused by the operator: report 20" {
		t.Fatalf("warning of an ended held session = %q", got)
	}
}

// holdsRead runs after once the stored holds are read.
type holdsRead struct {
	store.HoldStore
	after func()
}

func (h holdsRead) RunHolds(ctx context.Context) ([]store.RunHold, error) {
	holds, err := h.HoldStore.RunHolds(ctx)
	h.after()
	return holds, err
}

func TestASweepDoesNotBringBackADeletedSessionsHold(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	ended := createStatusRun(t, e, domain.RunMerged)
	if err := e.sched.HoldForOperator(ctx, ended.ID, store.HoldProvider, "report 21"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	var once sync.Once
	e.sched.cfg.Holds = holdsRead{HoldStore: e.db, after: func() {
		once.Do(func() {
			if err := e.sched.DeleteRun(ctx, ended.ID, e.member.ID); err != nil {
				t.Errorf("DeleteRun: %v", err)
			}
		})
	}}
	e.sched.enforceOperatorHolds(ctx)
	if h, held := e.sched.OperatorHold(ended.ID); held {
		t.Fatalf("the sweep brought back a deleted session's hold: %+v", h)
	}
}

func TestAHoldThatFindsAMembersPauseStillUnderWayLeavesItTheirs(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	run, c := e.launchFake(t, "task")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.pauseHook = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	e.rt.mu.Unlock()
	paused := make(chan error, 1)
	go func() { paused <- e.sched.Pause(ctx, run.ID, e.member.ID) }()
	<-entered
	// A second pause that gives up leaves the first one under way.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := e.sched.Pause(gone, run.ID, e.member.ID); err == nil {
		t.Fatal("a pause whose caller had gone was answered as done")
	}
	// The hold gives up its wait for the pause, and is recorded.
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 22"); !errors.Is(err, ErrHoldNotFrozen) {
		t.Fatalf("hold during a pause that does not end: %v", err)
	}
	close(release)
	if err := <-paused; err != nil {
		t.Fatalf("the member's pause: %v", err)
	}
	if err := e.sched.HoldForOperator(ctx, run.ID, store.HoldProvider, "report 22"); err != nil {
		t.Fatalf("the hold again: %v", err)
	}
	if stored, err := e.db.RunHolds(ctx); err != nil || len(stored) != 1 || stored[0].Froze {
		t.Fatalf("stored hold: %+v, %v; want the pause its member's", stored, err)
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run.ID, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if c.currentState() != "paused" || !e.sched.Paused(run.ID) {
		t.Fatalf("the release lifted the member's pause: %q, paused %v", c.currentState(), e.sched.Paused(run.ID))
	}
}

func TestAFreezeTheRuntimeDoesNotAnswerHoldsUpNoOtherHold(t *testing.T) {
	t.Parallel()
	e := newHoldEnv(t)
	ctx := t.Context()
	stuck, sc := e.launchFake(t, "stuck")
	other, oc := e.launchFake(t, "other")
	// Held while it started, so it still runs.
	starting := func(intent *startIntent) {
		e.sched.mu.Lock()
		e.sched.runs[stuck.ID].starting = intent
		e.sched.mu.Unlock()
	}
	starting(&startIntent{})
	if err := e.sched.HoldForOperator(ctx, stuck.ID, store.HoldProvider, "report 23"); !errors.Is(err, ErrHoldNotFrozen) {
		t.Fatalf("hold of a starting session: %v", err)
	}
	starting(nil)
	reached := make(chan struct{})
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.pauseBlock = func(ctx context.Context, id runtime.ID) error {
		if id != sc.id {
			return nil
		}
		once.Do(func() { close(reached) })
		<-ctx.Done()
		return ctx.Err()
	}
	e.rt.mu.Unlock()
	sweepCtx, stop := context.WithCancel(ctx)
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		e.sched.enforceOperatorHolds(sweepCtx)
	}()
	<-reached

	done := make(chan error, 1)
	go func() {
		done <- errors.Join(e.sched.HoldForOperator(ctx, other.ID, store.HoldProvider, "report 24"),
			e.sched.ReleaseOperatorHold(ctx, other.ID, HoldActor{}, "report withdrawn"))
	}()
	select {
	case err := <-done:
		if err != nil || oc.currentState() != "running" {
			t.Fatalf("a hold and release of another session: %v, sandbox %q", err, oc.currentState())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a freeze the runtime does not answer held up another session's hold")
	}
	stop()
	<-swept
	e.sched.mu.Lock()
	recorded := e.sched.runs[stuck.ID].paused
	e.sched.mu.Unlock()
	if sc.currentState() != "running" || recorded {
		t.Fatalf("the freeze that failed left the sandbox %q, recorded paused %v", sc.currentState(), recorded)
	}
}
