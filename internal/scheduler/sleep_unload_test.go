package scheduler

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// With the default --vm-unload-after a session asleep in memory stays there
// whatever the time. Once less than three tenths of the host's memory are
// available the memory guard saves it as it stands, without a note, and
// takes neither the spare nor the idle session that is awake.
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
	sub := e.subscribe(t)

	rt.setAvailable(3*testFloor - 1<<20)
	e.guard(t)
	if got, want := rt.did(), []string{"freeze " + string(session), "save " + string(session)}; !slices.Equal(got, want) {
		t.Fatalf("with under three tenths of the host's memory available the guard did %q, want %q", got, want)
	}
	if state := e.sched.Sleep(run); !state.Saved || state.InMemory || e.spare() != spareRun || rt.Halted(t.Context(), spare) == false || rt.isSaved(awake) {
		t.Fatalf("the session reads %+v, the spare is %q and the awake VM saved %v; want the session on disk and the others untouched", state, e.spare(), rt.isSaved(awake))
	}
	for pending := true; pending; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run && p.Kind == events.TimelineNote {
				t.Fatalf("a save that kept room free was noted: %q", p.Message)
			}
		default:
			pending = false
		}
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
// memory is admitted whole, and saves only those asleep longest: never an
// idle session that is awake, nor a working one.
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
	const launches = 8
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
	// Two saves reach twice the floor plus a start, where 8 starts fit.
	if !slices.Equal(saved, []int{0, 1}) || hr.isSaved(idle) || hr.isSaved(working) {
		t.Fatalf("the burst saved the sessions asleep %v, the idle one %v and the working one %v; want the two asleep longest only",
			saved, hr.isSaved(idle), hr.isSaved(working))
	}
}
