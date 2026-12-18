package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// passingFacts are the facts of a finished session that sleeps an hour past
// its report, with all six conditions true.
func passingFacts(base time.Time) timedFacts {
	return timedFacts{
		after: time.Hour, base: base,
		live: true, interactive: true, activity: domain.ActivityFinished,
		asleep: true, conversation: true, proof: true, returns: true,
	}
}

func TestATimedReleaseNeedsAllSixConditionsAtOneCheck(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	base := now.Add(-time.Hour)
	if due, hold := judgeTimed(passingFacts(base), now); !due.Equal(now) || hold != "" {
		t.Fatalf("all six true: due %s, held by %q; want due now and nothing holding", due, hold)
	}
	if due, hold := judgeTimed(passingFacts(base), now.Add(-time.Second)); !due.Equal(now) || hold != "" {
		t.Fatalf("a second early: due %s, held by %q; want the same time and no hold before it", due, hold)
	}
	for want, change := range map[string]func(*timedFacts){
		"F1: a Background session":             func(f *timedFacts) { f.interactive = false },
		"F1: a spare session":                  func(f *timedFacts) { f.spare = true },
		"F1: a person paused the session":      func(f *timedFacts) { f.personPaused = true },
		"F3: the sandbox is awake":             func(f *timedFacts) { f.asleep = false },
		"F3: an operation in flight":           func(f *timedFacts) { f.change = "an operation in flight" },
		"F3: a request waits for a person":     func(f *timedFacts) { f.requests = 1 },
		"F4: no recorded conversation":         func(f *timedFacts) { f.conversation = false },
		"F4: an Isolated session":              func(f *timedFacts) { f.isolated = true },
		"F5: this server cannot prove":         func(f *timedFacts) { f.proof = false },
		"F6: the sandbox's last wake failed":   func(f *timedFacts) { f.latch = "the sandbox's last wake failed" },
		"F6: this server cannot tell that a r": func(f *timedFacts) { f.returns = false },
	} {
		f := passingFacts(base)
		change(&f)
		if due, hold := judgeTimed(f, now); !due.Equal(now) || !strings.HasPrefix(hold, want) {
			t.Errorf("due %s, held by %q; want due now and held by %q", due, hold, want)
		}
	}
	for name, change := range map[string]func(*timedFacts){
		"the rule is off":         func(f *timedFacts) { f.after = 0 },
		"the session is not open": func(f *timedFacts) { f.live = false },
		"the agent only answered": func(f *timedFacts) { f.activity = domain.ActivityAnswered },
		"the agent waits":         func(f *timedFacts) { f.activity = domain.ActivityWaiting },
		"the session needs you":   func(f *timedFacts) { f.activity = domain.ActivityNeedsYou },
		"the session failed":      func(f *timedFacts) { f.activity = domain.ActivityFailed },
	} {
		f := passingFacts(base)
		change(&f)
		if due, hold := judgeTimed(f, now); !due.IsZero() || hold != "" {
			t.Errorf("%s: due %s, held by %q; want no time at all", name, due, hold)
		}
	}
}

func TestARestartKeepsAStoredClock(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	finished, used, slept := now.Add(-50*time.Minute), now.Add(-40*time.Minute), now.Add(-35*time.Minute)
	open := &domain.Run{Status: domain.RunNeedsAttention, Activity: domain.ActivityFinished}
	stored := timedClock{Finished: finished, Used: used, Due: used.Add(time.Hour), Rule: timedFinished}

	if got := seedTimed(true, open, sidecar{Timed: stored, AsleepSince: &slept}, now, 30*time.Second); got != stored {
		t.Errorf("asleep at the stop: clock %+v, want the stored %+v", got, stored)
	}
	awake := seedTimed(true, open, sidecar{Timed: stored}, now, 30*time.Second)
	if want := used.Add(30 * time.Second); !awake.Work.Equal(want) || !awake.Finished.Equal(finished) {
		t.Errorf("awake at the stop: clock %+v, want its last work one pass after its last use, %s", awake, want)
	}
	if got := seedTimed(true, open, sidecar{}, now, 30*time.Second); !got.Finished.Equal(now) {
		t.Errorf("no stored clock: %+v, want it to start now", got)
	}
	if got := seedTimed(false, open, sidecar{Timed: stored}, now, 30*time.Second); got != (timedClock{}) {
		t.Errorf("with no timed release set: clock %+v, want none", got)
	}
	working := &domain.Run{Status: domain.RunRunning, Activity: domain.ActivityWorking}
	if got := seedTimed(true, working, sidecar{Timed: stored}, now, 30*time.Second); got != (timedClock{}) {
		t.Errorf("a working session: clock %+v, want none", got)
	}
}

// proofs is a WorkProof and a ReturnProof that answer err and returnErr,
// and count the sandboxes asked about.
type proofs struct {
	mu        sync.Mutex
	err       error
	returnErr error
	proved    []runtime.ID
}

func (p *proofs) Prove(_ context.Context, _ domain.RunID, sandbox runtime.ID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.proved = append(p.proved, sandbox)
	return p.err
}

func (p *proofs) ReturnWaits(context.Context, domain.RunID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.returnErr
}

func (p *proofs) asked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.proved)
}

// timedEnv is an env whose finished sessions are released after an hour,
// with proofs wired unless bare.
func timedEnv(t *testing.T, p *proofs) *testEnv {
	t.Helper()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true
		cfg.RunReleaseAfter = 0
		cfg.FinishedReleaseAfter = time.Hour
		if p != nil {
			cfg.WorkProof, cfg.ReturnProof = p, p
		}
	})
	return e
}

// finishedAsleep launches a session, puts it to sleep, and makes it one
// whose agent reported finished ago and that nobody used since.
func (e *testEnv) finishedAsleep(t *testing.T, ago time.Duration) domain.RunID {
	t.Helper()
	run := e.asleepACP(t)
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

func (e *testEnv) timedHold(run domain.RunID) string {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run].timedHold
}

func TestAFinishedSessionIsReleasedOnceItsHourPassed(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	early := e.finishedAsleep(t, 59*time.Minute)
	e.sched.releaseIdle(t.Context())
	if state := e.sched.Sandbox(early).State; state == protocol.SandboxReleasing || state == protocol.SandboxNone {
		t.Fatalf("a sandbox a minute before its hour is %s; want it kept", state)
	}
	if due := e.entryOf(early).timed.Due; due.IsZero() {
		t.Fatal("the check before the hour stored no time for the release")
	}

	run := e.finishedAsleep(t, 61*time.Minute)
	sub := e.subscribe(t)
	e.releasePasses(t, run)
	e.waitReleased(t, run)
	if p.asked() != 1 {
		t.Fatalf("the release asked for proof of %d sandboxes, want the one it removed", p.asked())
	}
	if msg := releasedNote(t, sub, run).Payload.(events.TimelinePayload).Message; !strings.Contains(msg, timedFinishedReason) {
		t.Fatalf("release note %q; want it to say %q", msg, timedFinishedReason)
	}
}

func TestATimedReleaseWithNoProofWiredHolds(t *testing.T) {
	t.Parallel()
	e := timedEnv(t, nil)
	run := e.finishedAsleep(t, 2*time.Hour)
	e.sched.releaseIdle(t.Context())
	if state := e.sched.Sandbox(run).State; state == protocol.SandboxReleasing || state == protocol.SandboxNone {
		t.Fatalf("with no proof wired the sandbox is %s; want it kept", state)
	}
	if hold := e.timedHold(run); !strings.HasPrefix(hold, "F5: ") {
		t.Fatalf("held by %q, want F5", hold)
	}
}

func TestATimedReleaseHoldsWhenAReturnMayNotWork(t *testing.T) {
	t.Parallel()
	p := &proofs{returnErr: errors.New("a refused start is dropped")}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	e.sched.releaseIdle(t.Context())
	if hold := e.timedHold(run); hold != "F6: a refused start is dropped" || p.asked() != 0 {
		t.Fatalf("held by %q after %d proofs; want F6 and no release begun", hold, p.asked())
	}
}

func TestATimedReleaseWhoseWorkIsNotProvenKeepsTheSandbox(t *testing.T) {
	t.Parallel()
	p := &proofs{err: errors.New("one tree has no copy")}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	cid := e.cid(t, run)
	waitFor(t, "the release to ask for proof and be taken back", func() bool {
		e.sched.releaseIdle(t.Context())
		return p.asked() == 1 && e.timedHold(run) == "F5: one tree has no copy"
	})
	waitFor(t, "the release to let go of the session", func() bool {
		entry := e.entryOf(run)
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.end == nil && entry.endDone == nil && !entry.finalizing
	})
	entry := e.entryOf(run)
	e.sched.mu.Lock()
	kept, asleep, retry := entry.containerID == cid && !entry.gone, !entry.asleepSince.IsZero(), entry.timed.Retry
	e.sched.mu.Unlock()
	if !kept || !asleep || e.rt.byName(string(run)) == nil || time.Until(retry) < 50*time.Minute {
		t.Fatalf("kept %v, asleep %v, retry at %s; want the sandbox kept asleep and the next try in an hour", kept, asleep, retry)
	}
	e.sched.releaseIdle(t.Context())
	if p.asked() != 1 {
		t.Fatalf("asked for proof %d times, want no second try before the hour", p.asked())
	}
}

func TestBytesOnAForwardedPortHoldATimedReleaseAndAreNoUse(t *testing.T) {
	t.Parallel()
	e := timedEnv(t, &proofs{})
	run := e.finishedAsleep(t, 2*time.Hour)
	used := lastUsedOf(e.sched, run)
	e.sched.NoteWork(run)
	e.sched.releaseIdle(t.Context())
	if state := e.sched.Sandbox(run).State; state == protocol.SandboxReleasing || state == protocol.SandboxNone {
		t.Fatalf("after bytes on a port the sandbox is %s; want it kept", state)
	}
	if got := lastUsedOf(e.sched, run); !got.Equal(used) {
		t.Fatalf("bytes on a port moved the last use from %s to %s", used, got)
	}
	if due := e.entryOf(run).timed.Due; time.Until(due) < 59*time.Minute {
		t.Fatalf("the release is due at %s; want an hour after the bytes", due)
	}
}
