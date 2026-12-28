package scheduler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type residentVM struct {
	scopedVMs
	offline, pending, loseResume, loseReply atomic.Bool
}

func (*residentVM) WarmWakeOnly(runtime.ID) bool { return true }

func (r *residentVM) Inspect(ctx context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	if r.offline.Load() {
		return runtime.ContainerInfo{}, errors.New("worker offline")
	}
	return r.haltRuntime.Inspect(ctx, id)
}

func (r *residentVM) Halt(ctx context.Context, id runtime.ID) error {
	if err := r.haltRuntime.Halt(ctx, id); err != nil {
		return err
	}
	if r.pending.Load() {
		return runtime.ErrHaltPending
	}
	return nil
}

func (r *residentVM) Unhalt(ctx context.Context, id runtime.ID) error {
	if r.loseResume.Swap(false) {
		return runtime.ErrHaltPending
	}
	r.pending.Store(false)
	err := r.haltRuntime.Unhalt(ctx, id)
	if err == nil && r.loseReply.Swap(false) {
		return runtime.ErrHaltPending
	}
	return err
}

func newResidentVM(t *testing.T, task string, paused *atomic.Bool) (*testEnv, *residentVM, runtime.ID) {
	t.Helper()
	var vm *residentVM
	e, mr := newMemoryEnvWith(t, func(m *memoryRuntime) runtime.Runtime {
		vm = &residentVM{scopedVMs: scopedVMs{&haltRuntime{memoryRuntime: m}}}
		return vm
	}, func(cfg *Config) {
		withHolds(cfg)
		cfg.ScopedSessions, cfg.VMSleepAfter, cfg.VMUnloadAfter = true, time.Nanosecond, time.Hour
		if paused != nil {
			cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
		}
	})
	return e, vm, e.launchVM(t, mr, task, 1<<30)
}

func TestWorkerSleepPastUnload(t *testing.T) {
	t.Parallel()
	e, vm, cid := newResidentVM(t, "say pong", nil)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	s := e.sched
	s.mu.Lock()
	entry := s.runs[run]
	entry.asleepSince = time.Now().Add(-2 * time.Hour)
	s.mu.Unlock()
	if err := s.unloadIdle(t.Context(), entry); !errors.Is(err, errStayAwake) || !vm.Halted(t.Context(), cid) {
		t.Fatalf("worker left memory at unload: %v", err)
	}
	e.prompt(t, s, run, "after the mark")
	waitItems(t, s, run, "turn after the mark", turnEnded("end_turn", 2))
	if vm.unhalts.Load() != 1 || vm.restores != 0 {
		t.Fatal("the wake did not resume in place")
	}
}

func TestWorkerSleepOperatorPending(t *testing.T) {
	t.Parallel()
	var paused atomic.Bool
	e, vm, cid := newResidentVM(t, acpmock.PromptWait, &paused)
	s := e.sched
	recovered(s)
	run := e.runOf(t, cid)
	agent := s.acp.session(run)
	vm.pending.Store(true)
	paused.Store(true)
	if err := s.SleepForOperator(t.Context()); !errors.Is(err, runtime.ErrHaltPending) {
		t.Fatalf("compute pause: %v", err)
	}
	if !s.Sleep(run).InMemory || !vm.Halted(t.Context(), cid) {
		t.Fatal("the paused worker was recorded awake")
	}
	paused.Store(false)
	if err := s.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if vm.pending.Load() || vm.Halted(t.Context(), cid) || s.acp.session(run) != agent || !agent.State().TurnInFlight {
		t.Fatal("the original turn did not resume")
	}
}

func TestWorkerSleepRestartBeforeLink(t *testing.T) {
	t.Parallel()
	e, vm, cid := newResidentVM(t, "say pong", nil)
	run := e.runOf(t, cid)
	vm.pending.Store(true)
	e.sleepRun(t, run)
	s := e.restartAfter(t, func() { vm.offline.Store(true) })
	vm.offline.Store(false)
	if err := s.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if vm.pending.Load() || vm.Halted(t.Context(), cid) || vm.unhalts.Load() != 1 || vm.restores != 0 {
		t.Fatal("restart bypassed the pending pause")
	}
	e.prompt(t, s, run, "after reconnect")
	waitItems(t, s, run, "turn after reconnect", turnEnded("end_turn", 2))
}

func TestWorkerSleepDuringTurn(t *testing.T) {
	for _, name := range []string{"pause", "resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, vm, cid := newResidentVM(t, "say pong", nil)
			run := e.runOf(t, cid)
			s := e.sched
			agent := s.acp.session(run)
			vm.beforeHalt = func() error {
				_, err := agent.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, false, nil)
				return err
			}
			vm.pending.Store(name == "pause")
			vm.loseResume.Store(name == "resume")
			s.mu.Lock()
			entry := s.runs[run]
			s.mu.Unlock()
			if err := s.sleepLive(t.Context(), entry); !errors.Is(err, runtime.ErrHaltPending) {
				t.Fatalf("pause during turn: %v", err)
			}
			waitFor(t, "the racing turn resumed automatically", func() bool {
				return s.Sleep(run).AsleepSince == nil && !vm.Halted(t.Context(), cid) && agent.State().TurnInFlight
			})
		})
	}
}

func TestWorkerSleepLostTakeUpResume(t *testing.T) {
	t.Parallel()
	e, vm, cid := newResidentVM(t, "say pong", nil)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	s := e.restartAfter(t, func() { vm.loseReply.Store(true) })
	waitFor(t, "the worker to resume during take-up", func() bool { return !vm.loseReply.Load() })
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	if err := entry.lockLifecycle(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	counted := entry.sleepingButRunningLocked()
	s.mu.Unlock()
	if !counted || vm.Halted(t.Context(), cid) {
		t.Fatal("the running worker was omitted from the awake limit")
	}
}

func TestWorkerSleepPendingTakeUpPause(t *testing.T) {
	t.Parallel()
	e, vm, cid := newResidentVM(t, "say pong", nil)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	ready := make(chan struct{})
	var s *Scheduler
	s = e.restartAfter(t, func() {
		vm.beforeHalt = func() error {
			<-ready
			agent := s.acp.session(run)
			if agent == nil {
				return errors.New("agent did not reconnect")
			}
			vm.pending.Store(true)
			_, err := agent.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, false, nil)
			return err
		}
	})
	close(ready)
	waitFor(t, "the recovered turn to resume automatically", func() bool {
		agent := s.acp.session(run)
		return vm.unhalts.Load() >= 2 && s.Sleep(run).AsleepSince == nil && !vm.Halted(t.Context(), cid) && agent != nil && agent.State().TurnInFlight
	})
}

func TestWorkerSleepOperatorHold(t *testing.T) {
	for _, name := range []string{"pause", "resume", "restart", "unheld"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			e, vm, cid := newResidentVM(t, "say pong", nil)
			run := e.runOf(t, cid)
			s := e.sched
			recovered(s)
			vm.beforeHalt = func() error {
				if vm.offline.Load() {
					return runtime.ErrHaltPending
				}
				return nil
			}
			if name == "resume" || name == "unheld" {
				e.sleepRun(t, run)
				if name == "unheld" {
					s = e.restartAfter(t, func() { vm.loseResume.Store(true) })
					waitFor(t, "the take-up to attempt a resume", func() bool { return !vm.loseResume.Load() })
				}
				vm.loseReply.Store(true)
				if err := s.WakeRun(ctx, run, e.member.ID); !errors.Is(err, runtime.ErrHaltPending) {
					t.Fatalf("lost resume: %v", err)
				}
				vm.offline.Store(true)
			} else {
				vm.offline.Store(true)
				e.sleepRun(t, run)
				if name == "restart" {
					s = e.restartACP(t)
				}
			}
			if vm.Halted(ctx, cid) {
				t.Fatal("expected a running guest before the hold")
			}
			if err := s.HoldForOperator(ctx, run, store.HoldProvider, "test hold"); !errors.Is(err, ErrHoldNotFrozen) {
				t.Errorf("hold while disconnected: %v", err)
			}
			vm.offline.Store(false)
			s.enforceOperatorHolds(ctx)
			if !vm.Halted(ctx, cid) {
				t.Fatal("hold did not pause the worker on reconnect")
			}
			if err := s.FreezeHeld(ctx, run); err != nil {
				t.Fatal(err)
			}
		})
	}
}
