package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// sizeClock probes the usage ledger's clock of run: which of sizes it
// counts, empty when it counts none. Recording the size a clock has changes
// nothing, and another size is refused.
func (e *testEnv) sizeClock(t *testing.T, run domain.RunID, sizes ...string) string {
	t.Helper()
	ctx, now := t.Context(), e.sched.cfg.Now()
	err := e.db.RecordSizeHeld(ctx, run, "probe", now)
	if err == nil {
		if err = e.db.RecordSizeHeld(ctx, run, "", now); err != nil {
			t.Fatal(err)
		}
		return ""
	}
	for _, size := range sizes {
		if err = e.db.RecordSizeHeld(ctx, run, size, now); err == nil {
			return size
		}
	}
	t.Fatalf("the clock of %s counts none of %v: %v", run, sizes, err)
	return ""
}

// With usage recorded, the ledger counts a session VM at the size it
// holds: the new size after a change, the same across a server restart,
// and nothing once the VM is stopped and its agent's size ended.
func TestTheLedgerCountsAVMAtTheSizeItHolds(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, sleepsAtOnce, func(cfg *Config) { cfg.AwakeChanged = func(AwakeChange) {} })
	ctx := t.Context()
	sr.roomy()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitFor(t, "the launch starting the clock at the launch size", func() bool {
		return e.sizeClock(t, run, launchSize, "mem-32") == launchSize
	})
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-32", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	e.allowSize(t, run)
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("the operation ended as %+v", op)
	}
	if got := e.sizeClock(t, run, launchSize, "mem-32"); got != "mem-32" {
		t.Fatalf("the clock after the change counts %q, want mem-32", got)
	}

	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	startScheduler(t, s2)
	<-s2.RecoveryReady()
	s2.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize, "mem-32"); got != "mem-32" {
		t.Fatalf("the clock after a server restart counts %q, want mem-32 still", got)
	}

	waitFor(t, "the VM stopped instead of saved, and its size ended", func() bool {
		s2.sleepIdle(ctx)
		_, heldErr := e.db.HeldSizeOp(ctx, run)
		return containerState(e.container(t, run)) == "stopped" && s2.Sleep(run).AsleepSince != nil && errors.Is(heldErr, store.ErrNotFound)
	})
	s2.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize, "mem-32"); got != "" {
		t.Fatalf("the clock of a stopped VM counts %q, want none", got)
	}
}

// The removal of a sandbox ends its clock at once, and a look at the
// sessions before the session's entry lets go of the sandbox starts none.
func TestARemovedSandboxEndsItsSizeClock(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, func(cfg *Config) { cfg.AwakeChanged = func(AwakeChange) {} })
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitFor(t, "the launch starting the clock", func() bool { return e.sizeClock(t, run, launchSize) == launchSize })
	e.sched.sizeLost(ctx, run, cid)
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize); got != "" {
		t.Fatalf("the clock of a removed sandbox counts %q, want none", got)
	}
}

// A server that records no sizes ends the clocks an earlier one left, also
// when its first try at the server's start failed.
func TestAServerThatRecordsNoSizesEndsEveryClock(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t)
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize); got != "" {
		t.Fatalf("a server that records no sizes counts %q", got)
	}
	if err := e.db.RecordSizeHeld(ctx, run, "mem-4", e.sched.cfg.Now()); err != nil {
		t.Fatal(err)
	}
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, "mem-4"); got != "mem-4" {
		t.Fatalf("a clock written after the reconciliation = %q; the look is not expected to read the ledger again", got)
	}
	e.sched.sizeUse.mu.Lock()
	e.sched.sizeUse.recovered = false
	e.sched.sizeUse.mu.Unlock()
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, "mem-4"); got != "" {
		t.Fatalf("the clock after the reconciliation was tried again counts %q, want none", got)
	}
}

func TestDisablingSessionSizesClosesExistingClocks(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, func(cfg *Config) { cfg.AwakeChanged = func(AwakeChange) {} })
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitFor(t, "the launch starting the clock", func() bool {
		return e.sizeClock(t, run, launchSize) == launchSize
	})
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.Sizes = nil
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	startScheduler(t, s2)
	<-s2.RecoveryReady()
	if got := e.sizeClock(t, run, launchSize); got != "" {
		t.Fatalf("after disabling session sizes, the clock still counts %q", got)
	}
}

type blockSizeCompletion struct {
	store.Store
	reached chan struct{}
	resume  chan struct{}
}

func (s *blockSizeCompletion) CompleteSizeOp(ctx context.Context, id string, usage bool, at time.Time) (*store.SizeOp, error) {
	close(s.reached)
	<-s.resume
	return s.Store.CompleteSizeOp(ctx, id, usage, at)
}

func TestSizeBlocksNewWakeAndReleaseUntilCommit(t *testing.T) {
	t.Parallel()
	block := &blockSizeCompletion{reached: make(chan struct{}), resume: make(chan struct{})}
	e, sr, _ := sizeEnv(t, func(c *Config) { block.Store, c.Store = c.Store, block })
	resume := sync.OnceFunc(func() { close(block.resume) })
	defer resume()
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "build"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("request %v, %v", got, err)
	}
	e.allowSize(t, run)
	select {
	case <-block.reached:
	case <-time.After(waitTimeout):
		t.Fatal("size change did not reach completion")
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	hold := entry.releaseHoldLocked()
	e.sched.mu.Unlock()
	if hold == "" || !e.sched.sizeReserved(cid, 0) {
		t.Fatal("the release or memory reservation ended before the change committed")
	}
	e.sched.capacityGate <- struct{}{}
	claimed := e.sched.claimedMemory(ctx)
	<-e.sched.capacityGate
	if want := uint64(sr.HostMemory(4<<30)) - e.sched.vmMemoryUse(ctx)[cid]; claimed != want {
		t.Fatalf("while committing: %d bytes reserved, want %d", claimed, want)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if release, err := e.sched.HoldRunAwake(canceled, run); err == nil {
		release()
		t.Fatal("a new wake entered before the change committed")
	}
	resume()
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("after commit: %v", op)
	}
	release, err := e.sched.HoldRunAwake(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestSizeWakeReservesItsStandingLimitOnce(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t)
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	limit := uint64(sr.HostMemory(4 << 30))
	e.sched.setSizeClaim(cid, int64(limit))
	sr.memMu.Lock()
	delete(sr.vm, cid)
	sr.memMu.Unlock()
	available := memoryFloor(sr.hostTotal()) + limit
	sr.setAvailable(available - 1)
	if release, err := e.sched.reserveBoot(ctx, run, cid); err == nil {
		release()
		t.Fatal("a sized VM woke with a byte missing")
	}
	sr.setAvailable(available)
	release, err := e.sched.reserveBoot(ctx, run, cid)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	e.sched.capacityGate <- struct{}{}
	claimed := e.sched.claimedMemory(ctx)
	<-e.sched.capacityGate
	if claimed != limit {
		t.Fatalf("wake claims %d bytes, want %d", claimed, limit)
	}
}
