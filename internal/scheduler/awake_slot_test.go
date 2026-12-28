package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A session keeps its awake session until its sandbox has stopped: while a
// pause freezes it, and after a pause that failed, no other start takes its
// place. The same holds for a sleep under way.
func TestASessionHoldsItsAwakeSessionUntilItsSandboxStops(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "first")
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	other := domain.StartAsk{Run: "run-other", Member: e.member.ID}

	var during error
	e.rt.mu.Lock()
	e.rt.pauseErr = errors.New("the runtime could not freeze it")
	e.rt.pauseHook = func() { _, during = e.sched.admitAwake(ctx, other) }
	e.rt.mu.Unlock()
	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("Pause with a runtime that cannot freeze = nil; want its error")
	}
	if !errors.Is(during, ErrAwakeLimit) {
		t.Fatalf("a start while the pause froze the sandbox = %v; want it to wait: the session is awake until it is frozen", during)
	}
	if _, err := e.sched.admitAwake(ctx, other); !errors.Is(err, ErrAwakeLimit) || !slices.Equal(e.awakeRuns(), []domain.RunID{run.ID}) {
		t.Fatalf("a start after the pause failed = %v, awake %v; want it to wait behind %s", err, e.awakeRuns(), run.ID)
	}

	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.sleeping, entry.asleepSince = true, time.Now().UTC()
	e.sched.mu.Unlock()
	if got := e.awakeRuns(); !slices.Equal(got, []domain.RunID{run.ID}) {
		t.Fatalf("awake sessions while one falls asleep = %v; want %s until its sandbox stopped", got, run.ID)
	}
	e.sched.mu.Lock()
	entry.sleeping, entry.paused = false, true
	e.sched.mu.Unlock()
	if got := e.awakeRuns(); len(got) != 0 {
		t.Fatalf("awake sessions once it sleeps = %v; want none", got)
	}
	e.sched.mu.Lock()
	entry.asleepSince, entry.paused = time.Time{}, false
	e.sched.mu.Unlock()
}

// A launch that is admitted and fails before its session exists counts as
// no start: the start brakes and the turns of people and unattended starts
// are as they were. One whose session exists counts once.
func TestALaunchThatFailsBeforeItsSessionExistsCountsNoStart(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{StartBrakes: true})
	counted := func() (int, int) {
		e.sched.awake.mu.Lock()
		defer e.sched.awake.mu.Unlock()
		return len(e.sched.awake.starts), e.sched.awake.people
	}
	for range 12 {
		hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-fails", Member: e.member.ID})
		if err != nil {
			t.Fatalf("a person's launch = %v; want it admitted", err)
		}
		hold.release()
	}
	if starts, people := counted(); starts != 0 || people != 0 {
		t.Fatalf("after 12 launches that failed before their session existed: %d starts, %d people counted; want none", starts, people)
	}
	hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-helper", Member: e.member.ID, Unattended: true})
	if err != nil {
		t.Fatalf("an unattended launch after them = %v; want it admitted at once", err)
	}
	hold.name("run-helper")
	hold.release()
	if hold, err = e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-person", Member: e.member.ID}); err != nil {
		t.Fatal(err)
	}
	hold.name("run-person")
	hold.release()
	if starts, people := counted(); starts != 2 || people != 1 {
		t.Fatalf("after two launches whose sessions exist: %d starts, %d people counted; want 2 and 1", starts, people)
	}
}

// A resume that finds no awake session free keeps no place of its own in
// the order: its queue gives it one while it tries it again, so one that
// nothing tries holds up no later start.
func TestAResumeRefusedAnAwakeSessionKeepsNoPlace(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	works, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-works", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.admitAwake(ctx, domain.StartAsk{Run: "run-paused", Member: e.member.ID}); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("resume at the limit = %v; want it refused", err)
	}
	works.release()
	hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-younger", Member: e.member.ID})
	if err != nil {
		t.Fatalf("a later launch once a session is free = %v; want it admitted, not behind the refused resume", err)
	}
	hold.release()
}

// A wake from disk whose turn came and that memory then refused keeps the
// place it was asked for at, and the scheduler wakes the session when
// there is memory, with no second ask.
func TestAWakeFromDiskRefusedForMemoryAfterItsTurnWaitsOn(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return mr }, func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
	})
	ctx := t.Context()
	run := e.runOf(t, e.launchVM(t, mr, "say pong", 1<<30))
	e.sleepRun(t, run)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})

	mr.setAvailable(100 << 20)
	before := time.Now().UTC()
	if err := e.sched.WakeRun(ctx, run, e.member.ID); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("wake with 100 MiB available = %v; want the memory refusal", err)
	}
	e.sched.awake.mu.Lock()
	place, waits := e.sched.awake.waiting[run]
	e.sched.awake.mu.Unlock()
	if !waits || !place.wake || place.ask.AskedAt.Before(before) {
		t.Fatalf("place of the wake memory refused = %+v, %t; want it kept as a wake asked for at the refused ask", place, waits)
	}
	// Its next try is due, and memory is still short: it waits on.
	retry := func() {
		e.sched.awake.mu.Lock()
		if w, ok := e.sched.awake.waiting[run]; ok && !w.trying {
			w.tried = time.Time{}
			e.sched.awake.waiting[run] = w
		}
		e.sched.awake.mu.Unlock()
		e.sched.noteAwake("observed")
	}
	retry()
	waitFor(t, "the try with memory still short to end", func() bool {
		e.sched.awake.mu.Lock()
		defer e.sched.awake.mu.Unlock()
		w, ok := e.sched.awake.waiting[run]
		return ok && !w.trying && !w.tried.IsZero()
	})
	if !e.asleep(run) {
		t.Fatal("the session woke with 100 MiB available")
	}
	mr.setAvailable(24 << 30)
	waitFor(t, "the scheduler to wake the session once memory is free", func() bool {
		retry()
		return !e.asleep(run)
	})
}

// A VM a server restart left halted in memory still holds its memory, so
// its wake is refused no awake session, however many are awake.
func TestAWakeOfAVMARestartLeftInMemoryIsNotRefusedAnAwakeSession(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	ctx := t.Context()
	run := e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	e.sleepRun(t, run)
	if !hr.Halted(ctx, e.cid(t, run)) {
		t.Fatal("the sleeping VM is not halted in memory")
	}
	// As recovery adopts it: in memory, and not attached to.
	e.sched.mu.Lock()
	e.sched.runs[run].asleepHeld = false
	e.sched.mu.Unlock()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	other, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-other", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer other.release()
	if err = e.sched.WakeRun(ctx, run, e.member.ID); errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("wake of a VM halted in memory at 1 of 1 awake = %v; want it not refused an awake session", err)
	}
	if err != nil || e.asleep(run) {
		t.Fatalf("wake of a VM halted in memory = %v, asleep %t; want it awake", err, e.asleep(run))
	}
}

// A released session a person paused while its new sandbox waited takes no
// place in the order until its Resume: nothing builds it, so a later start
// of its member goes. It keeps the time it was asked for.
func TestAPausedSessionsReturnTakesNoPlace(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	ctx := t.Context()
	run := e.launchACP(t, "say pong")
	e.opened(t, run.ID)
	waitFor(t, "the release of the idle session", func() bool {
		return e.sched.Release(ctx, run.ID, e.member.ID) == nil
	})
	e.waitReleased(t, run.ID)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})
	mr.setAvailable(100 << 20)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("Resume with 100 MiB available started a sandbox; want the memory refusal")
	}
	e.sched.noteAwake("observed")
	later := domain.StartAsk{Run: "run-later", Member: e.member.ID}
	var refusal *AwakeRefusal
	if _, err := e.sched.admitLaunch(ctx, later); !errors.As(err, &refusal) || !refusal.Behind {
		t.Fatalf("a later launch while the return waits = %v; want it behind the return", err)
	}
	e.sched.awake.mu.Lock()
	delete(e.sched.awake.waiting, later.Run)
	e.sched.awake.mu.Unlock()

	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	admitted := func(s *Scheduler) {
		t.Helper()
		hold, err := s.admitLaunch(ctx, later)
		if err != nil {
			t.Fatalf("a later launch while the paused session's return waits = %v; want it admitted", err)
		}
		hold.release()
	}
	admitted(e.sched)
	e.sched = e.restartACP(t)
	admitted(e.sched)
	if !e.sched.returnWaits(run.ID) || !e.sched.Paused(run.ID) {
		t.Fatalf("after the restart: return waits %t, paused %t; want both kept", e.sched.returnWaits(run.ID), e.sched.Paused(run.ID))
	}
}

// A start that waits puts to sleep a session only an open connection keeps
// awake, and never one an operation keeps awake.
func TestAStartThatWaitsPutsASessionWithOnlyAConnectionToSleep(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Hour
		cfg.sleepAnyAgent = true
	})
	ctx := t.Context()
	lingering := e.launchACP(t, "lingers")
	waitItems(t, e.sched, lingering.ID, "the task's turn", turnEnded("end_turn", 1))
	e.waitIdle(t, lingering.ID)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	waits := func() {
		t.Helper()
		if _, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID}); !errors.Is(err, ErrAwakeLimit) {
			t.Fatalf("start at the limit = %v; want it to wait", err)
		}
	}

	operation, err := e.sched.HoldRunAwake(ctx, lingering.ID)
	if err != nil {
		t.Fatal(err)
	}
	waits()
	time.Sleep(100 * time.Millisecond)
	if e.sched.Sleep(lingering.ID).AsleepSince != nil {
		t.Fatal("a session with an operation in flight was put to sleep for a start that waits")
	}
	operation()

	connection, err := e.sched.HoldRunConnection(ctx, lingering.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer connection()
	waits()
	waitFor(t, "the session with only a connection open to sleep", func() bool {
		return e.sched.Sleep(lingering.ID).AsleepSince != nil
	})
}

// A session that stays awake after all, as one with a command in a
// terminal's foreground, leaves the next lingering session to yield.
func TestASessionThatStaysAwakeLeavesTheNextToYield(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Hour
		cfg.sleepAnyAgent = true
	})
	first := e.launchACP(t, "first")
	second := e.launchACP(t, "second")
	for _, run := range []domain.RunID{first.ID, second.ID} {
		waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})
	// The session probed first has a command in its foreground.
	var busy runtime.ID
	e.rt.mu.Lock()
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if !slices.Contains(argv, foregroundJobScript) {
			return 0, "", nil
		}
		if busy == "" {
			busy = id
		}
		if id == busy {
			return 0, "vim", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	asleep := func() (n int) {
		for _, run := range []domain.RunID{first.ID, second.ID} {
			if e.sched.Sleep(run).AsleepSince != nil {
				n++
			}
		}
		return n
	}
	waitFor(t, "the session with no command in its foreground to sleep", func() bool {
		if asleep() == 0 {
			e.sched.yieldAwake(1, false)
			time.Sleep(50 * time.Millisecond)
		}
		return asleep() > 0
	})
	e.rt.mu.Lock()
	kept := busy
	e.rt.mu.Unlock()
	for _, run := range []domain.RunID{first.ID, second.ID} {
		if e.cid(t, run) == kept && e.sched.Sleep(run).AsleepSince != nil {
			t.Fatalf("session %s, with a command in its foreground, was put to sleep", run)
		}
	}
	if asleep() != 1 {
		t.Fatalf("%d sessions sleep for one start that waits; want one", asleep())
	}
}

// With a CPU floor set, a new session whose own CPU limit is under it is
// refused before it is admitted or counted, with what to change, and does
// not wait. One at the floor starts, and with no floor none is refused.
// The session's limit is never raised.
func TestANewSessionWithACPULimitUnderTheFloorIsRefused(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 4, true }
	t.Cleanup(func() { hostCores = cores })
	e := newTestEnv(t, nil)
	ctx := t.Context()
	launch := func(cpus float64) (*domain.Run, error) {
		return e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "task", "fake", domain.LaunchTUI, domain.LaunchOptions{Limits: domain.RunLimits{CPUs: cpus}})
	}
	if _, err := launch(0.25); err != nil {
		t.Fatalf("a session limited to 0.25 cores with no floor = %v; want it started", err)
	}
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 0.5, StartBrakes: true})
	_, err := launch(0.25)
	const want = "this session's CPU limit of 0.25 cores is under the 0.5 cores this server keeps for each awake session (cpu_floor), so it cannot start; raise the session's CPU limit to 0.5 or more, or have a super admin lower cpu_floor in Settings → Server → Awake sessions"
	if err == nil || err.Error() != want || IsCapacityRefusal(err) {
		t.Fatalf("a session limited to 0.25 cores under a floor of 0.5 = %v; want %q, and no refusal for room", err, want)
	}
	e.sched.awake.mu.Lock()
	starts, waiting := len(e.sched.awake.starts), len(e.sched.awake.waiting)
	e.sched.awake.mu.Unlock()
	if starts != 0 || waiting != 0 {
		t.Fatalf("the refused launch counted %d starts and keeps %d places; want none", starts, waiting)
	}
	// A limit a container takes to the nanosecond is under the floor by
	// less than a thousandth of a core.
	if _, err = launch(0.4996); err == nil || !errors.Is(err, ErrInvalidTransition) || IsCapacityRefusal(err) {
		t.Fatalf("a session limited to 0.4996 cores under a floor of 0.5 = %v; want it refused for good", err)
	}
	e.sched.awake.mu.Lock()
	starts, waiting = len(e.sched.awake.starts), len(e.sched.awake.waiting)
	e.sched.awake.mu.Unlock()
	if starts != 0 || waiting != 0 {
		t.Fatalf("the launch refused at 0.4996 cores counted %d starts and keeps %d places; want none", starts, waiting)
	}
	run, err := launch(0.5)
	if err != nil {
		t.Fatalf("a session limited to 0.5 cores at a floor of 0.5 = %v; want it started", err)
	}
	if stored, getErr := e.db.GetRun(ctx, run.ID); getErr != nil || stored.Limits.CPUs != 0.5 {
		t.Fatalf("its stored CPU limit = %+v, %v; want 0.5 as asked", stored, getErr)
	}
}

// A launch that claimed a spare session counts as a start even when the
// claimed session then fails: the session is the member's and shows as
// theirs, unlike a launch that failed before any session existed.
func TestAClaimedSpareThatThenFailsCountsItsStart(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.setAwake(t, domain.AwakeSettings{StartBrakes: true})
	counted := func() (int, int) {
		e.sched.awake.mu.Lock()
		defer e.sched.awake.mu.Unlock()
		return len(e.sched.awake.starts), e.sched.awake.people
	}
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	if starts, people := counted(); starts != 1 || people != 1 {
		t.Fatalf("after the first launch: %d starts, %d people counted; want 1 and 1", starts, people)
	}
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if argv[0] == "git" {
			return 128, "", nil
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err == nil || !strings.Contains(err.Error(), "session "+string(spare)+" failed") {
		t.Fatalf("the launch = %v; want the claimed session's failure", err)
	}
	if starts, people := counted(); starts != 2 || people != 2 {
		t.Fatalf("after a claimed session that failed: %d starts, %d people counted; want 2 and 2, the claimed session counted", starts, people)
	}
}

// A session put to sleep whose sandbox did not stop still holds its awake
// session: its processes may run on, so no start takes its place until the
// sandbox is seen stopped.
func TestASessionWhoseSandboxDidNotStopKeepsItsAwakeSession(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Hour
		cfg.sleepAnyAgent = true
	})
	ctx := t.Context()
	e.holdExitSupervisor(t)
	lingering := e.launchACP(t, "lingers")
	waitItems(t, e.sched, lingering.ID, "the task's turn", turnEnded("end_turn", 1))
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	rt.fakeRuntime.mu.Lock()
	rt.stopErr = errors.New("fake runtime: the stop timed out")
	rt.fakeRuntime.mu.Unlock()
	// Finish the sleep before either check tries the lifecycle lock.
	candidate := sleepCandidate{e: e.entryOf(lingering.ID), enhanced: true}
	waitFor(t, "the lingering session to be put to sleep", func() bool {
		e.sched.yield(candidate, time.Now())
		return e.sched.Sleep(lingering.ID).AsleepSince != nil
	})
	if hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID}); !errors.Is(err, ErrAwakeLimit) {
		hold.release()
		t.Fatalf("a start while the sleeping session's sandbox still runs = %v; want it to wait", err)
	}
	e.sched.settleUnstopped(ctx)
	if hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID}); !errors.Is(err, ErrAwakeLimit) {
		hold.release()
		t.Fatalf("a start after a look at the sandbox that still runs = %v; want it to wait", err)
	}
	e.sched.mu.Lock()
	cid := e.sched.runs[lingering.ID].containerID
	e.sched.mu.Unlock()
	c, err := rt.get(cid)
	if err != nil {
		t.Fatal(err)
	}
	c.endProcess(137)
	e.sched.settleUnstopped(ctx)
	hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID})
	if err != nil {
		t.Fatalf("a start once the sandbox is seen exited = %v; want it admitted", err)
	}
	hold.release()
}

// A VM woken from the memory a restart left it in holds its awake session
// through its next sleep too, until its CPUs have stopped: a start that
// comes while it is being halted waits, and waits on when the halt fails.
func TestAVMWokenFromMemoryHoldsItsAwakeSessionThroughItsNextHalt(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	ctx := t.Context()
	run := e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	e.sched.runs[run].asleepHeld = false
	e.sched.mu.Unlock()
	if err := e.sched.WakeRun(ctx, run, e.member.ID); err != nil || e.asleep(run) {
		t.Fatalf("wake of a VM halted in memory = %v, asleep %t; want it awake", err, e.asleep(run))
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	waits := func(when string) {
		t.Helper()
		hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID})
		if !errors.Is(err, ErrAwakeLimit) {
			hold.release()
			t.Fatalf("a start %s = %v; want it to wait for the VM's awake session", when, err)
		}
	}
	halting, fail := make(chan struct{}), make(chan struct{})
	failHalt := sync.OnceFunc(func() { close(fail) })
	defer failHalt()
	var once sync.Once
	hr.beforeHalt = func() error {
		once.Do(func() { close(halting) })
		<-fail
		return errors.New("fake runtime: the halt failed")
	}
	sweeps := make(chan struct{})
	go func() {
		defer close(sweeps)
		for {
			select {
			case <-halting:
				return
			default:
				e.sched.sleepIdle(ctx)
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()
	select {
	case <-halting:
	case <-time.After(30 * time.Second):
		t.Fatal("the VM's next sleep never reached its halt")
	}
	waits("while the VM is being halted")
	failHalt()
	<-sweeps
	waitFor(t, "the failed sleep to settle", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return !e.sched.runs[run].sleeping
	})
	waits("after its halt failed")
}

// A VM a restart left in memory that stopped before its wake reached it
// starts from its disk as any sleeping session does: in its turn, with
// none started while every awake session is taken.
func TestAVMThatLeftMemoryBeforeItsWakeStartsFromItsDiskInItsTurn(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	ctx := t.Context()
	run := e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	e.sched.runs[run].asleepHeld = false
	e.sched.mu.Unlock()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	other, err := e.sched.admitLaunch(ctx, domain.StartAsk{Run: "run-other", Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer other.release()
	vm := e.container(t, run)
	var once sync.Once
	hr.onRestore = func(runtime.ID) { once.Do(func() { vm.endProcess(137) }) }
	if err = e.sched.WakeRun(ctx, run, e.member.ID); !errors.Is(err, ErrAwakeLimit) || containerState(vm) != "stopped" {
		t.Fatalf("wake of a VM that left memory at 1 of 1 awake = %v in a %s VM; want it to wait, with nothing started", err, containerState(vm))
	}
	other.release()
	if err = e.sched.WakeRun(ctx, run, e.member.ID); err != nil || e.asleep(run) || containerState(e.container(t, run)) != "running" {
		t.Fatalf("its wake with an awake session free = %v, asleep %t in a %s VM; want it started from its disk", err, e.asleep(run), containerState(e.container(t, run)))
	}
}

// A VM a restart left in memory holds its memory already: its wake takes
// none of a start's, and one short of memory keeps no place to wait in.
func TestAWakeOfAVMInMemoryNeedsNoMemoryOfAStart(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	ctx := t.Context()
	run := e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	e.sched.runs[run].asleepHeld = false
	e.sched.mu.Unlock()
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})
	hr.setAvailable(100 << 20)
	err := e.sched.WakeRun(ctx, run, e.member.ID)
	e.sched.awake.mu.Lock()
	waiting := len(e.sched.awake.waiting)
	e.sched.awake.mu.Unlock()
	if err != nil || e.asleep(run) || waiting != 0 {
		t.Fatalf("wake of a VM halted in memory with 100 MiB available = %v, asleep %t, %d waiting; want it awake and none waiting", err, e.asleep(run), waiting)
	}
}

func TestALocalWakeRetriesWhenAConnectedSessionGoesIdle(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 4, true }
	t.Cleanup(func() { hostCores = cores })
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return mr }, func(c *Config) {
		c.VMSleepAfter = time.Nanosecond
		c.Machines, c.WorkerSessions = &fakeMachines{}, &fakeWorkerSessions{machine: "workers:none"}
	})
	ctx := t.Context()
	launch := func() domain.RunID { return e.runOf(t, e.launchVM(t, mr, "say pong", 1<<30)) }
	waiting := launch()
	e.sleepRun(t, waiting)
	idle, busy := launch(), launch()
	operation, err := e.sched.HoldRunAwake(ctx, idle)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := e.sched.HoldRunConnection(ctx, idle)
	if err != nil {
		t.Fatal(err)
	}
	defer connection()
	working, err := e.sched.HoldRunAwake(ctx, busy)
	if err != nil {
		t.Fatal(err)
	}
	defer working()
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 1.5, HostCPUReserve: 1})
	if err := e.sched.WakeRun(ctx, waiting, e.member.ID); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("wake with both sessions busy: %v", err)
	}
	operation()
	g := &e.sched.awake
	g.mu.Lock()
	w, queued := g.waiting[waiting]
	w.tried = time.Now().Add(-2 * returnRetryGap)
	g.waiting[waiting] = w
	g.mu.Unlock()
	if !queued {
		t.Fatal("the refused wake was not queued")
	}
	e.sched.noteAwake("observed")
	waitFor(t, "the connected session to yield and the waiting session to wake", func() bool { return e.asleep(idle) && !e.asleep(waiting) })
	if e.asleep(busy) {
		t.Fatal("the working session slept")
	}
}

func TestAQueuedLocalLaunchCannotUseAJoinedMachinesRoom(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	e, _, host := newMachineEnv(t, domain.HostOn)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})
	local := domain.StartAsk{Member: e.member.ID, Run: "run-local", AskedAt: time.Now().Add(-time.Minute), LocalRefusal: true}
	if err := e.sched.StartWaits(ctx, "launches", local); err != nil {
		t.Fatal(err)
	}
	launch := func() error {
		_, err := e.launchLimited(t, domain.LaunchOptions{Machine: string(host.ID)})
		return err
	}
	if err := launch(); err != nil {
		t.Fatalf("joined launch before the queue retries: %v", err)
	}
	local.LocalRefusal = false
	if _, err := e.sched.StartOrder(ctx, "launches", []domain.StartAsk{local}); err != nil {
		t.Fatal(err)
	}
	var refusal *AwakeRefusal
	if err := launch(); !errors.As(err, &refusal) || !refusal.Behind {
		t.Fatalf("joined launch as the queue retries: %v, want the earlier launch first", err)
	}
}
