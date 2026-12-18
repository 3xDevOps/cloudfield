package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type scopedVMs struct{ *haltRuntime }

func (scopedVMs) SessionVMs() {}

// newScopedStopEnv's session VMs fall asleep at once, stay paused in
// memory for unloadAfter and are scoped.
func newScopedStopEnv(t *testing.T, unloadAfter time.Duration, opts ...func(*Config)) (*testEnv, *haltRuntime, runtime.ID) {
	t.Helper()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return scopedVMs{hr}
	}, append([]func(*Config){func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.ScopedSessions = time.Nanosecond, unloadAfter, true
	}}, opts...)...)
	return e, hr, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
}

func TestAScopedVMIsStoppedAtItsMarkAndWakesFromItsDisk(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, 200*time.Millisecond)
	run := e.runOf(t, cid)
	sub := e.subscribe(t)
	e.sleepRun(t, run)
	if !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatal("the idle VM was not paused in memory first")
	}
	waitFor(t, "the paused VM stopped", func() bool {
		e.sched.sleepIdle(t.Context())
		state := e.sched.Sleep(run)
		return state.AsleepSince != nil && !state.Saved && !state.InMemory && containerState(e.container(t, run)) == "stopped"
	})
	if hr.saveCount() != 0 || hr.isSaved(cid) {
		t.Fatalf("%d saves, saved %v; want no memory written", hr.saveCount(), hr.isSaved(cid))
	}
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if strings.HasPrefix(msg, "Stopped this idle session's VM and kept its disks") {
			break
		}
	}
	e.prompt(t, e.sched, run, "after the stop")
	if n := len(hr.all()); n != 2 {
		t.Fatalf("agents after the wake = %d, want a second one started from the disks", n)
	}
	waitItems(t, e.sched, run, "a turn after the wake", turnEnded("end_turn", 2))
}

func TestAScopedVMStaysPausedWhereAStopWouldLoseSomething(t *testing.T) {
	t.Parallel()
	for name, card := range map[string]bool{"a request waits for an answer": true, "the agent resumes no conversation": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, hr, cid := newScopedStopEnv(t, time.Nanosecond, func(cfg *Config) { cfg.sleepAnyAgent = card })
			run := e.runOf(t, cid)
			e.sleepRun(t, run)
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			if card {
				if e.sched.staysPausedLocked(entry) {
					t.Error("the session would stay paused with no request open")
				}
				entry.pendingInputs = []domain.RunInputRequest{{}}
			}
			e.sched.mu.Unlock()
			if err := e.sched.unloadIdle(t.Context(), entry); err != errStayAwake {
				t.Fatalf("unloadIdle = %v, want the VM left as it is", err)
			}
			if !hr.Halted(t.Context(), cid) || hr.saveCount() != 0 {
				t.Fatalf("halted %v after %d saves; want the VM paused in memory", hr.Halted(t.Context(), cid), hr.saveCount())
			}
			if state := e.sched.Sleep(run); !state.InMemory {
				t.Fatalf("the session reads %+v, want it in memory", state)
			}
		})
	}
}
