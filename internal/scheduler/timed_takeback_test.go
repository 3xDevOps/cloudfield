package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

var (
	_ runtime.CaptureRuntime     = (*takebackVMs)(nil)
	_ runtime.ColdCaptureRuntime = (*takebackVMs)(nil)
	_ runtime.HaltRuntime        = (*takebackVMs)(nil)
)

// takebackVMs boots for capture as the VM runtime does: a saved VM's
// memory is restored, and a halted VM's vCPUs started, each with its
// session frozen; a VM whose restore fails, or that was stopped, starts
// from its disks, which CaptureCold reports until EndCapture. Halting stops
// a VM's vCPUs and leaves its session as it is; Resume starts them and
// thaws the session.
type takebackVMs struct {
	*checkoutVMs

	vmu     sync.Mutex
	halted  map[runtime.ID]bool
	cold    map[runtime.ID]bool
	haltErr error
	halts   int
}

func (r *takebackVMs) Halt(_ context.Context, id runtime.ID) error {
	c, err := r.get(id)
	if err != nil {
		return err
	}
	r.vmu.Lock()
	defer r.vmu.Unlock()
	switch state := containerState(c); {
	case r.haltErr != nil:
		return r.haltErr
	case state != "running" && state != "paused":
		return fmt.Errorf("fake vm: halt from state %q", state)
	case r.halted[id]:
		return errors.New("fake vm: the VM is halted already")
	}
	r.halted[id] = true
	r.halts++
	r.setDown(id, true)
	return nil
}

func (r *takebackVMs) Unhalt(_ context.Context, id runtime.ID) error {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	if !r.halted[id] {
		return errors.New("fake vm: the VM's vCPUs run")
	}
	delete(r.halted, id)
	r.setDown(id, false)
	return nil
}

func (r *takebackVMs) Halted(_ context.Context, id runtime.ID) bool {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	return r.halted[id]
}

func (r *takebackVMs) haltCount() int {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	return r.halts
}

func (r *takebackVMs) setHaltErr(err error) {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	r.haltErr = err
}

func (r *takebackVMs) setRestoreErr(err error) {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.restoreErr = err
}

func (r *takebackVMs) Resume(ctx context.Context, id runtime.ID) error {
	r.vmu.Lock()
	halted := r.halted[id]
	delete(r.halted, id)
	r.vmu.Unlock()
	if halted {
		r.setDown(id, false)
	}
	c, err := r.get(id)
	if err != nil {
		return err
	}
	if halted && containerState(c) != "paused" {
		return nil
	}
	return r.checkoutVMs.Resume(ctx, id)
}

func (r *takebackVMs) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	r.vmu.Lock()
	delete(r.halted, id)
	r.vmu.Unlock()
	return r.checkoutVMs.Stop(ctx, id, grace)
}

func (r *takebackVMs) BootForCapture(ctx context.Context, id runtime.ID) error {
	r.boots.Add(1)
	r.vmu.Lock()
	delete(r.cold, id)
	halted := r.halted[id]
	delete(r.halted, id)
	r.vmu.Unlock()
	switch {
	case r.isSaved(id):
		if err := r.saveRuntime.Restore(ctx, id); err == nil {
			r.setDown(id, false)
			return r.freezeSession(ctx, id)
		}
		r.saveMu.Lock()
		delete(r.saved, id)
		r.saveMu.Unlock()
	case halted:
		r.setDown(id, false)
		return r.freezeSession(ctx, id)
	}
	if err := r.Start(ctx, id); err != nil {
		return err
	}
	r.setDown(id, false)
	r.vmu.Lock()
	r.cold[id] = true
	r.vmu.Unlock()
	return nil
}

func (r *takebackVMs) freezeSession(ctx context.Context, id runtime.ID) error {
	c, err := r.get(id)
	if err != nil || containerState(c) != "running" {
		return err
	}
	return r.Pause(ctx, id)
}

func (r *takebackVMs) CaptureCold(id runtime.ID) bool {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	return r.cold[id]
}

func (r *takebackVMs) EndCapture(id runtime.ID) {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	delete(r.cold, id)
}

// takebackEnv is a timed env on session VMs whose finished sessions'
// sleeps save them, or, with halted, halt them in memory for an hour.
func takebackEnv(t *testing.T, p *proofs, halted bool, mutate ...func(*Config)) (*testEnv, *takebackVMs) {
	t.Helper()
	var vr *takebackVMs
	e, _, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true
		cfg.RunReleaseAfter = 0
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof, cfg.ReturnProof = p, p
		if halted {
			cfg.VMUnloadAfter = time.Hour
		}
		vr = &takebackVMs{checkoutVMs: cfg.Runtime.(*checkoutVMs), halted: map[runtime.ID]bool{}, cold: map[runtime.ID]bool{}}
		cfg.Runtime = vr
		for _, m := range mutate {
			m(cfg)
		}
	})
	return e, vr
}

// sleepFlags are what entry records of its sandbox's sleep.
type sleepFlags struct{ saved, running, halted, held bool }

func (e *testEnv) sleepFlags(run domain.RunID) sleepFlags {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	return sleepFlags{saved: entry.asleepSaved, running: entry.asleepRunning, halted: entry.asleepHalted, held: entry.asleepHeld}
}

// renamable waits for the end of run's turn to make its branch's name
// final, then lets it be renamed again, as a session whose branch was not
// pushed reads.
func (e *testEnv) renamable(t *testing.T, run domain.RunID) {
	t.Helper()
	entry := e.entryOf(run)
	final := func() bool {
		entry.branchMu.Lock()
		defer entry.branchMu.Unlock()
		return entry.branchFinal
	}
	waitFor(t, "the end of the turn to name the branch", final)
	entry.branchMu.Lock()
	entry.branchFinal = false
	entry.branchMu.Unlock()
}

// takeBack runs run's timed release until hold takes it back and its end
// job lets go of the session.
func (e *testEnv) takeBack(t *testing.T, p *proofs, run domain.RunID, hold string) {
	t.Helper()
	waitFor(t, "the release to be taken back", func() bool {
		e.sched.releaseIdle(t.Context())
		return p.asked() == 1 && e.timedHold(run) == hold
	})
	entry := e.entryOf(run)
	waitFor(t, "the release to let go of the session", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.end == nil && entry.endDone == nil && !entry.finalizing
	})
}

// waitAwake wakes run as its member does and waits for it to run.
func (e *testEnv) waitAwake(t *testing.T, run domain.RunID, cid runtime.ID, vr *takebackVMs) {
	t.Helper()
	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("wake after the release was taken back: %v", err)
	}
	waitFor(t, "the session awake", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run].asleepSince.IsZero()
	})
	c, err := vr.get(cid)
	if err != nil || containerState(c) != "running" || vr.Halted(t.Context(), cid) {
		t.Fatalf("after the wake the VM is %v, halted %v; want it running", err, vr.Halted(t.Context(), cid))
	}
}

// A saved VM the release restored to commit its work is halted again with
// its memory once the release is taken back, and recorded so: the host's
// memory counts it and the unload sweep saves it again. The branch keeps
// the name rules it had.
func TestATimedReleaseTakenBackLeavesASavedVMHaltedInMemory(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, false)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	if f := e.sleepFlags(run); !f.saved || f.running || !vr.isSaved(cid) {
		t.Fatalf("before the release: %+v, saved state %v; want the VM saved", f, vr.isSaved(cid))
	}
	e.renamable(t, run)
	e.takeBack(t, p, run, "F5: one tree has no copy")
	if vr.boots.Load() != 1 {
		t.Fatalf("%d boots for capture, want the one the release made", vr.boots.Load())
	}
	if f := e.sleepFlags(run); f != (sleepFlags{running: true, halted: true}) {
		t.Fatalf("after the take-back the record reads %+v; want asleep in memory, halted, not saved", f)
	}
	c, err := vr.get(cid)
	if err != nil || containerState(c) != "paused" || !vr.Halted(t.Context(), cid) || vr.isSaved(cid) {
		t.Fatalf("the VM is %v, halted %v, saved %v; want its session frozen, halted and unsaved", err, vr.Halted(t.Context(), cid), vr.isSaved(cid))
	}
	if sc, readErr := e.sched.readSidecar(run); readErr != nil || sc.AsleepSaved {
		t.Fatalf("the sidecar reads saved %v, %v; want not saved", sc.AsleepSaved, readErr)
	}
	if st := e.sched.Sleep(run); !st.InMemory {
		t.Fatalf("sleep state %+v, want it in memory", st)
	}
	entry := e.entryOf(run)
	entry.branchMu.Lock()
	final := entry.branchFinal
	entry.branchMu.Unlock()
	if final {
		t.Fatal("the take-back left the branch's name final")
	}
	waitFor(t, "the unload sweep to save the VM again", func() bool {
		e.sched.sleepIdle(t.Context())
		f := e.sleepFlags(run)
		return f.saved && !f.running && vr.isSaved(cid)
	})
}

// A halted VM whose release was taken back is halted again, with this
// server attached to nothing in it, and its next wake runs it again.
func TestATimedReleaseTakenBackHaltsAHaltedVMAgainAndItWakes(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, true)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	if f := e.sleepFlags(run); !f.running || !f.halted || f.saved || vr.haltCount() != 1 {
		t.Fatalf("before the release: %+v after %d halts; want the VM halted in memory", f, vr.haltCount())
	}
	e.takeBack(t, p, run, "F5: one tree has no copy")
	if f := e.sleepFlags(run); f != (sleepFlags{running: true, halted: true}) {
		t.Fatalf("after the take-back the record reads %+v; want halted in memory and nothing attached", f)
	}
	if vr.boots.Load() != 1 || vr.haltCount() != 2 || !vr.Halted(t.Context(), cid) {
		t.Fatalf("%d boots, %d halts, halted %v; want the capture's vCPUs halted again", vr.boots.Load(), vr.haltCount(), vr.Halted(t.Context(), cid))
	}
	e.waitAwake(t, run, cid, vr)
}

// A saved VM whose restore failed was started from its disks with nothing
// of the session in it: the take-back stops it, records nothing saved, and
// the next wake starts it from its disks with its own command.
func TestATimedReleaseTakenBackStopsAVMItStartedFromItsDisks(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, false)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	vr.setRestoreErr(errors.New("the saved memory does not load"))
	e.takeBack(t, p, run, "F5: one tree has no copy")
	vr.setRestoreErr(nil)
	if f := e.sleepFlags(run); f != (sleepFlags{}) {
		t.Fatalf("after the take-back the record reads %+v; want asleep, stopped and not saved", f)
	}
	info, err := vr.Inspect(t.Context(), cid)
	if err != nil || !info.Exited || vr.isSaved(cid) || vr.CaptureCold(cid) {
		t.Fatalf("the VM reads %+v, %v, saved %v, cold %v; want it stopped with no saved state", info, err, vr.isSaved(cid), vr.CaptureCold(cid))
	}
	e.waitAwake(t, run, cid, vr)
	if vr.command(cid) == nil {
		t.Fatal("the wake did not set the command the VM starts from its disks with")
	}
}

// An operator hold that lands while the release proves the work takes it
// back: the VM is halted and stays so, unsaved, as long as the hold lasts.
func TestAnOperatorHoldDuringATakenBackReleaseKeepsTheVMHalted(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e, vr := takebackEnv(t, p, false, withHolds)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	entry := e.entryOf(run)
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	p.during = func() {
		if _, holdErr := e.sched.recordHold(t.Context(), r, entry, store.HoldProvider, "investigate"); holdErr != nil {
			t.Error(holdErr)
		}
	}
	e.takeBack(t, p, run, "F3: a hold by the operator")
	for range 3 {
		e.sched.sleepIdle(t.Context())
	}
	if f := e.sleepFlags(run); f != (sleepFlags{running: true, halted: true}) || !vr.Halted(t.Context(), cid) || vr.isSaved(cid) {
		t.Fatalf("record %+v, halted %v, saved %v; want the held VM halted in memory and not saved", f, vr.Halted(t.Context(), cid), vr.isSaved(cid))
	}
}

// A VM whose halt fails after a take-back is recorded as it is, running in
// memory with its session frozen, and its next wake thaws it.
func TestATimedReleaseTakenBackWhoseHaltFailsWakes(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, false)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	vr.setHaltErr(errors.New("the monitor does not answer"))
	e.takeBack(t, p, run, "F5: one tree has no copy")
	if f := e.sleepFlags(run); f != (sleepFlags{running: true}) {
		t.Fatalf("after a failed halt the record reads %+v; want in memory and not halted", f)
	}
	vr.setHaltErr(nil)
	e.waitAwake(t, run, cid, vr)
}

// A server restart after a take-back finds the VM halted in memory, not
// saved, and its unload sweep saves it.
func TestARestartAfterATimedReleaseTakenBackFindsTheVMInMemory(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, false)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	e.takeBack(t, p, run, "F5: one tree has no copy")
	s2 := e.restartACP(t)
	read := func() sleepFlags {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		entry := s2.runs[run]
		return sleepFlags{saved: entry.asleepSaved, running: entry.asleepRunning, halted: entry.asleepHalted}
	}
	if f := read(); f.saved || !f.running || !f.halted {
		t.Fatalf("after the restart the record reads %+v; want halted in memory and not saved", f)
	}
	waitFor(t, "the next server's unload sweep to save the VM", func() bool {
		s2.sleepIdle(t.Context())
		f := read()
		return f.saved && !f.running && vr.isSaved(cid)
	})
}
