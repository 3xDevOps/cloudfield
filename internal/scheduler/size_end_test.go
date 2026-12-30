package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Queue the end while the stop still holds the lifecycle lock. Once the
// wake is refused, let the end remove the VM before the rollback proceeds.
type endBeforeSizeRollback struct {
	store.Store
	end   func() (<-chan struct{}, error)
	ended <-chan struct{}
}

func (s *endBeforeSizeRollback) AdvanceSizeOp(ctx context.Context, id string, from, to store.SizeOpState, detail string, at time.Time) (*store.SizeOp, error) {
	op, err := s.Store.AdvanceSizeOp(ctx, id, from, to, detail, at)
	if err != nil {
		return nil, err
	}
	switch to {
	case store.SizeOpStarting:
		s.ended, err = s.end()
	case store.SizeOpReverting:
		select {
		case <-s.ended:
		case <-time.After(waitTimeout):
			return nil, context.DeadlineExceeded
		}
	}
	return op, err
}

func TestEndingDuringASizeChangeLeavesTheSessionFreeToResume(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := &endBeforeSizeRollback{}
	e, sr, _ := sizeEnv(t, sleepsAtOnce, func(cfg *Config) {
		st.Store = cfg.Store
		cfg.Store = st
	})
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	st.end = func() (<-chan struct{}, error) {
		return e.sched.startEnd(entry, endIntent{Outcome: domain.RunAbandoned, Actor: e.member.ID, Reason: "killed", Prefix: "wip: "}, nil)
	}
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	e.allowSize(t, run)
	waitFor(t, "the end and the size change to finish", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run] == nil && entry.resizing == nil
	})
	e.waitStoreStatus(t, run, domain.RunAbandoned)
	ops := e.sizeOps(t, run)
	if len(ops) != 1 {
		t.Fatalf("got %d size operations after the end, want one", len(ops))
	}
	if state := ops[0].State; state != store.SizeOpUndone && state != store.SizeOpDropped {
		t.Fatalf("size change left %s after the session ended, want undone or dropped", state)
	}
	if _, err := e.sched.ResumeSession(ctx, run, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, run)
	replacement := e.cid(t, run)
	sr.memMu.Lock()
	delete(sr.vm, cid)
	sr.vm[replacement] = 1 << 30
	sr.memMu.Unlock()
	e.sleepRun(t, run)
	if err := e.sched.WakeRun(ctx, run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if limit, err := sr.MemoryLimit(ctx, replacement); err != nil || replacement == cid || limit != sizeBase || e.cid(t, run) != replacement {
		t.Fatalf("woke %s at %d bytes, %v, want the replacement of %s at its launch size", replacement, limit, err, cid)
	}
}
