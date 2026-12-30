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
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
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
		"F1: a Background session":              func(f *timedFacts) { f.interactive = false },
		"F1: a spare session":                   func(f *timedFacts) { f.spare = true },
		"F1: a person paused the session":       func(f *timedFacts) { f.personPaused = true },
		"F3: the sandbox is awake":              func(f *timedFacts) { f.asleep = false },
		"F3: an operation in flight":            func(f *timedFacts) { f.change = "an operation in flight" },
		"F3: a request waits for a person":      func(f *timedFacts) { f.request = true },
		"F4: no recorded conversation":          func(f *timedFacts) { f.conversation = false },
		"F4: an Isolated session":               func(f *timedFacts) { f.isolated = true },
		"F5: this server cannot prove":          func(f *timedFacts) { f.proof = false },
		"F5: the sandbox is on another machine": func(f *timedFacts) { f.remote = true },
		"F6: the sandbox's last wake failed":    func(f *timedFacts) { f.latch = "the sandbox's last wake failed" },
		"F6: this server cannot tell that a r":  func(f *timedFacts) { f.returns = false },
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
	// Awake at the stop: what it did after its record was last written is
	// not known, so its last work reads one pass after that write, however
	// long before it the last use was.
	written := stored
	written.Seen = now.Add(-2 * time.Minute)
	awake := seedTimed(true, open, sidecar{Timed: written}, now, 30*time.Second)
	if want := written.Seen.Add(30 * time.Second); !awake.Work.Equal(want) || !awake.Finished.Equal(finished) || !awake.Used.Equal(used) || !awake.Seen.IsZero() {
		t.Errorf("awake at the stop: clock %+v, want its last work one pass after its record was written, %s", awake, want)
	}
	written.Work = now.Add(-time.Minute)
	if got := seedTimed(true, open, sidecar{Timed: written}, now, 30*time.Second); !got.Work.Equal(written.Work) {
		t.Errorf("awake at the stop with later work recorded: last work %s, want the recorded %s", got.Work, written.Work)
	}
	if got := seedTimed(true, open, sidecar{Timed: stored}, now, 30*time.Second); !got.Work.Equal(now) {
		t.Errorf("awake at the stop with no time of writing: last work %s, want now", got.Work)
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
	during    func()
}

func (p *proofs) Prove(_ context.Context, _ domain.RunID, sandbox runtime.ID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.during != nil {
		p.during()
	}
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

func TestTimedReleaseHonorsASavedRequestAfterRestart(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, _, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)
	// sleepRun can return while sleepLive still holds the lock saveCandidate tries.
	sleeper := e.entryOf(run)
	if err := sleeper.lockLifecycle(t.Context()); err != nil {
		t.Fatal(err)
	}
	sleeper.lifecycleMu.Unlock()
	candidates := e.sched.memoryCandidates(t.Context())
	if len(candidates) != 1 || !e.sched.saveCandidate(t.Context(), candidates[0], false) {
		t.Fatalf("the guard did not save the waiting session: %+v", candidates)
	}
	s := e.restartAfter(t, func() {
		sc, err := e.sched.readSidecar(run)
		if err != nil {
			t.Fatal(err)
		}
		// Recovery discards an input list it cannot match to this start.
		sc.InputStartedAt = nil
		if err := e.sched.writeSidecar(sc); err != nil {
			t.Fatal(err)
		}
	})
	if pending := s.ACPPending(run); len(pending) != 1 || pending[0].ID != request.ID {
		t.Fatalf("after restart got %v, want saved request %s", pending, request.ID)
	}
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	read, err := s.readTimed(t.Context(), entry)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	facts := s.timedFactsLocked(entry, read)
	s.mu.Unlock()
	now := time.Now()
	facts.activity, facts.after, facts.base = domain.ActivityFinished, time.Hour, now.Add(-2*time.Hour)
	if _, hold := judgeTimed(facts, now); hold != "F3: a request waits for a person" {
		t.Fatalf("timed release held by %q, want the saved request", hold)
	}
}

func TestAFinishedSessionIsReleasedOnceItsHourPassed(t *testing.T) {
	logs := captureLog(t)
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
	checkActionLog(t, logs, run, "scheduler: timed release done", "rule=finished", "kept=false")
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

func TestTimedReleaseChecksReturnAdmission(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true
		cfg.RunReleaseAfter = 0
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof = p
	})
	run := e.finishedAsleep(t, 2*time.Hour)
	e.sched.releaseIdle(t.Context())
	if hold := e.timedHold(run); !strings.HasPrefix(hold, "F6: ") || p.asked() != 0 {
		t.Fatalf("held by %q after %d proofs, want a wait for return admission", hold, p.asked())
	}
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})
	e.sched.mu.Lock()
	e.sched.runs[run].timedCheck = time.Time{}
	e.sched.mu.Unlock()
	e.releasePasses(t, run)
	e.waitReleased(t, run)
	if p.asked() != 1 {
		t.Fatalf("verified %d sandboxes, want one", p.asked())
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

func (e *testEnv) interruptedTimed(t *testing.T, run domain.RunID, step string) sidecar {
	t.Helper()
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	sc, seen := entry.sidecar(), sandboxInstance(entry)
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	// Recovery reads the activity and the last use from the session row.
	if _, err := e.db.UpdateRunStatus(t.Context(), run, domain.RunNeedsAttention, "done", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunsLastUsed(t.Context(), map[domain.RunID]time.Time{run: sc.Timed.Used}); err != nil {
		t.Fatal(err)
	}
	sc.Timed.Rule, sc.Timed.Due = timedFinished, sc.Timed.Finished.Add(e.cfg.FinishedReleaseAfter)
	sc.Ending = &endIntent{
		Kind: endKindReleasing, Prefix: "wip: ", Step: step, Reason: timedFinishedReason,
		Timed: &timedIntent{Rule: sc.Timed.Rule, Due: sc.Timed.Due, Sandbox: seen, Asleep: *sc.AsleepSince, Base: sc.Timed.Used},
	}
	return sc
}

// A timed release a restart cut short is checked again by the next server
// before it removes anything: it goes on only for the sandbox the check saw
// and with its work proven, and is taken back otherwise.
func TestARestartDuringATimedReleaseChecksAgainBeforeItRemovesAnything(t *testing.T) {
	logs := captureLog(t)
	for name, tc := range map[string]struct {
		proof    error
		restart  func(*Config, time.Time)
		sandbox  string
		step     string
		released bool
		asked    int
		hold     string
	}{
		"proven while saving":      {step: protocol.SandboxStepSave, released: true, asked: 1},
		"proven after the publish": {step: protocol.SandboxStepRemove, released: true, asked: 1},
		"not proven":               {step: protocol.SandboxStepSave, proof: errors.New("one tree has no copy"), asked: 1, hold: "F5: one tree has no copy"},
		"no proof on this server":  {step: protocol.SandboxStepSave, restart: func(c *Config, _ time.Time) { c.WorkProof = nil }, hold: "F5: this server cannot prove that the work is saved"},
		"timer disabled":           {step: protocol.SandboxStepSave, restart: func(c *Config, _ time.Time) { c.FinishedReleaseAfter = 0 }, asked: 1, hold: "F2: the session changed since its timed release was due"},
		"timer extended":           {step: protocol.SandboxStepRemove, restart: func(c *Config, _ time.Time) { c.FinishedReleaseAfter = 3 * time.Hour }, asked: 1, hold: "F2: the session changed since its timed release was due"},
		"clock moved back": {
			step: protocol.SandboxStepRemove, asked: 1, hold: "F2: the session changed since its timed release was due",
			restart: func(c *Config, due time.Time) { c.Now = func() time.Time { return due.Add(-10 * time.Minute) } },
		},
		"another sandbox": {step: protocol.SandboxStepRemove, sandbox: "another", hold: "F3: the sandbox ran since the check"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &proofs{err: tc.proof}
			e := timedEnv(t, p)
			ctx := t.Context()
			run := e.finishedAsleep(t, 2*time.Hour)
			sc := e.interruptedTimed(t, run, tc.step)
			if tc.restart != nil {
				tc.restart(&e.cfg, sc.Timed.Due)
			}
			if tc.sandbox != "" {
				sc.Ending.Timed.Sandbox = tc.sandbox
			}
			if err := e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			s2 := e.newScheduler(t, e.cfg.Runtime, newFakePTY())
			if err := s2.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			if got := s2.Sandbox(run); got.State != protocol.SandboxReleasing {
				t.Fatalf("sandbox after the restart = %+v; want the release waiting to go on", got)
			}
			s2.drainOne(ctx)
			if tc.released {
				waitFor(t, "the release to finish", func() bool { return s2.Sandbox(run).State == protocol.SandboxNone })
				if p.asked() != tc.asked || e.rt.byName(string(run)) != nil {
					t.Fatalf("asked for proof %d times, sandbox kept %v; want %d and the sandbox gone", p.asked(), e.rt.byName(string(run)) != nil, tc.asked)
				}
				return
			}
			waitFor(t, "the release to be taken back", func() bool {
				s2.mu.Lock()
				defer s2.mu.Unlock()
				entry := s2.runs[run]
				return entry != nil && entry.end == nil && entry.endDone == nil
			})
			s2.mu.Lock()
			hold := s2.runs[run].timedHold
			s2.mu.Unlock()
			if hold != tc.hold {
				t.Fatalf("held by %q, want %q", hold, tc.hold)
			}
			row, err := e.db.GetRun(ctx, run)
			if err != nil || !row.Status.Live() || row.SandboxReleasedAt != nil || e.rt.byName(string(run)) == nil || p.asked() != tc.asked {
				t.Fatalf("row %+v, %v, sandbox kept %v, proof asked %d times; want the session open with its sandbox and %d",
					row, err, e.rt.byName(string(run)) != nil, p.asked(), tc.asked)
			}
			if !s2.timedOn() {
				due := fmt.Sprintf(" due_unix=%d ", sc.Ending.Timed.Due.Unix())
				for _, what := range []string{"held", "off"} {
					lines := logs.of("scheduler: timed release "+what, run)
					if len(lines) != 1 || !strings.Contains(lines[0], " rule=finished ") || !strings.Contains(lines[0], due) {
						t.Fatalf("expected one %s record with the original rule and deadline", what)
					}
				}
			}
			minWait := 50 * time.Minute
			if strings.HasPrefix(tc.hold, "F2:") {
				minWait = 0
			}
			if left, err := s2.readSidecar(run); err != nil || left.Ending != nil || left.Timed.Retry.Sub(s2.cfg.Now()) < minWait {
				t.Fatalf("record: release %+v, next try %s, %v; want no release and a retry", left.Ending, left.Timed.Retry, err)
			}
		})
	}
}

// A release taken back because a person used the session while it ran
// starts the sandbox that person asked for.
func TestAUseDuringATimedReleaseTakesItBack(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	entry := e.entryOf(run)
	e.sched.mu.Lock()
	entry.end = &endIntent{Kind: endKindReleasing, StartAfter: true}
	entry.finalizing = true
	seen := timedIntent{Rule: timedFinished, Sandbox: sandboxInstance(entry), Asleep: entry.asleepSince}
	cid := entry.containerID
	e.sched.mu.Unlock()
	ok, startAfter := e.sched.proveTimed(t.Context(), entry, seen, cid, true, nil)
	e.sched.mu.Lock()
	taken := entry.end == nil && !entry.finalizing
	e.sched.mu.Unlock()
	if ok || !startAfter || !taken || p.asked() != 0 || e.timedHold(run) != "F3: a person used the session" {
		t.Fatalf("goes on %v, start after %v, taken back %v, proof asked %d times, held by %q; want the release taken back for the person's use with no proof asked",
			ok, startAfter, taken, p.asked(), e.timedHold(run))
	}
}

func TestAnOperatorHoldDuringTimedReleaseProofKeepsTheSandbox(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e, _ := newACPEnv(t, withHolds, func(cfg *Config) {
		cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof, cfg.ReturnProof = p, p
	})
	run := e.finishedAsleep(t, 2*time.Hour)
	entry := e.entryOf(run)
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	// The operator records a hold even if the lifecycle lock stays busy
	// through the wait for the sandbox to freeze.
	p.during = func() {
		if _, holdErr := e.sched.recordHold(t.Context(), r, entry, store.HoldProvider, "investigate"); holdErr != nil {
			t.Error(holdErr)
		}
	}
	waitFor(t, "the release to ask for proof", func() bool {
		e.sched.releaseIdle(t.Context())
		return p.asked() == 1
	})
	waitFor(t, "the timed release to finish", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.end == nil && entry.endDone == nil && !entry.finalizing
	})
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the release removed the held sandbox")
	}
	if hold := e.timedHold(run); hold != "F3: a hold by the operator" {
		t.Fatalf("held by %q, want the operator hold", hold)
	}
}

func TestAStartDuringATimedReleaseProofKeepsTheSandbox(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	entry := e.entryOf(run)
	e.sched.mu.Lock()
	entry.end, entry.finalizing = &endIntent{Kind: endKindReleasing, Step: protocol.SandboxStepSave}, true
	seen := timedIntent{Rule: timedFinished, Sandbox: sandboxInstance(entry), Asleep: entry.asleepSince, Base: entry.lastUsed}
	cid := entry.containerID
	e.sched.mu.Unlock()
	p.during = func() {
		if err := e.sched.startDuringEnd(run, false); !errors.Is(err, errReleasing) {
			t.Fatalf("start during proof: %v", err)
		}
	}
	ok, startAfter := e.sched.proveTimed(t.Context(), entry, seen, cid, true, nil)
	if ok || !startAfter || e.timedHold(run) != "F3: a person used the session" {
		t.Fatalf("release %v, start after %v, hold %q", ok, startAfter, e.timedHold(run))
	}
}

// A sandbox that slept again since the check is not the one the check saw.
func TestATimedReleaseIsTakenBackWhenTheSandboxRanSinceTheCheck(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	entry := e.entryOf(run)
	e.sched.mu.Lock()
	entry.end = &endIntent{Kind: endKindReleasing}
	entry.finalizing = true
	seen := timedIntent{Rule: timedFinished, Sandbox: sandboxInstance(entry), Asleep: entry.asleepSince.Add(-time.Minute)}
	cid := entry.containerID
	e.sched.mu.Unlock()
	if ok, _ := e.sched.proveTimed(t.Context(), entry, seen, cid, true, nil); ok || p.asked() != 0 || e.timedHold(run) != "F3: the sandbox ran since the check" {
		t.Fatalf("goes on %v, proof asked %d times, held by %q; want it taken back unproven", ok, p.asked(), e.timedHold(run))
	}
	e.sched.mu.Lock()
	entry.end, entry.finalizing, seen.Asleep, seen.Base = &endIntent{Kind: endKindReleasing}, true, entry.asleepSince, entry.lastUsed
	e.sched.mu.Unlock()
	if ok, _ := e.sched.proveTimed(t.Context(), entry, seen, cid, false, nil); ok || p.asked() != 0 || e.timedHold(run) != "F5: the session's work could not be committed and published" {
		t.Fatalf("with its work not saved: goes on %v, proof asked %d times, held by %q", ok, p.asked(), e.timedHold(run))
	}
}

// A subsession waits the helper time from when its parent's agent read its
// latest report, and the finished time while that report is unread.
func TestAHelperCountsFromWhenItsParentReadItsReport(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.FinishedReleaseAfter, cfg.HelperReleaseAfter = time.Hour, 15*time.Minute
	})
	ctx := t.Context()
	parent := e.launchACP(t, "parent")
	reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchACP,
		Purpose: "help", Task: "help", IdempotencyKey: "k", RequestHash: "h",
	})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: reserved.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "help", Harness: "fake",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = e.db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	helper := &supervised{runID: child.ID}
	read := func() timedRead {
		t.Helper()
		r, readErr := e.sched.readTimed(ctx, helper)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return r
	}
	if r := read(); r.rule != timedHelper || r.after != 0 || !r.handed.IsZero() {
		t.Fatalf("before any report: %+v; want the helper timer off", r)
	}
	report := &store.CoordReport{WorkspaceID: e.ws.ID, RunID: child.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "r1"}
	if err = e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	mail := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: child.ID, ToRun: parent.ID, Body: "done", CorrelationID: report.ID, IdempotencyKey: "m1"}
	if err = e.db.AppendRunMessage(ctx, mail, 16); err != nil {
		t.Fatal(err)
	}
	if r := read(); r.after != time.Hour || !r.handed.IsZero() {
		t.Fatalf("with its report unread: %+v; want the finished time", r)
	}
	if _, _, _, err = e.db.DeliverRunMessages(ctx, parent.ID, "", 16); err != nil {
		t.Fatal(err)
	}
	r := read()
	if r.after != 15*time.Minute || r.handed.IsZero() {
		t.Fatalf("with its report read: %+v; want the helper time from the reading", r)
	}
	// The report itself is older than its reading: the time counts from the
	// reading, and from a later use or work when there is one.
	helper.timed.Finished, helper.status, helper.activity = r.handed.Add(-time.Hour), domain.RunNeedsAttention, domain.ActivityFinished
	e.sched.mu.Lock()
	due, _ := judgeTimed(e.sched.timedFactsLocked(helper, r), r.handed)
	helper.timed.Work = r.handed.Add(time.Minute)
	later, _ := judgeTimed(e.sched.timedFactsLocked(helper, r), r.handed)
	e.sched.mu.Unlock()
	if want := r.handed.Add(15 * time.Minute); !due.Equal(want) || !later.Equal(want.Add(time.Minute)) {
		t.Fatalf("due %s, and %s after later work; want %s and a minute more", due, later, want)
	}

	e.sched.cfg.HelperReleaseAfter = 0
	if off := read(); off.after != 0 {
		t.Fatalf("with no helper time set: %+v; want the rule off for a subsession", off)
	}
}

// A time still ahead does not keep a later use or later work out of the
// record: both are written as they come, and a restart counts from them.
func TestAUseAfterTheTimeWasWorkedOutIsWrittenAtOnce(t *testing.T) {
	t.Parallel()
	e := timedEnv(t, &proofs{})
	run := e.finishedAsleep(t, 30*time.Minute)
	e.sched.releaseIdle(t.Context())
	first, err := e.sched.readSidecar(run)
	if err != nil || first.Timed.Due.IsZero() || time.Until(first.Timed.Due) < 29*time.Minute {
		t.Fatalf("record after the first check: %+v, %v; want a time half an hour ahead", first.Timed, err)
	}

	e.sched.NoteUse(run)
	used := lastUsedOf(e.sched, run)
	if left, err := e.sched.readSidecar(run); err != nil || !left.Timed.Used.Equal(used) || !used.After(first.Timed.Used) {
		t.Fatalf("record after a use: last use %s, %v; want %s, later than %s", left.Timed.Used, err, used, first.Timed.Used)
	}
	e.sched.NoteWork(run)
	e.sched.mu.Lock()
	work := e.sched.runs[run].timed.Work
	e.sched.mu.Unlock()
	if left, err := e.sched.readSidecar(run); err != nil || work.IsZero() || !left.Timed.Work.Equal(work) {
		t.Fatalf("record after work: last work %s, %v; want %s", left.Timed.Work, err, work)
	}

	// The sandbox of a session that is awake has its record written at
	// every pass, with the time of the write.
	e.sched.mu.Lock()
	e.sched.runs[run].asleepSince = time.Time{}
	e.sched.mu.Unlock()
	before := time.Now().UTC()
	e.sched.flushLastUsed(t.Context())
	if left, err := e.sched.readSidecar(run); err != nil || left.Timed.Seen.Before(before) {
		t.Fatalf("record of an awake sandbox after a pass: written at %s, %v; want a time since %s", left.Timed.Seen, err, before)
	}
}

// A use or work that starts no sandbox, while the release proves the work,
// still takes the release back: the hour counts again from it.
func TestAUseOrWorkDuringATimedReleaseProofKeepsTheSandbox(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(*Scheduler, domain.RunID){
		"a use": (*Scheduler).NoteUse,
		"work":  (*Scheduler).NoteWork,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &proofs{}
			e := timedEnv(t, p)
			run := e.finishedAsleep(t, 2*time.Hour)
			entry := e.entryOf(run)
			p.during = func() { act(e.sched, run) }
			waitFor(t, "the release to ask for proof", func() bool {
				e.sched.releaseIdle(t.Context())
				return p.asked() == 1
			})
			waitFor(t, "the timed release to stop", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return entry.end == nil && entry.endDone == nil && !entry.finalizing
			})
			if e.rt.byName(string(run)) == nil {
				t.Fatal("the release removed a sandbox whose session was used while its work was proven")
			}
			if hold := e.timedHold(run); hold != "F2: the session was used or its sandbox worked since the check" {
				t.Fatalf("held by %q, want the use or work since the check", hold)
			}
		})
	}
}

// What the check asked of ReturnProof is asked again before anything is
// removed.
func TestATimedReleaseAsksAgainWhetherAReturnWaitsBeforeItRemoves(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	run := e.finishedAsleep(t, 2*time.Hour)
	entry := e.entryOf(run)
	// Prove holds p's lock.
	p.during = func() { p.returnErr = errors.New("a refused start is dropped") }
	waitFor(t, "the release to ask for proof", func() bool {
		e.sched.releaseIdle(t.Context())
		return p.asked() == 1
	})
	waitFor(t, "the timed release to stop", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.end == nil && entry.endDone == nil && !entry.finalizing
	})
	if hold := e.timedHold(run); e.rt.byName(string(run)) == nil || hold != "F6: a refused start is dropped" {
		t.Fatalf("sandbox kept %v, held by %q; want it kept and held at F6", e.rt.byName(string(run)) != nil, hold)
	}
}

// A timed release a restart cut short while it saved goes on, on the next
// server, only where a refused start still waits there.
func TestARestartedTimedReleaseHoldsWhereAReturnNoLongerWaits(t *testing.T) {
	t.Parallel()
	for name, waits := range map[string]bool{"no awake limit on the next server": false, "an awake limit on the next server": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &proofs{}
			e := timedEnv(t, p)
			ctx := t.Context()
			run := e.finishedAsleep(t, 2*time.Hour)
			sc := e.interruptedTimed(t, run, protocol.SandboxStepSave)
			e.cfg.ReturnProof = nil
			if err := e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			if waits {
				e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 5})
			}
			s2 := e.newScheduler(t, e.cfg.Runtime, newFakePTY())
			if err := s2.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			s2.drainOne(ctx)
			if waits {
				waitFor(t, "the release to finish", func() bool { return s2.Sandbox(run).State == protocol.SandboxNone })
				return
			}
			waitFor(t, "the release to be taken back", func() bool {
				s2.mu.Lock()
				defer s2.mu.Unlock()
				entry := s2.runs[run]
				return entry != nil && entry.end == nil && entry.endDone == nil && strings.HasPrefix(entry.timedHold, "F6: ")
			})
			if e.rt.byName(string(run)) == nil || p.asked() != 1 {
				t.Fatalf("sandbox kept %v, proof asked %d times; want the sandbox kept after its work was proven once", e.rt.byName(string(run)) != nil, p.asked())
			}
		})
	}
}

// F4 for a Standard session asks for the agent's resume command and a
// recorded conversation id that command takes, not for what an Enhanced
// session needs to sleep.
func TestAStandardAgentWithAResumeCommandReturnsItsConversation(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.FinishedReleaseAfter = time.Hour })
	ctx := t.Context()
	for _, tc := range []struct {
		agent   string
		mode    domain.LaunchMode
		session string
		want    bool
	}{
		{"codex", domain.LaunchTUI, "conversation-1", true},
		{"omp", domain.LaunchTUI, "conversation-1", true},
		{"opencode", domain.LaunchTUI, "conversation-1", true},
		{"claude", domain.LaunchTUI, "conversation-1", true},
		{"codex", domain.LaunchTUI, "", false},
		{"codex", domain.LaunchTUI, "not an id", false},
		{"codex", domain.LaunchACP, "conversation-1", false},
		{"claude", domain.LaunchACP, "conversation-1", true},
	} {
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "task", Harness: tc.agent,
			Mode: tc.mode, ACP: tc.mode == domain.LaunchACP, Status: domain.RunRunning}
		if err := e.db.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		entry := &supervised{runID: run.ID, agentSessionID: tc.session}
		read, err := e.sched.readTimed(ctx, entry)
		if err != nil {
			t.Fatal(err)
		}
		e.sched.mu.Lock()
		got := e.sched.timedFactsLocked(entry, read).conversation
		e.sched.mu.Unlock()
		if got != tc.want {
			t.Errorf("%s in mode %s with conversation %q: returns by itself %v, want %v", tc.agent, tc.mode, tc.session, got, tc.want)
		}
	}
}

// A guest that works with no output between its agent's report and its
// sleep is work: the CPU watch's last minute says so at each pass, and a VM
// it has no reading of reads as busy.
func TestABusyGuestBeforeItsSleepIsWork(t *testing.T) {
	t.Parallel()
	rt := &cpuRuntime{}
	finished := time.Now().UTC().Add(-10 * time.Minute)
	clock := timedClock{Finished: finished}
	s := &Scheduler{cfg: Config{Runtime: rt, FinishedReleaseAfter: time.Hour}, runs: map[domain.RunID]*supervised{
		"busy":    {runID: "busy", containerID: "vm-busy", timed: clock},
		"waits":   {runID: "waits", containerID: "vm-waits", timed: clock},
		"idle":    {runID: "idle", containerID: "vm-idle", timed: clock},
		"unread":  {runID: "unread", containerID: "vm-unread", timed: clock},
		"asleep":  {runID: "asleep", containerID: "vm-asleep", timed: clock, asleepSince: finished},
		"frozen":  {runID: "frozen", containerID: "vm-frozen", timed: clock, paused: true},
		"working": {runID: "working", containerID: "vm-working"},
	}}
	// Each 10 s: 6 s of CPU, 2 s of CPU and 4 s waiting for one, and half a
	// second of CPU.
	step := map[runtime.ID]sysstats.CgroupCPUStat{
		"vm-busy": {UsageUsec: 6_000_000}, "vm-waits": {UsageUsec: 2_000_000, ThrottledUsec: 4_000_000}, "vm-idle": {UsageUsec: 500_000},
		"vm-asleep": {UsageUsec: 6_000_000}, "vm-frozen": {UsageUsec: 6_000_000}, "vm-working": {UsageUsec: 6_000_000},
	}
	use := make(map[runtime.ID]sysstats.CgroupCPUStat)
	start := time.Now().UTC()
	for at := time.Duration(0); at <= time.Minute; at += vmCPUCheck {
		rt.use = make(map[runtime.ID]sysstats.CgroupCPUStat)
		for id, add := range step {
			u := use[id]
			u.UsageUsec += add.UsageUsec
			u.ThrottledUsec += add.ThrottledUsec
			use[id], rt.use[id] = u, u
		}
		s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(at) })
	}
	now := start.Add(time.Minute)
	s.sampleTimedWork(now)
	for run, want := range map[domain.RunID]time.Time{
		"busy": now, "waits": now, "unread": now,
		"idle": {}, "asleep": {}, "frozen": {}, "working": {},
	} {
		if got := s.runs[run].timed.Work; !got.Equal(want) {
			t.Errorf("%s: last work %s, want %s", run, got, want)
		}
	}
	// A watch that stopped reading says nothing of the last minute.
	stale := now.Add(vmCPUStale + time.Second)
	s.sampleTimedWork(stale)
	if got := s.runs["idle"].timed.Work; !got.Equal(stale) {
		t.Errorf("with stale readings: last work %s, want %s", got, stale)
	}
}

// Twelve sandboxes that fall due together are released one after another
// from one pass, never two at once.
func TestSandboxesDueTogetherAreReleasedFromOnePass(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	var runs []domain.RunID
	for range 12 {
		runs = append(runs, e.finishedAsleep(t, 61*time.Minute))
	}
	together := 0
	p.during = func() {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		n := 0
		for _, entry := range e.sched.runs {
			if entry.endDone != nil {
				n++
			}
		}
		together = max(together, n)
	}
	began := func() bool {
		for _, run := range runs {
			if state := e.sched.Sandbox(run).State; state == protocol.SandboxReleasing || state == protocol.SandboxNone {
				return true
			}
		}
		return false
	}
	waitFor(t, "the first release to begin", func() bool {
		if !began() {
			e.sched.releaseIdle(t.Context())
		}
		return began()
	})
	for _, run := range runs {
		e.waitReleased(t, run)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.proved) != len(runs) || together != 1 {
		t.Fatalf("proved %d sandboxes with up to %d releases at once; want %d, one at a time", len(p.proved), together, len(runs))
	}
}

// A session whose sandbox is on another machine is held at the check: no
// release is recorded for it, so nothing stops its agent or boots its VM
// to save work this server could not prove saved.
func TestASandboxOnAnotherMachineIsHeldBeforeItsReleaseStarts(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := timedEnv(t, p)
	ctx := t.Context()
	row := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "task", Harness: "fake",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunNeedsAttention, Machine: "host-a"}
	if err := e.db.CreateRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-2 * time.Hour)
	entry := &supervised{
		runID: row.ID, workspaceID: e.ws.ID, memberID: e.member.ID, status: domain.RunNeedsAttention, launchMode: domain.LaunchACP, acp: true,
		activity: domain.ActivityFinished, containerID: "vm-there", asleepSince: at, lastUsed: at, timed: timedClock{Finished: at},
		agentSessionID: "conversation-1",
	}
	e.sched.mu.Lock()
	e.sched.runs[row.ID] = entry
	e.sched.mu.Unlock()
	defer func() {
		e.sched.mu.Lock()
		delete(e.sched.runs, row.ID)
		e.sched.mu.Unlock()
	}()
	started := e.timedSweep(t, entry, time.Now().UTC())
	e.sched.mu.Lock()
	recorded := entry.end != nil || entry.endDone != nil || entry.finalizing
	e.sched.mu.Unlock()
	if hold := e.timedHold(row.ID); started || recorded || p.asked() != 0 || !strings.HasPrefix(hold, "F5: the sandbox is on another machine") {
		t.Fatalf("release started %v, recorded %v, proof asked %d times, held by %q; want it held at F5 with no release recorded",
			started, recorded, p.asked(), hold)
	}
}

func TestTimedReleaseRechecksAttentionAndWakeDuringProof(t *testing.T) {
	for _, tc := range []struct {
		name, hold string
		change     func(*supervised)
	}{
		{"paused", "F1: a person paused the session", func(e *supervised) { e.personPaused = true }},
		{"later report", "F2: the session changed since its timed release was due", func(e *supervised) { e.timed.Finished = e.timed.Finished.Add(time.Minute) }},
		{"work", "F3: the agent's work", func(e *supervised) { e.betweenTurns = true }},
		{"conversation", "F4: no recorded conversation the agent can reopen", func(e *supervised) { e.conversationErr = "missing" }},
		{"disk", "F6: the server paused the session while it was low on disk", func(e *supervised) { e.diskHeld = true }},
		{"attention", "F3: a request waits for a person", func(e *supervised) { e.asleepCard = true }},
		{"wake", "F3: the sandbox ran since the check", func(e *supervised) { e.asleepSince = e.asleepSince.Add(time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &proofs{}
			e := timedEnv(t, p)
			run := e.finishedAsleep(t, 2*time.Hour)
			entry := e.entryOf(run)
			cid := e.cid(t, run)
			p.during = func() {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				tc.change(entry)
			}
			waitFor(t, "release taken back", func() bool {
				e.sched.releaseIdle(t.Context())
				return e.timedHold(run) == tc.hold
			})
			if p.asked() != 1 || e.cid(t, run) != cid || e.rt.byName(string(run)) == nil {
				t.Fatal("expected one proof and the original sandbox")
			}
		})
	}
}
