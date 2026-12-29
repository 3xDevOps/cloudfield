package scheduler

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestTimedReleaseRecoversAfterSandboxRemoval(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("the guest no longer exists")}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof, cfg.ReturnProof = p, p
	})
	ctx := t.Context()
	run, _ := e.launchFake(t, "release interrupted after removal")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	sc, seen := entry.sidecar(), sandboxInstance(entry)
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sc.Ending = &endIntent{
		Kind: endKindReleasing, Step: protocol.SandboxStepRemove, Reason: timedFinishedReason,
		Timed: &timedIntent{Rule: timedFinished, Due: time.Now().UTC().Add(-time.Minute), Sandbox: seen},
	}
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	if err := e.rt.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil {
		t.Fatal(err)
	}
	s := e.newScheduler(t, e.rt, newFakePTY())
	if err := s.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s.drainOne(ctx)
	waitFor(t, "release recovery", func() bool { return s.Sandbox(run.ID).State != protocol.SandboxReleasing })
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state := s.Sandbox(run.ID).State; state != protocol.SandboxNone || row.SandboxReleasedAt == nil || !row.Status.Live() || p.asked() != 0 {
		t.Fatalf("after removal: sandbox %s, released %v, status %s, proof calls %d", state, row.SandboxReleasedAt, row.Status, p.asked())
	}
}

func TestEndDuringTimedProofFinishesInTheSameJob(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	type answer struct {
		done <-chan struct{}
		err  error
	}
	started := make(chan answer, 1)
	p.during = func() {
		done, err := e.sched.startEnd(entry, endIntent{Outcome: domain.RunCompleted, Reason: "closed"}, nil)
		started <- answer{done, err}
	}
	e.sched.releaseIdle(t.Context())
	select {
	case a := <-started:
		if a.err != nil {
			t.Fatal(a.err)
		}
		select {
		case <-a.done:
		case <-time.After(waitTimeout):
			t.Fatal("end did not finish")
		}
	case <-time.After(waitTimeout):
		t.Fatal("proof did not start")
	}
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if e.sched.runs[run] != nil {
		t.Fatal("end job finished before the run was removed")
	}
}
