package scheduler

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/profile"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// stubUpdates records how often the poll loop gave it a turn.
type stubUpdates struct{ ticks chan struct{} }

func (s *stubUpdates) Tick(context.Context) {
	select {
	case s.ticks <- struct{}{}:
	default:
	}
}

func (*stubUpdates) Waiting(context.Context) bool { return false }

// A working run holds a scheduled update back: restarting is safe for the
// run itself, but the terminals attached to it are not worth dropping
// while somebody is working. That remains true while an alive agent is
// stalled at needs-attention; it can resume and its terminal is still live.
func TestBusyCountsAWorkingRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if got := e.sched.Busy(t.Context()); !got.Idle() {
		t.Fatalf("busy on an empty scheduler = %+v, want idle", got)
	}
	run, c := e.launchFake(t, "keep the server busy")
	got := e.sched.Busy(t.Context())
	if got.Idle() || got.Runs != 1 {
		t.Fatalf("busy with a live session = %+v, want 1 working run", got)
	}

	if _, err := e.db.UpdateRunStatus(t.Context(), run.ID, domain.RunNeedsAttention, "stalled: no output", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if got = e.sched.Busy(t.Context()); got.Idle() || got.Runs != 1 {
		t.Fatalf("busy with a live stalled run = %+v, want 1 working run", got)
	}

	c.exitNow(0)
	completed := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if completed.FinishedAt == nil {
		t.Fatal("completed session must have FinishedAt")
	}
	if got = e.sched.Busy(t.Context()); !got.Idle() {
		t.Fatalf("busy with a completed session = %+v, want idle", got)
	}
}

// A paused run is a frozen container: nothing is working inside it and it
// survives a restart like any other, so it is reported but does not hold
// an update back. Pause is a flag, not a status, so the run is still
// `running` in the store and this is the only thing that separates them.
func TestBusyDoesNotCountAPausedRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, c := e.launchFake(t, "pause me")
	defer c.exitNow(0)

	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if stored.Status != domain.RunRunning {
		t.Fatalf("paused session status = %q, want it to still be running", stored.Status)
	}
	got := e.sched.Busy(t.Context())
	if !got.Idle() {
		t.Fatalf("busy with only a paused session = %+v, want idle", got)
	}
	if got.Paused != 1 || got.Runs != 0 {
		t.Fatalf("busy = %+v, want the session counted as paused, not working", got)
	}

	// Resuming puts it back to work and the update waits again.
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got = e.sched.Busy(t.Context()); got.Idle() || got.Runs != 1 {
		t.Fatalf("busy after resume = %+v, want 1 working run", got)
	}
}

// A session with no sandbox has nothing a restart would cut short. One whose
// sandbox is being built does: the build.
func TestARecordWithNoSandboxDoesNotHoldAnUpdateBack(t *testing.T) {
	t.Parallel()
	e, rt, run := noSandboxEnv(t)
	if got := e.sched.Busy(t.Context()); !got.Idle() || got.Paused != 1 || got.Runs != 0 {
		t.Fatalf("busy with only a session that has no sandbox = %+v; want idle, the session counted with the paused ones", got)
	}
	reached, release := rt.holdStart()
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(t.Context(), run.ID, e.member.ID) }()
	<-reached
	if got := e.sched.Busy(t.Context()); got.Idle() || got.Starting == 0 {
		t.Fatalf("busy while the session's sandbox is built = %+v; want the update to wait for the start", got)
	}
	release()
	if err := <-resumed; err != nil {
		t.Fatalf("Resume: %v", err)
	}
}

// An interactive shell has no container to reattach to after a restart, so
// it holds an update back the way a working run does. The counter's next
// producer is the member terminal (Step 2); workspace shells are gone.
func TestBusyCountsAnOpenInteractiveShell(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	release := e.sched.holdShell()
	got := e.sched.Busy(t.Context())
	if got.Idle() || got.Shells != 1 {
		t.Fatalf("busy with an open shell = %+v, want 1 shell", got)
	}
	release()
	if got = e.sched.Busy(t.Context()); !got.Idle() {
		t.Fatalf("busy after the shell closed = %+v, want idle", got)
	}
}

// The poll loop is what drives a scheduled update, so it must give the
// service a turn every interval.
func TestPollLoopTicksTheUpdateService(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.PollInterval = 10 * time.Millisecond })
	svc := &stubUpdates{ticks: make(chan struct{}, 4)}
	e.sched.UseUpdates(svc)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = e.sched.Start(ctx) }()

	select {
	case <-svc.ticks:
	case <-time.After(waitTimeout):
		t.Fatal("the poll loop never gave the update service a turn")
	}
}

// Without an attached service the poll loop simply has nothing to tell.
func TestPollLoopWithoutTheUpdateService(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.tickUpdates(t.Context())
}

// A session that has not finished launching is counted as starting until it
// runs: a restart fails it, which is all an update applied whatever is
// running waits for.
func TestBusyCountsAStartingRunUntilItRuns(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "still launching",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	for _, status := range []domain.RunStatus{domain.RunQueued, domain.RunProvisioning} {
		if status != domain.RunQueued {
			if _, err := e.db.UpdateRunStatus(ctx, r.ID, status, "", "", nil, nil); err != nil {
				t.Fatalf("UpdateRunStatus: %v", err)
			}
		}
		if got := e.sched.Busy(ctx); got.Runs != 1 || got.Starting != 1 {
			t.Fatalf("busy with a %s session = %+v, want 1 run that is starting", status, got)
		}
	}
	if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if got := e.sched.Busy(ctx); got.Runs != 1 || got.Starting != 0 {
		t.Fatalf("busy with a running session = %+v, want 1 run and none starting", got)
	}
}

// A launch is starting from its admission, before its session exists, until
// its claim is released once the agent has started.
func TestBusyCountsAnAdmittedLaunchWithNoSessionYet(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	launch, wake := &memoryClaim{op: opLaunch}, &memoryClaim{op: opWake}
	e.sched.capacityGate <- struct{}{}
	e.sched.memoryClaims = append(e.sched.memoryClaims, launch, wake)
	<-e.sched.capacityGate
	if got := e.sched.Busy(t.Context()); got.Runs != 0 || got.Starting != 2 {
		t.Fatalf("busy with an admitted launch and wake = %+v, want no run and 2 starting", got)
	}
	e.sched.capacityGate <- struct{}{}
	e.sched.memoryClaims = nil
	<-e.sched.capacityGate
	if got := e.sched.Busy(t.Context()); got.Starting != 0 {
		t.Fatalf("busy once the launch has started = %+v, want none starting", got)
	}
}

// A launch that may claim the member's spare captures its base before it
// reserves room, and holds its admission from its start all the same, so an
// update cannot close admission under a launch that has no session yet.
func TestLaunchHoldsItsAdmissionWhileItsBaseIsCaptured(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	e.waitSpare(t)
	waitFor(t, "the first launch to stop starting", func() bool { return e.sched.Busy(t.Context()).Starting == 0 })

	entered, release := make(chan struct{}), make(chan struct{})
	// The spare made after the claim captures a base too.
	var once sync.Once
	e.sched.UseBaseCapture(baseCaptureFunc(func(ctx context.Context, ws domain.WorkspaceID, cached string) (mirror.CaptureResult, error) {
		once.Do(func() { close(entered) })
		<-release
		return e.base.Capture(ctx, ws, cached)
	}))
	done := make(chan error, 1)
	go func() {
		_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
		done <- err
	}()
	<-entered
	if got := e.sched.Busy(t.Context()); got.Starting < 1 {
		t.Fatalf("busy while the base is captured = %+v, want the launch starting", got)
	}
	if busy, reopen := e.closeStarts(t, false); busy.Starting < 1 || reopen != nil {
		t.Fatalf("CloseStarts = %+v, reopen set %v; want the launch reported and nothing closed", busy, reopen != nil)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Launch: %v", err)
	}
	// The launch's open starts a spare in place of the one it claimed, which
	// holds an admission until it is ready.
	e.waitSpare(t)
	if busy, reopen := e.closeStarts(t, false); busy.Starting != 0 || reopen == nil {
		t.Fatalf("CloseStarts after the launch = %+v, reopen set %v; want it closed", busy, reopen != nil)
	}
}

// A launch that already holds its admission when an update force-closes
// starts is not refused; the next launch is, until starts reopen.
func TestForcedCloseKeepsTheAdmissionAHeldLaunchHas(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	e.waitSpare(t)
	waitFor(t, "the first launch to stop starting", func() bool { return e.sched.Busy(t.Context()).Starting == 0 })
	// The spare no longer fits, so the launch reserves room after it.
	if _, err := e.cfg.Profiles.(*profile.Service).Put(t.Context(), string(e.member.ID), "claude", []profile.File{{Path: "settings.json", Mode: 0o600, Content: []byte("{}")}}); err != nil {
		t.Fatal(err)
	}

	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.sched.UseBaseCapture(baseCaptureFunc(func(ctx context.Context, ws domain.WorkspaceID, cached string) (mirror.CaptureResult, error) {
		once.Do(func() { close(entered) })
		<-release
		return e.base.Capture(ctx, ws, cached)
	}))
	done := make(chan error, 1)
	go func() {
		_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
		done <- err
	}()
	<-entered
	busy, reopen := e.closeStarts(t, true)
	if busy.Starting < 1 || reopen == nil {
		t.Fatalf("CloseStarts(force) = %+v, reopen set %v; want the launch reported and starts closed", busy, reopen != nil)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("a launch that held its admission when starts closed = %v, want it to succeed", err)
	}
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong once more", "claude", domain.LaunchACP, domain.LaunchOptions{})
	requireUpdating(t, "a new launch after starts closed", err)
	reopen()
	if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong once more", "claude", domain.LaunchACP, domain.LaunchOptions{}); err != nil {
		t.Fatalf("a launch after starts reopened = %v", err)
	}
}

func (e *testEnv) closeStarts(t *testing.T, force bool) (domain.ServerBusy, func()) {
	t.Helper()
	busy, reopen := e.sched.CloseStarts(t.Context(), force)
	if reopen != nil {
		t.Cleanup(reopen)
	}
	return busy, reopen
}

func requireUpdating(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrServerUpdating) || !IsCapacityRefusal(err) {
		t.Fatalf("%s = %v, want ErrServerUpdating and a capacity refusal", what, err)
	}
}

// A scheduled update closes nothing while a start holds its admission.
func TestCloseStartsWithoutForceLeavesAdmissionOpenWhileAStartIsAdmitted(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	release, err := e.sched.admitStart(t.Context())
	if err != nil {
		t.Fatalf("admitStart: %v", err)
	}
	busy, reopen := e.closeStarts(t, false)
	if busy.Starting < 1 || reopen != nil {
		t.Fatalf("CloseStarts = %+v, reopen set %v; want a start reported and nothing closed", busy, reopen != nil)
	}
	again, err := e.sched.admitStart(t.Context())
	if err != nil {
		t.Fatalf("admitStart after a refused close: %v", err)
	}
	again()
	release()
}

// Once nothing is starting the update closes admission for every kind of
// start; a refusal for it is no capacity event, and reopening admits again.
func TestCloseStartsRefusesEveryStartUntilReopened(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	ctx := t.Context()
	busy, reopen := e.closeStarts(t, false)
	if reopen == nil || busy.Starting != 0 {
		t.Fatalf("CloseStarts on an idle server = %+v, reopen set %v; want it closed", busy, reopen != nil)
	}
	starts := map[string]func() (func(), error){
		"reserveCapacity": func() (func(), error) { return e.sched.reserveCapacity(ctx) },
		"reserveWake":     func() (func(), error) { return e.sched.reserveWake(ctx, "run-reserved", "cid", false) },
		"reserveBoot":     func() (func(), error) { return e.sched.reserveBoot(ctx, "run-reserved", "cid") },
		"admitStart":      func() (func(), error) { return e.sched.admitStart(ctx) },
	}
	for name, start := range starts {
		_, err := start()
		requireUpdating(t, name+" while closed", err)
	}
	// A launch or reopen that held its admission before the close keeps it.
	for name, start := range map[string]func() (func(), error){
		"reserveLaunch":           func() (func(), error) { return e.sched.reserveLaunch(ctx, "run-reserved", false, nil) },
		"an admitted reserveWake": func() (func(), error) { return e.sched.reserveWake(ctx, "run-reserved", "cid", true) },
	} {
		release, err := start()
		if err != nil {
			t.Fatalf("%s while closed: %v", name, err)
		}
		release()
	}

	e.sched.countRefusal(ctx, &memoryClaim{op: opLaunch}, ErrCapacityUnknown)
	e.counted(t, domain.CapacityRefusal, opLaunch, "unknown")
	counts, err := e.db.CapacityCounts(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 1 {
		t.Fatalf("counted events = %+v, want only the later unknown refusal and none for the closed server", counts)
	}

	reopen()
	for name, start := range starts {
		release, err := start()
		if err != nil {
			t.Fatalf("%s after reopen: %v", name, err)
		}
		release()
	}
}

// An update a member applies now closes admission whatever is starting, and
// the start under way still counts for the wait on it.
func TestCloseStartsWithForceClosesWhileAStartIsAdmitted(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	release, err := e.sched.admitStart(t.Context())
	if err != nil {
		t.Fatalf("admitStart: %v", err)
	}
	busy, reopen := e.closeStarts(t, true)
	if reopen == nil || busy.Starting < 1 {
		t.Fatalf("forced CloseStarts = %+v, reopen set %v; want it closed and the start reported", busy, reopen != nil)
	}
	_, err = e.sched.admitStart(t.Context())
	requireUpdating(t, "admitStart while closed", err)
	if got := e.sched.Busy(t.Context()); got.Starting != 1 {
		t.Fatalf("busy while closed with a start admitted = %+v, want it still starting", got)
	}
	release()
	if got := e.sched.Busy(t.Context()); got.Starting != 0 {
		t.Fatalf("busy once the start is released = %+v, want none starting", got)
	}
}

// A woken VM's claim that only waits for its memory to load back is no
// start the restart could cut.
func TestBusyDoesNotCountAReleasedClaim(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.capacityGate <- struct{}{}
	e.sched.memoryClaims = append(e.sched.memoryClaims, &memoryClaim{op: opWake, released: true})
	<-e.sched.capacityGate
	if got := e.sched.Busy(t.Context()); got.Starting != 0 {
		t.Fatalf("busy with a released wake claim = %+v, want none starting", got)
	}
}

// waitingUpdates is an update service whose pending update waits only for
// nothing to be starting while waiting is set.
type waitingUpdates struct{ waiting atomic.Bool }

func (*waitingUpdates) Tick(context.Context) {}

func (u *waitingUpdates) Waiting(context.Context) bool { return u.waiting.Load() }

// The boot of a stopped VM to save an ending session's work is a start, so
// the drain starts no end while an update waits for nothing to be starting,
// and goes on once none waits.
func TestTheDrainStartsNoEndWhileAnUpdateWaits(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	var short atomic.Bool
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.Now = clock
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.hostMemory = func() (uint64, uint64, error) {
			if short.Load() {
				return 32 << 30, 1 << 20, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	updates := &waitingUpdates{}
	updates.waiting.Store(true)
	e.sched.UseUpdates(updates)
	var runs []domain.RunID
	for _, task := range []string{"say pong", "say ping"} {
		run := e.launchACP(t, task)
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		e.sleepRun(t, run.ID)
		runs = append(runs, run.ID)
	}
	short.Store(true)
	for _, run := range runs {
		if err := e.end(t, run, "close"); err != nil {
			t.Fatalf("close: %v", err)
		}
		waitFor(t, "the end to wait for memory", func() bool { return e.sched.Sandbox(run).Step == protocol.SandboxStepWaitForMemory })
	}
	short.Store(false)
	advance(cleanupRetryBase)
	reached, hold := e.holdCommits()
	release := sync.OnceFunc(hold)
	t.Cleanup(release)
	ending := func() domain.RunID {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		for _, run := range runs {
			if entry := e.sched.runs[run]; entry != nil && entry.endDone != nil {
				return run
			}
		}
		return ""
	}

	e.sched.drainOne(t.Context())
	if run := ending(); run != "" || vr.boots.Load() != 0 {
		t.Fatalf("the drain started the end of %q, %d boots, while an update waits; want none", run, vr.boots.Load())
	}
	updates.waiting.Store(false)
	e.sched.drainOne(t.Context())
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the end the drain started never reached its commit")
	}
	first := ending()
	if got := e.sched.Busy(t.Context()); first == "" || got.Starting != 1 {
		t.Fatalf("busy while the drain's end %q boots to save the work = %+v, want 1 starting", first, got)
	}
	updates.waiting.Store(true)
	release()
	e.waitEnded(t, first)
	e.sched.drainOne(t.Context())
	if run := ending(); run != "" || vr.boots.Load() != 1 {
		t.Fatalf("after the first end the drain started the end of %q, %d boots, while an update waits; want none", run, vr.boots.Load())
	}
	if got := e.sched.Busy(t.Context()); got.Starting != 0 {
		t.Fatalf("busy once the drain's end is done = %+v, want none starting", got)
	}
	updates.waiting.Store(false)
	e.sched.drainOne(t.Context())
	second := runs[0]
	if second == first {
		second = runs[1]
	}
	e.waitEnded(t, second)
	if vr.boots.Load() != 2 {
		t.Fatalf("%d boots; want one for each end", vr.boots.Load())
	}
}

// pendingUpdates is an update service with one pending update under the
// rule available: it applies at the first poll where nothing is starting.
type pendingUpdates struct {
	busy    func(context.Context) domain.ServerBusy
	pending atomic.Bool
	applied atomic.Int32
}

func (u *pendingUpdates) Waiting(ctx context.Context) bool {
	return u.pending.Load() && u.busy(ctx).Starting == 0
}

func (u *pendingUpdates) Tick(ctx context.Context) {
	if u.Waiting(ctx) {
		u.pending.Store(false)
		u.applied.Add(1)
	}
}

// With a backlog of kept sandboxes, an update that becomes pending while
// one end runs applies at the first poll after that end, before the drain
// starts the next.
func TestAnUpdateAppliesBetweenTwoEndsOfABacklog(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	var short atomic.Bool
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.Now = clock
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.hostMemory = func() (uint64, uint64, error) {
			if short.Load() {
				return 32 << 30, 1 << 20, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	updates := &pendingUpdates{busy: e.sched.Busy}
	e.sched.UseUpdates(updates)
	var runs []domain.RunID
	for _, task := range []string{"say pong", "say ping", "say pang"} {
		run := e.launchACP(t, task)
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		e.sleepRun(t, run.ID)
		runs = append(runs, run.ID)
	}
	short.Store(true)
	for _, run := range runs {
		if err := e.end(t, run, "close"); err != nil {
			t.Fatalf("close: %v", err)
		}
		waitFor(t, "the end to wait for memory", func() bool { return e.sched.Sandbox(run).Step == protocol.SandboxStepWaitForMemory })
	}
	short.Store(false)
	advance(cleanupRetryBase)
	reached, hold := e.holdCommits()
	release := sync.OnceFunc(hold)
	t.Cleanup(release)
	ending := func() (n int, first domain.RunID) {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		for _, run := range runs {
			if entry := e.sched.runs[run]; entry != nil && entry.endDone != nil {
				n, first = n+1, run
			}
		}
		return n, first
	}
	poll := func() {
		e.sched.drainOne(t.Context())
		e.sched.tickUpdates(t.Context())
	}

	poll()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the end the drain started never reached its commit")
	}
	_, first := ending()
	updates.pending.Store(true)
	poll()
	if n, _ := ending(); updates.applied.Load() != 0 || n != 1 || vr.boots.Load() != 1 {
		t.Fatalf("%d updates applied, %d ends running, %d boots while the first end saves its work; want the update held by that one end", updates.applied.Load(), n, vr.boots.Load())
	}
	release()
	e.waitEnded(t, first)
	poll()
	if n, _ := ending(); updates.applied.Load() != 1 || n != 0 || vr.boots.Load() != 1 {
		t.Fatalf("%d updates applied, %d ends running, %d boots at the first poll after the first end; want the update applied with two ends still waiting", updates.applied.Load(), n, vr.boots.Load())
	}
	if got := e.sched.Busy(t.Context()); got.Starting != 0 {
		t.Fatalf("busy after the update applied = %+v, want none starting", got)
	}
}

// A launch or a relaunch that arrives once starts are closed is refused and
// leaves no session behind.
func TestLaunchAndRelaunchAreRefusedWhileStartsAreClosed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	closed, _ := e.launchFake(t, "retain")
	if err := e.sched.CloseRun(ctx, closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, closed.ID, domain.RunMerged)

	_, reopen := e.closeStarts(t, false)
	if reopen == nil {
		t.Fatal("CloseStarts left admission open on an idle server")
	}
	_, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "refused", "fake", domain.LaunchTUI)
	requireUpdating(t, "Launch while closed", err)
	_, err = e.sched.Relaunch(ctx, closed.ID, e.member.ID)
	requireUpdating(t, "Relaunch while closed", err)
	if active, listErr := e.db.ListActiveRuns(ctx); listErr != nil || len(active) != 0 {
		t.Fatalf("active sessions after the refusals = %v, %v; want none", active, listErr)
	}

	reopen()
	reopened, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID)
	if err != nil || reopened.Status != domain.RunNeedsAttention {
		t.Fatalf("Relaunch after reopen = %+v, %v; want it open", reopened, err)
	}
}

func TestJoinedLaunchKeepsAdmissionThroughBaseCapture(t *testing.T) {
	t.Parallel()
	e, _, host := newMachineEnv(t, domain.HostOn)
	e.sched.UseBaseCapture(baseCaptureFunc(func(ctx context.Context, ws domain.WorkspaceID, cached string) (mirror.CaptureResult, error) {
		busy, reopen := e.sched.CloseStarts(ctx, false)
		if reopen != nil {
			reopen()
		}
		if busy.Starting < 1 || reopen != nil {
			t.Errorf("during base capture: starting %d, closed %t", busy.Starting, reopen != nil)
		}
		return e.base.Capture(ctx, ws, cached)
	}))
	run, err := e.launchLimited(t, domain.LaunchOptions{Machine: string(host.ID)})
	if err != nil || run.ChosenMachine != host.ID {
		t.Fatalf("launch = %+v, %v", run, err)
	}
	if busy, reopen := e.closeStarts(t, false); busy.Starting != 0 || reopen == nil {
		t.Fatalf("after launch: starting %d, closed %t", busy.Starting, reopen != nil)
	}
}

func TestJoinedLaunchKeepsAdmissionUntilAgentOpens(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{}
	e, rt := newACPEnv(t, func(c *Config) {
		c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{}
		c.RunCPULimit, c.RunMemoryBytes = 1, 2<<30
	})
	h := joinMachine(t, e, domain.HostOn)
	machines.answer = string(h.ID)
	run, open := e.launchOpening(t, rt, "task")
	defer open(nil)
	if run.ChosenMachine != h.ID || run.Status != domain.RunRunning {
		t.Fatalf("launch = %+v", run)
	}
	if busy, reopen := e.closeStarts(t, false); busy.Starting < 1 || reopen != nil {
		t.Fatalf("during agent start: starting %d, closed %t", busy.Starting, reopen != nil)
	}
}
