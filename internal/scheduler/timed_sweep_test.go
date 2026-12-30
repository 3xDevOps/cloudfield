package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

// countedVMs is a VM runtime the CPU watch can read. The tests write the
// watch's readings themselves.
type countedVMs struct{ *memoryRuntime }

func (countedVMs) CPUUse(context.Context) (map[runtime.ID]sysstats.CgroupCPUStat, error) {
	return nil, nil
}

// countedEnv is an env of VMs the CPU watch can read, whose finished
// sessions are released after an hour and whose unused ones after unused.
func countedEnv(t *testing.T, p *proofs, unused time.Duration) (*testEnv, *memoryRuntime) {
	t.Helper()
	return newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return countedVMs{mr} }, func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
		cfg.RunReleaseAfter = unused
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof, cfg.ReturnProof = p, p
	})
}

// finishedSince makes run a session whose agent reported finished at at
// and that nobody used since. It leaves a clock that is running alone, and
// starts it again after a late change of the agent's state stopped it.
func (e *testEnv) finishedSince(run domain.RunID, at time.Time) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	if entry.activity == domain.ActivityFinished && !entry.timed.Finished.IsZero() {
		return
	}
	entry.activity = domain.ActivityFinished
	entry.timed = timedClock{Finished: at}
	entry.lastUsed = at
	if entry.agentSessionID == "" {
		entry.agentSessionID = "conversation-1"
	}
}

// minute makes the CPU watch's readings of VM cid a last minute with used
// and waited seconds of CPU.
func (e *testEnv) minute(cid runtime.ID, used uint64, waited float64) {
	now := time.Now()
	none := 0.0
	waited *= 1e6
	e.sched.vmCPU.mu.Lock()
	defer e.sched.vmCPU.mu.Unlock()
	if e.sched.vmCPU.rings == nil {
		e.sched.vmCPU.rings = make(map[runtime.ID][]cpuReading)
	}
	e.sched.vmCPU.rings[cid] = []cpuReading{
		{at: now.Add(-time.Minute), use: sysstats.CgroupCPUStat{PressureSomeUsec: &none}},
		{at: now, use: sysstats.CgroupCPUStat{UsageUsec: used * 1e6, PressureSomeUsec: &waited}},
	}
}

func (e *testEnv) lastWork(run domain.RunID) time.Time {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run].timed.Work
}

// Work holds off the timed release and never the release of a session
// nobody used: a guest busy at every pass, or bytes on a connection before
// every pass, leave the last use where it was.
func TestWorkAtEveryPassDoesNotKeepAnUnusedSandbox(t *testing.T) {
	t.Parallel()
	for name, bytes := range map[string]bool{"a busy guest": false, "bytes on a connection": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, mr := countedEnv(t, &proofs{}, 48*time.Hour)
			cid := e.launchVM(t, mr, "say pong", 1<<30)
			run := e.runOf(t, cid)
			at := time.Now().UTC().Add(-49 * time.Hour)
			// One pass with its work: the guest's CPU, which the pass reads,
			// or bytes with an idle guest, so that the pass adds no work of
			// its own.
			pass := func() (before, noted time.Time) {
				e.finishedSince(run, at)
				before = time.Now().UTC()
				if bytes {
					e.minute(cid, 1, 0)
					e.sched.NoteWork(run)
				} else {
					e.minute(cid, 20, 20)
				}
				noted = e.lastWork(run)
				e.sched.releaseIdle(t.Context())
				return before, noted
			}
			before, noted := pass()
			switch work := e.lastWork(run); {
			case bytes && (noted.Before(before) || !work.Equal(noted)):
				t.Fatalf("last work %s after the bytes and %s after the pass, want both the bytes', since %s", noted, work, before)
			case !bytes && (!noted.IsZero() || work.Before(before)):
				t.Fatalf("last work %s before the pass and %s after it, want none and then the pass's reading, since %s", noted, work, before)
			}
			waitFor(t, "the release of the unused session to begin", func() bool {
				state := e.sched.Sandbox(run).State
				if state == protocol.SandboxReleasing || state == protocol.SandboxNone {
					return true
				}
				pass()
				return false
			})
			if used := lastUsedOf(e.sched, run); !used.Equal(at) {
				t.Fatalf("work moved the last use from %s to %s", at, used)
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
	e, mr := countedEnv(t, p, 0)
	cid := e.launchVM(t, mr, "say pong", 1<<30)
	run := e.runOf(t, cid)
	entry := e.entryOf(run)
	at := time.Now().UTC().Add(-2 * time.Hour)
	before := time.Now().UTC()
	waitFor(t, "the session asleep", func() bool {
		e.finishedSince(run, at)
		e.minute(cid, 20, 20)
		e.sched.sleepIdle(t.Context())
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return !entry.asleepSince.IsZero() && !entry.sleeping
	})
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
	for range 3 {
		e.sched.releaseIdle(t.Context())
	}
	e.sched.mu.Lock()
	work, due, finished := entry.timed.Work, entry.timed.Due, entry.timed.Finished
	releasing := entry.end != nil || entry.endDone != nil
	e.sched.mu.Unlock()
	if !finished.Equal(at) {
		t.Fatalf("the session's clock counts from %s, want the report at %s", finished, at)
	}
	if state := e.sched.Sandbox(run).State; releasing || state == protocol.SandboxReleasing || state == protocol.SandboxNone || p.asked() != 0 {
		t.Fatalf("the sandbox is %s, release recorded %v, proof asked %d times; want it kept an hour past its last work", state, releasing, p.asked())
	}
	if work.Before(before) || due.Before(before.Add(time.Hour)) {
		t.Fatalf("last work %s, due %s; want the work of its last minute, since %s, and an hour more", work, due, before)
	}
}

func TestTimedReleaseLogsReadFailuresBeforeItsFirstDeadline(t *testing.T) {
	logs := captureLog(t)
	e := timedEnv(t, &proofs{})
	run := e.finishedAsleep(t, 2*time.Hour)
	entry := e.entryOf(run)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	for _, ctx := range []context.Context{canceled, canceled, expired} {
		if e.sched.tryTimedRelease(ctx, entry, time.Now().UTC()) || !e.timedDue(entry).IsZero() {
			t.Fatal("a failed read started a release or set a deadline")
		}
	}
	warnings := logs.of("scheduler: timed release", run)
	if len(warnings) != 2 {
		t.Fatalf("got %d warnings, want one for each distinct read error", len(warnings))
	}
	for i, err := range []error{context.Canceled, context.DeadlineExceeded} {
		if !strings.Contains(warnings[i], " level=WARN ") || !strings.Contains(warnings[i], " reason=") || !strings.Contains(warnings[i], err.Error()) {
			t.Fatalf("warning %d did not report %v", i, err)
		}
	}
	if len(logs.of("scheduler: timed release held", run)) != 0 {
		t.Fatal("a failed read logged a hold without a deadline")
	}
}
