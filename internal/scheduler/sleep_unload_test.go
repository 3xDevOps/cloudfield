package scheduler

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// With the default --vm-unload-after a session asleep in memory stays there
// whatever the time. Once less than three tenths of the host's memory are
// available the memory guard saves one asleep for asleepHold as it stands,
// with neither a note nor a count, and takes neither the spare nor the idle
// session that is awake.
func TestASessionAsleepInMemoryIsSavedOnlyOnceTheHostNeedsTheRoom(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t, func(cfg *Config) { cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, DefaultVMUnloadAfter })
	session, spare := spareAndSession(t, e, rt)
	run, spareRun := e.runOf(t, session), e.spare()
	e.sleepRun(t, run)
	e.sched.sleepIdle(t.Context())
	e.guard(t)
	if got := rt.did(); len(got) != 0 || !rt.Halted(t.Context(), session) {
		t.Fatalf("with 24 GiB available the sweep and the guard did %q to a session asleep in memory, which is halted %v", got, rt.Halted(t.Context(), session))
	}
	awake := e.launchVM(t, rt.memoryRuntime, "say pong", 2<<30)

	rt.setAvailable(3*testFloor - 1<<20)
	e.guard(t)
	if got := rt.did(); len(got) != 0 {
		t.Fatalf("with under three tenths of the host's memory available the guard did %q to a session that had just fallen asleep", got)
	}
	e.sched.mu.Lock()
	e.sched.runs[run].asleepSince = time.Now().UTC().Add(-asleepHold)
	e.sched.mu.Unlock()
	e.guard(t)
	if got, want := rt.did(), []string{"freeze " + string(session), "save " + string(session)}; !slices.Equal(got, want) {
		t.Fatalf("with under three tenths of the host's memory available the guard did %q to a session asleep for an hour, want %q", got, want)
	}
	if state := e.sched.Sleep(run); !state.Saved || state.InMemory || e.spare() != spareRun || rt.Halted(t.Context(), spare) == false || rt.isSaved(awake) {
		t.Fatalf("the session reads %+v, the spare is %q and the awake VM saved %v; want the session on disk and the others untouched", state, e.spare(), rt.isSaved(awake))
	}
	if at := e.sched.Held(run).MemorySavedAt; !at.IsZero() {
		t.Fatalf("a save that kept room free reads as one for want of memory at %v", at)
	}
	// The save gave 2 GiB back: room again, so nothing else goes.
	e.guard(t)
	if got := rt.did(); len(got) != 2 {
		t.Fatalf("with three tenths of the host's memory available again the guard did %q", got)
	}
	e.prompt(t, e.sched, run, "after the save")
	if rt.restores != 1 {
		t.Fatalf("the saved session woke by %d restores", rt.restores)
	}
	waitItems(t, e.sched, run, "a turn after the save", turnEnded("end_turn", 2))
	counts, err := e.db.CapacityCounts(t.Context(), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range counts {
		if c.Kind == domain.CapacitySave {
			t.Fatalf("a save that kept room free was counted as one for want of memory: %+v", c)
		}
	}
}

// On a host of under 20 GiB the floor is 2 GiB, and three tenths of its
// memory would be a line below the one spares are made at. The guard saves a
// session asleep for asleepHold from that line down instead.
func TestASmallHostSavesASessionAsleepInMemoryBelowTheLineSparesAreMadeAt(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, DefaultVMUnloadAfter)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	e.sched.runs[run].asleepSince = time.Now().UTC().Add(-asleepHold)
	e.sched.mu.Unlock()
	const total = 8 << 30
	line := 2*memoryFloor(total) + spareMemoryBytes
	hr.memMu.Lock()
	hr.total, hr.available = total, line
	hr.memMu.Unlock()
	e.guard(t)
	if hr.isSaved(cid) {
		t.Fatal("with room for a spare the guard saved a session asleep in memory")
	}
	hr.setAvailable(line - 1)
	e.guard(t)
	if state := e.sched.Sleep(run); !hr.isSaved(cid) || !state.Saved || state.InMemory {
		t.Fatalf("with %d of an 8 GiB host's memory available, three tenths of it and more, the session asleep for an hour reads %+v; want it on disk", line-1, state)
	}
}

// A session the guard saved while it worked wakes once its memory fits above
// twice the floor. While it does not, the guard saves the sessions asleep in
// memory for asleepHold to make that room, with more than three tenths of
// the host's memory available too.
func TestASessionSavedWhileItWorkedWakesOnTheMemoryOfOnesAsleepInMemory(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, DefaultVMUnloadAfter)
	working := e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 5<<30)
	workingRun := e.runOf(t, working)
	hr.setAvailable(testFloor - 1<<20)
	e.guard(t)
	if !hr.isSaved(working) || e.memorySaved(workingRun) != 5<<30 {
		t.Fatalf("the guard did not save the working VM, marked to wake: saved %v, mark %d", hr.isSaved(working), e.memorySaved(workingRun))
	}
	hr.setAvailable(24 << 30)
	idle := e.launchVM(t, hr.memoryRuntime, "say pong", 2<<30)
	idleRun := e.runOf(t, idle)
	e.sleepRun(t, idleRun)

	// 1 GiB short of the working VM's memory, and above three tenths.
	hr.setAvailable(2*testFloor + 4<<30)
	e.guard(t)
	if got := hr.isSaved(idle); got || !e.asleep(workingRun) {
		t.Fatalf("the guard saved a session that had just fallen asleep (%v), or woke the one with no room", got)
	}
	e.sched.mu.Lock()
	e.sched.runs[idleRun].asleepSince = time.Now().UTC().Add(-asleepHold)
	e.sched.mu.Unlock()
	e.guard(t)
	if state := e.sched.Sleep(idleRun); !hr.isSaved(idle) || !state.Saved || state.InMemory {
		t.Fatalf("with a saved session waiting for 1 GiB the session asleep for an hour reads %+v; want it on disk", state)
	}
	if at := e.sched.Held(idleRun).MemorySavedAt; !at.IsZero() {
		t.Fatalf("a save that made room for a wake reads as one for want of memory at %v", at)
	}
	e.guard(t)
	if e.asleep(workingRun) || e.memorySaved(workingRun) != 0 {
		t.Fatal("the guard did not wake the session it saved while it worked once the memory was back")
	}
	if hr.isSaved(working) || !hr.isSaved(idle) {
		t.Fatalf("the working VM is saved %v and the one asleep %v; want only the latter on disk", hr.isSaved(working), hr.isSaved(idle))
	}
}

// Before a host reboot an operator sets --vm-unload-after 0 and restarts the
// server, which then saves the sessions the server before it left asleep in
// memory.
func TestARestartWithNoUnloadDelaySavesTheSessionsAsleepInMemory(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, DefaultVMUnloadAfter)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	e.cfg.VMUnloadAfter = 0
	s2 := e.restartACP(t)
	waitFor(t, "the session asleep in memory saved", func() bool {
		s2.sleepIdle(t.Context())
		state := s2.Sleep(run)
		return hr.isSaved(cid) && state.Saved && !state.InMemory
	})
}

// A burst of launches on a host whose memory is held by sessions asleep in
// memory is admitted whole, the later ones on more saves than the first
// made, and saves only those asleep longest: never an idle session that is
// awake, nor a working one.
func TestABurstOfLaunchesSavesOnlyTheSessionsAsleepInMemoryLongest(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, DefaultVMUnloadAfter)
	var halted []runtime.ID
	for range 6 {
		cid := e.launchVM(t, hr.memoryRuntime, "say pong", 2<<30)
		e.sleepRun(t, e.runOf(t, cid))
		halted = append(halted, cid)
	}
	idle := e.launchVM(t, hr.memoryRuntime, "say pong", 2<<30)
	working := e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 2<<30)

	// 100 MiB above the floor: no launch fits.
	hr.setAvailable(testFloor + 100<<20)
	const launches = 12
	var wg sync.WaitGroup
	errs := make([]error, launches)
	releases := make([]func(), launches)
	for i := range launches {
		wg.Go(func() { releases[i], errs[i] = e.sched.reserveLaunch(t.Context(), "", false, nil) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("launch %d of the burst was refused: %v", i, err)
			continue
		}
		releases[i]()
	}
	var saved []int
	for i, cid := range halted {
		if hr.isSaved(cid) {
			saved = append(saved, i)
		}
	}
	// Two saves reach twice the floor plus a start, where 8 starts fit, and
	// two more that plus what those 8 have yet to take.
	if !slices.Equal(saved, []int{0, 1, 2, 3}) || hr.isSaved(idle) || hr.isSaved(working) {
		t.Fatalf("the burst saved the sessions asleep %v, the idle one %v and the working one %v; want the four asleep longest only",
			saved, hr.isSaved(idle), hr.isSaved(working))
	}
}
