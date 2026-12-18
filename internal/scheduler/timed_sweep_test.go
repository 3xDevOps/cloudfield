package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
)

// countedVMs is a VM runtime the CPU watch can read. The tests write the
// watch's readings themselves.
type countedVMs struct{ *memoryRuntime }

func (countedVMs) CPUUse(context.Context) (map[runtime.ID]sysstats.CgroupCPUStat, error) {
	return nil, nil
}

// countedEnv is an env of VMs the CPU watch can read, whose finished
// sessions are released after an hour and whose unused ones after unused.
func countedEnv(t *testing.T, p *proofs, unused time.Duration) *testEnv {
	t.Helper()
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return countedVMs{mr} }, func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
		cfg.RunReleaseAfter = unused
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof, cfg.ReturnProof = p, p
	})
	return e
}

// finishedAwake launches a session and makes it one whose agent reported
// finished ago and that nobody used since, its sandbox awake.
func (e *testEnv) finishedAwake(t *testing.T, ago time.Duration) domain.RunID {
	t.Helper()
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	at := time.Now().UTC().Add(-ago)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	entry.activity = domain.ActivityFinished
	entry.timed = timedClock{Finished: at}
	entry.lastUsed = at
	if entry.agentSessionID == "" {
		entry.agentSessionID = "conversation-1"
	}
	e.sched.mu.Unlock()
	return run
}

// busyMinute makes the CPU watch's readings of run's VM a last minute with
// 20 s of CPU used and 20 s waited for.
func (e *testEnv) busyMinute(t *testing.T, run domain.RunID) {
	t.Helper()
	cid := e.cid(t, run)
	now := time.Now()
	none, waited := 0.0, 20e6
	e.sched.vmCPU.mu.Lock()
	defer e.sched.vmCPU.mu.Unlock()
	if e.sched.vmCPU.rings == nil {
		e.sched.vmCPU.rings = make(map[runtime.ID][]cpuReading)
	}
	e.sched.vmCPU.rings[cid] = []cpuReading{
		{at: now.Add(-time.Minute), use: sysstats.CgroupCPUStat{PressureSomeUsec: &none}},
		{at: now, use: sysstats.CgroupCPUStat{UsageUsec: 20e6, PressureSomeUsec: &waited}},
	}
}

// Work holds off the timed release and never the release of a session
// nobody used: a guest busy at every pass, or bytes on a connection before
// every pass, leave the last use where it was.
func TestWorkAtEveryPassDoesNotKeepAnUnusedSandbox(t *testing.T) {
	t.Parallel()
	for name, work := range map[string]func(*testing.T, *testEnv, domain.RunID){
		"a busy guest":          func(t *testing.T, e *testEnv, run domain.RunID) { e.busyMinute(t, run) },
		"bytes on a connection": func(_ *testing.T, e *testEnv, run domain.RunID) { e.sched.NoteWork(run) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := countedEnv(t, &proofs{}, 48*time.Hour)
			run := e.finishedAwake(t, 49*time.Hour)
			used := lastUsedOf(e.sched, run)
			for range 3 {
				work(t, e, run)
				e.sched.releaseIdle(t.Context())
			}
			waitFor(t, "the release of the unused session to begin", func() bool {
				state := e.sched.Sandbox(run).State
				if state == protocol.SandboxReleasing || state == protocol.SandboxNone {
					return true
				}
				work(t, e, run)
				e.sched.releaseIdle(t.Context())
				return false
			})
			if got := lastUsedOf(e.sched, run); !got.Equal(used) {
				t.Fatalf("work moved the last use from %s to %s", used, got)
			}
		})
	}
}

// A VM that worked in its last minute and is quiet for the second the sleep
// check samples falls asleep with that work recorded, so a report an hour
// old does not release it at the next pass.
func TestWorkInTheMinuteBeforeASleepHoldsATimedRelease(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := countedEnv(t, p, 0)
	run := e.finishedAwake(t, 2*time.Hour)
	e.busyMinute(t, run)
	before := time.Now().UTC()
	e.sleepRun(t, run)
	entry := e.entryOf(run)
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
	for range 3 {
		e.sched.releaseIdle(t.Context())
	}
	e.sched.mu.Lock()
	work, due, releasing := entry.timed.Work, entry.timed.Due, entry.end != nil || entry.endDone != nil
	e.sched.mu.Unlock()
	if state := e.sched.Sandbox(run).State; releasing || state == protocol.SandboxReleasing || state == protocol.SandboxNone || p.asked() != 0 {
		t.Fatalf("the sandbox is %s, release recorded %v, proof asked %d times; want it kept an hour past its last work", state, releasing, p.asked())
	}
	if work.Before(before) || due.Before(before.Add(time.Hour)) {
		t.Fatalf("last work %s, due %s; want the work of its last minute, since %s, and an hour more", work, due, before)
	}
}
