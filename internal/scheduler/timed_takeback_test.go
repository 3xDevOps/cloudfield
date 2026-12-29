package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var (
	_ runtime.CaptureRuntime     = (*takebackVMs)(nil)
	_ runtime.ColdCaptureRuntime = (*takebackVMs)(nil)
	_ runtime.HaltRuntime        = (*takebackVMs)(nil)
)

// takebackVMs boots for capture as the VM runtime does: a saved VM's
// memory is restored, and a halted VM's vCPUs started, each with its
// session frozen; one still up with its session is reattached as it is; a
// VM whose restore fails, or that was stopped, starts from its disks with
// the capture's stand-in, which its record keeps, so
// CaptureCold reports it while it runs, past EndCapture and a server
// restart, and it is never saved. Halting stops a VM's vCPUs and leaves its
// session as it is; Resume starts them and thaws the session. A stopped VM
// lingers, holding its memory, until StopCold or its next start.
type takebackVMs struct {
	*checkoutVMs

	vmu      sync.Mutex
	halted   map[runtime.ID]bool
	cold     map[runtime.ID]bool
	lingered map[runtime.ID]bool
	haltErr  error
	stopErr  error
	halts    int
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
	c, err := r.get(id)
	if err != nil {
		return err
	}
	r.vmu.Lock()
	stopErr := r.stopErr
	r.stopErr = nil
	if stopErr == nil {
		delete(r.halted, id)
		if state := containerState(c); state == "running" || state == "paused" {
			r.lingered[id] = true
		}
	}
	r.vmu.Unlock()
	if stopErr != nil {
		return stopErr
	}
	return r.checkoutVMs.Stop(ctx, id, grace)
}

func (r *takebackVMs) StopCold(ctx context.Context, id runtime.ID, grace time.Duration) error {
	if err := r.Stop(ctx, id, grace); err != nil {
		return err
	}
	r.vmu.Lock()
	defer r.vmu.Unlock()
	delete(r.lingered, id)
	return nil
}

func (r *takebackVMs) Start(ctx context.Context, id runtime.ID) error {
	r.vmu.Lock()
	delete(r.cold, id)
	delete(r.lingered, id)
	r.vmu.Unlock()
	return r.checkoutVMs.Start(ctx, id)
}

func (r *takebackVMs) Save(ctx context.Context, id runtime.ID) error {
	if r.CaptureCold(id) {
		return errors.New("fake vm: the VM runs a capture's stand-in")
	}
	return r.checkoutVMs.Save(ctx, id)
}

// lingers reports a VM whose main process ended and whose unit still holds
// its memory.
func (r *takebackVMs) lingers(id runtime.ID) bool {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	return r.lingered[id]
}

// failNextStop makes the next stop fail with err, the VM still up.
func (r *takebackVMs) failNextStop(err error) {
	r.vmu.Lock()
	defer r.vmu.Unlock()
	r.stopErr = err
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
	if c, err := r.get(id); err == nil {
		if state := containerState(c); state == "running" || state == "paused" {
			return nil
		}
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
	c, err := r.get(id)
	if err != nil || containerState(c) == "stopped" {
		return false
	}
	r.vmu.Lock()
	defer r.vmu.Unlock()
	return r.cold[id]
}

func (r *takebackVMs) EndCapture(runtime.ID) {}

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
		vr = &takebackVMs{checkoutVMs: cfg.Runtime.(*checkoutVMs), halted: map[runtime.ID]bool{}, cold: map[runtime.ID]bool{}, lingered: map[runtime.ID]bool{}}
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

// waitAwake wakes run on s as its member does and waits for it to run.
func (e *testEnv) waitAwake(t *testing.T, s *Scheduler, run domain.RunID, cid runtime.ID, vr *takebackVMs) {
	t.Helper()
	if err := s.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("wake after the release was taken back: %v", err)
	}
	waitFor(t, "the session awake", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runs[run].asleepSince.IsZero()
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
	e.waitAwake(t, e.sched, run, cid, vr)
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
	if err != nil || !info.Exited || vr.isSaved(cid) || vr.CaptureCold(cid) || vr.lingers(cid) {
		t.Fatalf("the VM reads %+v, %v, saved %v, cold %v, lingering %v; want it powered off with no saved state", info, err, vr.isSaved(cid), vr.CaptureCold(cid), vr.lingers(cid))
	}
	e.waitAwake(t, e.sched, run, cid, vr)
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
	e.waitAwake(t, e.sched, run, cid, vr)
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

// A server that booted a saved VM from its disks to commit, recorded the
// removal and stopped leaves a VM that runs only the capture's stand-in.
// The next server, which a refused start would no longer wait on, takes the
// release back: it stops and powers off that VM, as its record says what
// it runs, and the wake starts it from its disks with its own command.
func TestARestartedTimedReleaseTakenBackStopsTheCaptureVMAndWakesFromDisk(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e, vr := takebackEnv(t, p, false)
	ctx := t.Context()
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	sc, seen, asleep := entry.sidecar(), sandboxInstance(entry), entry.asleepSince
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	vr.setRestoreErr(errors.New("the saved memory does not load"))
	if err := vr.BootForCapture(ctx, cid); err != nil {
		t.Fatal(err)
	}
	vr.EndCapture(cid)
	vr.setRestoreErr(nil)
	now := time.Now().UTC()
	sc.Ending = &endIntent{
		Kind: endKindReleasing, Prefix: "wip: ", Step: protocol.SandboxStepRemove, Reason: timedFinishedReason,
		Timed: &timedIntent{Rule: timedFinished, Due: now.Add(-time.Minute), Sandbox: seen, Asleep: asleep, Base: now.Add(time.Hour)},
	}
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.returnErr = errors.New("this server admits no session that waits for room")
	p.mu.Unlock()
	s2 := e.startNextACP(t)
	waitFor(t, "the release to be taken back", func() bool {
		s2.drainOne(ctx)
		s2.mu.Lock()
		defer s2.mu.Unlock()
		got := s2.runs[run]
		return got != nil && got.end == nil && got.endDone == nil && strings.HasPrefix(got.timedHold, "F6: ")
	})
	s2.mu.Lock()
	entry = s2.runs[run]
	f := sleepFlags{saved: entry.asleepSaved, running: entry.asleepRunning, halted: entry.asleepHalted, held: entry.asleepHeld}
	s2.mu.Unlock()
	if f != (sleepFlags{}) {
		t.Fatalf("after the take-back the record reads %+v; want asleep, stopped and not saved", f)
	}
	info, err := vr.Inspect(ctx, cid)
	if err != nil || !info.Exited || vr.Halted(ctx, cid) || vr.lingers(cid) || vr.CaptureCold(cid) {
		t.Fatalf("the VM reads %+v, %v, halted %v, lingering %v, cold %v; want the stand-in powered off", info, err, vr.Halted(ctx, cid), vr.lingers(cid), vr.CaptureCold(cid))
	}
	e.waitAwake(t, s2, run, cid, vr)
	if vr.command(cid) == nil {
		t.Fatal("the wake did not set the command the VM starts from its disks with")
	}
}

// A VM that runs a capture's stand-in and will not stop stays up after the
// take-back, recorded in memory but not halted, and its next wake starts
// it from its disks with its own command instead of taking up the stand-in.
func TestATimedReleaseTakenBackWhoseCaptureVMWillNotStopWakesFromDisk(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, false)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	vr.setRestoreErr(errors.New("the saved memory does not load"))
	vr.failNextStop(errors.New("the guest does not answer"))
	e.takeBack(t, p, run, "F5: one tree has no copy")
	vr.setRestoreErr(nil)
	if f := e.sleepFlags(run); f != (sleepFlags{running: true}) {
		t.Fatalf("after the failed stop the record reads %+v; want in memory, not halted and not saved", f)
	}
	if !vr.CaptureCold(cid) || vr.Halted(t.Context(), cid) {
		t.Fatalf("cold %v, halted %v; want the stand-in still up and not halted", vr.CaptureCold(cid), vr.Halted(t.Context(), cid))
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	e.checkRunningSleeper(t, run)
	again := errors.New("the stand-in still runs")
	vr.failNextStop(again)
	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); !errors.Is(err, again) {
		t.Fatalf("second stop: %v", err)
	}
	if !vr.CaptureCold(cid) || vr.Halted(t.Context(), cid) || !e.sleepFlags(run).running {
		t.Fatal("lost the running stand-in after a failed stop")
	}
	e.checkRunningSleeper(t, run)
	e.waitAwake(t, e.sched, run, cid, vr)
	if vr.command(cid) == nil || vr.CaptureCold(cid) {
		t.Fatalf("command %q, cold %v; want the wake to start the VM from its disks with its own command", vr.command(cid), vr.CaptureCold(cid))
	}
}

// A server that restored a saved VM to commit its work and stopped during
// the proof leaves the VM running its session, frozen. The next server
// boots it for capture again, which reattaches to it, and the failed proof
// halts it with its memory: nothing stops the session.
func TestARestartDuringTheProofOfARestoredVMHaltsItInMemory(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e, vr := takebackEnv(t, p, false)
	ctx := t.Context()
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	sc, seen, asleep := entry.sidecar(), sandboxInstance(entry), entry.asleepSince
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if err := vr.BootForCapture(ctx, cid); err != nil {
		t.Fatal(err)
	}
	vr.EndCapture(cid)
	if c, err := vr.get(cid); err != nil || containerState(c) != "paused" || vr.CaptureCold(cid) {
		t.Fatalf("the restored VM is %v, cold %v; want it running its session, frozen", err, vr.CaptureCold(cid))
	}
	now := time.Now().UTC()
	sc.Ending = &endIntent{
		Kind: endKindReleasing, Prefix: "wip: ", Step: protocol.SandboxStepSave, Reason: timedFinishedReason,
		Timed: &timedIntent{Rule: timedFinished, Due: now.Add(-time.Minute), Sandbox: seen, Asleep: asleep, Base: now.Add(time.Hour)},
	}
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s2 := e.startNextACP(t)
	waitFor(t, "the release to be taken back", func() bool {
		s2.drainOne(ctx)
		s2.mu.Lock()
		defer s2.mu.Unlock()
		got := s2.runs[run]
		return got != nil && got.end == nil && got.endDone == nil && got.timedHold == "F5: one tree has no copy"
	})
	s2.mu.Lock()
	entry = s2.runs[run]
	f := sleepFlags{saved: entry.asleepSaved, running: entry.asleepRunning, halted: entry.asleepHalted, held: entry.asleepHeld}
	s2.mu.Unlock()
	if f != (sleepFlags{running: true, halted: true}) {
		t.Fatalf("after the take-back the record reads %+v; want halted in memory and not saved", f)
	}
	info, err := vr.Inspect(ctx, cid)
	if err != nil || info.Exited || !vr.Halted(ctx, cid) || vr.lingers(cid) || vr.CaptureCold(cid) || vr.isSaved(cid) {
		t.Fatalf("the VM reads %+v, %v, halted %v, lingering %v, cold %v, saved %v; want its session halted in memory",
			info, err, vr.Halted(ctx, cid), vr.lingers(cid), vr.CaptureCold(cid), vr.isSaved(cid))
	}
	e.waitAwake(t, s2, run, cid, vr)
}
