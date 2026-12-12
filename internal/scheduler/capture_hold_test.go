package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"
)

// A close of a session whose finish waits for the member's cache lock,
// which another start can hold through a VM boot, answers: the finish lets
// go of the session once its work is captured.
func TestACloseAnswersWhileTheFinishWaitsForTheCacheLock(t *testing.T) {
	t.Parallel()
	e, _, _, _ := newVMEnv(t, nil)
	run, c := e.launchFake(t, "exit")
	waitFor(t, "the VM running", func() bool { return containerState(c) == "running" })
	unlock := sync.OnceFunc(e.cfg.Homes.LockCaches(e.member.ID))
	t.Cleanup(unlock)
	c.exitNow(0)
	waitFor(t, "the VM destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
	if err := e.closeAnswered(t, run.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// The memory guard leaves alone a VM whose end's boot started after the
// guard listed it: the end holds the session.
func TestTheMemoryGuardRechecksACandidateForACaptureBoot(t *testing.T) {
	t.Parallel()
	e, vr, run := sleepingVMThatCannotWake(t, time.Minute)
	cid := e.cid(t, run)
	vr.mu.Lock()
	vr.bootHook = func(ctx context.Context) error {
		if err := vr.Start(ctx, cid); err != nil {
			return err
		}
		return neverAnswers(ctx)
	}
	vr.mu.Unlock()
	if err := e.closeAnswered(t, run); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitFor(t, "the end's boot's VM running", func() bool { return containerState(e.container(t, run)) == "running" })
	e.sched.mu.Lock()
	listed := memoryCandidate{e: e.sched.runs[run], cid: cid, asleep: true, idle: true, memory: 1 << 30}
	e.sched.mu.Unlock()
	if e.sched.saveCandidate(t.Context(), listed, false) {
		t.Fatal("the memory guard saved or stopped a VM during its capture boot")
	}
	if state := containerState(e.container(t, run)); state != "running" {
		t.Fatalf("the VM is %s after the memory guard's pass, want its capture boot running", state)
	}
}
