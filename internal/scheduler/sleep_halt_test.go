package scheduler

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// haltRuntime halts a VM as the VM runtime does: it keeps its memory and
// its execs, reads paused, and a save writes it as it stands.
type haltRuntime struct {
	*memoryRuntime
	unhalts atomic.Int32
}

func (r *haltRuntime) Halt(ctx context.Context, id runtime.ID) error { return r.Pause(ctx, id) }

func (r *haltRuntime) Unhalt(ctx context.Context, id runtime.ID) error {
	r.unhalts.Add(1)
	if !r.Halted(ctx, id) {
		if c, err := r.get(id); err != nil || containerState(c) != "running" {
			return errors.New("unhalt: the VM does not run")
		}
		return nil
	}
	return r.Resume(ctx, id)
}

func (r *haltRuntime) Halted(_ context.Context, id runtime.ID) bool {
	c, err := r.get(id)
	return err == nil && containerState(c) == "paused"
}

// newHaltEnv's session VMs fall asleep at once and stay halted in memory
// for unloadAfter.
func newHaltEnv(t *testing.T, unloadAfter time.Duration) (*testEnv, *haltRuntime) {
	t.Helper()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return hr
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, unloadAfter
	})
	return e, hr
}

func (e *testEnv) prompt(t *testing.T, s *Scheduler, run domain.RunID, text string) {
	t.Helper()
	if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
		t.Fatalf("the prompt %q: %v", text, err)
	}
}

func TestAnIdleVMIsHaltedInMemoryAndAPromptRunsItAgainWithoutReattaching(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	agent := e.sched.acp.session(run)

	e.sleepRun(t, run)
	if state := e.sched.Sleep(run); !state.InMemory || !state.Saved || !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatalf("an idle VM is %+v, halted %v, saved %v; want it asleep and halted in memory", state, hr.Halted(t.Context(), cid), hr.isSaved(cid))
	}
	if e.sched.acp.session(run) != agent {
		t.Fatal("the halt let go of the agent's session")
	}
	if c := e.sched.VMs(); c.Paused != 1 || c.Awake != 0 {
		t.Fatalf("the VMs count %+v, want the halted one paused", c)
	}

	e.prompt(t, e.sched, run, "after the halt")
	if state := e.sched.Sleep(run); state.AsleepSince != nil || hr.unhalts.Load() != 1 || hr.restores != 0 || hr.Halted(t.Context(), cid) {
		t.Fatalf("the prompt left the session %+v after %d unhalts and %d restores", state, hr.unhalts.Load(), hr.restores)
	}
	if e.sched.acp.session(run) != agent || !adopted(hr.acpRuntime) {
		t.Fatal("the wake of a halted VM reattached to the agent or started another")
	}
	waitItems(t, e.sched, run, "a turn after the halt", turnEnded("end_turn", 2))
	page, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if noticed("Woke from sleep", "")(page.Items) {
		t.Fatal("the wake of a halted VM, which lost nothing, was noted in the conversation")
	}
}

func TestAHaltedVMIsSavedToDiskAfterItsUnloadDelayAndStillWakes(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, 200*time.Millisecond)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatal("the idle VM was not halted first")
	}
	waitFor(t, "the halted VM saved", func() bool {
		e.sched.sleepIdle(t.Context())
		state := e.sched.Sleep(run)
		return hr.isSaved(cid) && state.Saved && !state.InMemory
	})
	if from := hr.savedFrom(cid); from != "running" {
		t.Fatalf("the unload saved the VM %s; want it run again first, so its save syncs and trims the guest", from)
	}
	e.prompt(t, e.sched, run, "after the unload")
	if hr.restores != 1 || !adopted(hr.acpRuntime) {
		t.Fatalf("the wake did not restore the saved VM with its agent: %d restores", hr.restores)
	}
	waitItems(t, e.sched, run, "a turn after the unload", turnEnded("end_turn", 2))
}

// A launch the host has no memory for saves the VM halted longest, as it
// stands, and leaves the other in memory.
func TestALaunchShortOfMemorySavesTheVMHaltedLongest(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	older := e.launchVM(t, hr.memoryRuntime, "say pong", 5<<30)
	e.sleepRun(t, e.runOf(t, older))
	newer := e.launchVM(t, hr.memoryRuntime, "say pong", 5<<30)
	e.sleepRun(t, e.runOf(t, newer))

	hr.setAvailable(3 << 30)
	release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatalf("a launch with 10 GiB held by halted VMs was refused: %v", err)
	}
	release()
	if hr.savedFrom(older) != "paused" || hr.isSaved(newer) || !hr.Halted(t.Context(), newer) {
		t.Fatalf("the launch saved the older VM from %q and the newer %v; want only the older, as it stood", hr.savedFrom(older), hr.isSaved(newer))
	}
	if state := e.sched.Sleep(e.runOf(t, older)); !state.Saved || state.InMemory {
		t.Fatalf("the saved VM reads %+v", state)
	}
	// Room for the saved VM's memory, so its wake saves no other.
	hr.setAvailable(16 << 30)
	e.prompt(t, e.sched, e.runOf(t, older), "after the save")
	if hr.restores != 1 {
		t.Fatalf("the saved VM woke by %d restores", hr.restores)
	}
	waitItems(t, e.sched, e.runOf(t, older), "a turn after the save", turnEnded("end_turn", 2))
	e.prompt(t, e.sched, e.runOf(t, newer), "after the halt")
	if hr.restores != 1 {
		t.Fatal("the VM left in memory woke by a restore")
	}
	waitItems(t, e.sched, e.runOf(t, newer), "a turn after the halt", turnEnded("end_turn", 2))
}

func TestAHaltedVMStaysInMemoryAcrossARestartAndItsWakeReattaches(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	s2 := e.restartACP(t)
	if state := s2.Sleep(run); !state.InMemory || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("the restart left the halted VM %+v, saved %v", state, hr.isSaved(cid))
	}
	e.prompt(t, s2, run, "after the restart")
	if hr.restores != 1 || hr.Halted(t.Context(), cid) || !adopted(hr.acpRuntime) {
		t.Fatalf("the wake after a restart did not take up the halted VM's agent: %d restore calls, halted %v", hr.restores, hr.Halted(t.Context(), cid))
	}
	waitItems(t, s2, run, "a turn after the restart", turnEnded("end_turn", 2))
}

func TestAVMThatDiedHaltedStartsFromItsDisk(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	e.container(t, run).endProcess(137)
	e.prompt(t, e.sched, run, "after the VM died")
	if got, _ := e.db.GetRun(t.Context(), run); got.Status.Terminal() || containerState(e.container(t, run)) != "running" {
		t.Fatalf("the session is %s in a %s VM, want it open and started from its disk", got.Status, containerState(e.container(t, run)))
	}
	waitItems(t, e.sched, run, "the wake's notice", noticed("Woke from sleep", "started the session again from its disk"))
}

// brakedHaltRuntime is haltRuntime on a host whose memory brake froze VMs:
// a frozen monitor answers nothing, so one asked whether its VM is halted
// holds the caller until the call times out.
type brakedHaltRuntime struct {
	*haltRuntime
	*frozenVMs
	askedFrozen atomic.Bool
}

func (r *brakedHaltRuntime) Halted(ctx context.Context, id runtime.ID) bool {
	if slices.Contains(r.Frozen(), id) {
		r.askedFrozen.Store(true)
		return false
	}
	return r.haltRuntime.Halted(ctx, id)
}

func TestARestartSavesAHaltedVMTheBrakeFrozeWithoutAskingItsMonitor(t *testing.T) {
	t.Parallel()
	var rt *brakedHaltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		rt = &brakedHaltRuntime{haltRuntime: &haltRuntime{memoryRuntime: mr}, frozenVMs: &frozenVMs{}}
		return rt
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	cid := e.launchVM(t, rt.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	rt.frozenVMs.mu.Lock()
	rt.frozen = []runtime.ID{cid}
	rt.frozenVMs.mu.Unlock()

	s2 := e.restartACP(t)
	if rt.askedFrozen.Load() {
		t.Fatal("recovery asked a frozen monitor whether its VM is halted, which holds recovery, and the memory guard behind it, for the call's 2 minutes")
	}
	if state := s2.Sleep(run); rt.savedFrom(cid) != "paused" || !state.Saved || state.InMemory {
		t.Fatalf("the restart left the frozen VM saved from %q and the session %+v; want it saved as it stood", rt.savedFrom(cid), state)
	}
}

// freezingHaltRuntime is haltRuntime with freezeRuntime's cgroup freezer.
type freezingHaltRuntime struct {
	*haltRuntime
	runtime.FreezeRuntime
}

// A frozen monitor does not say whether its VM is halted, so a file view of
// a halted VM the brake froze would wait for it instead of reading the last
// recorded snapshot.
func TestTheMemoryBrakeLeavesAHaltedVMThawed(t *testing.T) {
	t.Parallel()
	var hr *haltRuntime
	var fr *freezeRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		fr = &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}
		return &freezingHaltRuntime{haltRuntime: hr, FreezeRuntime: fr}
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	working := e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 1<<30)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)

	// The check lists the VM while it is awake, so the next one freezes it
	// although it was halted in between.
	e.brake(fr, 4<<30)
	e.sleepRun(t, run)
	for range 2 {
		e.brake(fr, 3<<30)
		if frozen := fr.Frozen(); !slices.Equal(frozen, []runtime.ID{working}) {
			t.Fatalf("frozen = %v, want only the working session's VM, not the halted one", frozen)
		}
	}
	if !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatal("the brake's checks did not leave the halted VM as it was")
	}

	hr.setAvailable(16 << 30)
	e.prompt(t, e.sched, run, "after the halt")
	waitItems(t, e.sched, run, "a turn after the halt", turnEnded("end_turn", 2))
	waitFor(t, "the woken VM frozen as any awake one", func() bool {
		e.brake(fr, 3<<30)
		return slices.Contains(fr.Frozen(), cid)
	})
}

func TestTheMemoryBrakeLeavesAHaltedVMThawedAfterARestart(t *testing.T) {
	t.Parallel()
	var hr *haltRuntime
	var fr *freezeRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		fr = &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}
		return &freezingHaltRuntime{haltRuntime: hr, FreezeRuntime: fr}
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	e.sleepRun(t, e.runOf(t, cid))
	hr.setAvailable(3 << 30)
	s2 := e.restartACP(t)
	time.Sleep(3 * vmMemoryBrake)
	if frozen := fr.Frozen(); len(frozen) != 0 || !s2.Sleep(e.runOf(t, cid)).InMemory {
		t.Fatalf("frozen = %v, asleep %+v; want the VM the last server halted left thawed in memory", frozen, s2.Sleep(e.runOf(t, cid)))
	}
}
