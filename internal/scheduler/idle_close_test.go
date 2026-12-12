package scheduler

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A session idle for 7 days, asleep or waiting for its owner, is closed as
// its owner's Close would close it: its work saved and its sandbox
// removed, and Resume reopens it. A turn that made no progress in those
// days is no activity.
func TestASessionIdleForSevenDaysIsClosedAndCanBeRelaunched(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, true)
	asleep := e.launchACP(t, "say pong")
	waitItems(t, e.sched, asleep.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, asleep.ID)
	stuck := e.launchACP(t, acpmock.PromptWait)
	waitFor(t, "the turn running", func() bool {
		sess := e.sched.acp.session(stuck.ID)
		return sess != nil && sess.State().TurnInFlight
	})
	sub := e.subscribe(t)

	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(idleCloseAfter-time.Hour))
	if got, _ := e.db.GetRun(t.Context(), asleep.ID); got.Status.Terminal() {
		t.Fatal("a session idle for less than 7 days was closed")
	}
	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(idleCloseAfter+time.Hour))
	e.waitEnded(t, asleep.ID)
	got, err := e.db.GetRun(t.Context(), asleep.ID)
	if err != nil || got.Status != domain.RunCompleted || got.Reason != "closed" || len(e.git.commitsFor(asleep.ID)) != 1 {
		t.Fatalf("the idle session = %+v, %v, commits %q; want closed with its work committed", got, err, e.git.commitsFor(asleep.ID))
	}
	if ev := waitTimelineEvent(t, sub, asleep.ID, events.TimelineNote); ev.Payload.(events.TimelinePayload).Message != idleClosedNote {
		t.Fatalf("the close's note = %+v", ev.Payload)
	}
	if e.rt.byName(string(asleep.ID)) != nil || e.sched.Sandbox(asleep.ID).State != protocol.SandboxNone {
		t.Fatal("the idle-closed session kept its sandbox")
	}
	e.waitEnded(t, stuck.ID)
	if got, _ := e.db.GetRun(t.Context(), stuck.ID); !got.Status.Terminal() {
		t.Fatal("a session whose turn made no progress for 7 days stayed open")
	}
	reopened, err := e.sched.ResumeSession(t.Context(), asleep.ID, e.member.ID, ResumeOptions{})
	if err != nil || reopened.Status.Terminal() {
		t.Fatalf("resume of the idle-closed session = %+v, %v; want it open", reopened, err)
	}
}

// An idle close whose end could not commit the work does not say it did.
func TestAnIdleCloseClaimsNoCommitItCouldNotMake(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.git.mu.Lock()
	e.git.commitFail = errors.New("fatal: Unable to create index.lock: File exists")
	e.git.mu.Unlock()
	sub := e.subscribe(t)
	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(idleCloseAfter+time.Hour))
	e.waitEnded(t, run.ID)
	if note := timelineNote(t, sub, run.ID, "Closed after 7 days without activity"); strings.Contains(note, "committed") {
		t.Fatalf("the idle close notes %q though its commit failed", note)
	}
}

// A sleeping VM idle for 7 days is closed without waking its agent; one
// the memory guard saved while it worked stays open: its turn waits for
// memory, not its owner.
func TestAnIdleSleepingVMIsClosedWithoutWaking(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	later := time.Now().UTC().Add(idleCloseAfter + time.Hour)
	setMemorySaved := func(n uint64) {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		e.sched.runs[run.ID].memorySaved = n
	}
	setMemorySaved(1 << 30)
	e.sched.closeIdleRuns(t.Context(), later)
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status.Terminal() {
		t.Fatal("a VM the memory guard saved while it worked was closed")
	}
	setMemorySaved(0)
	e.sched.closeIdleRuns(t.Context(), later)
	e.waitEnded(t, run.ID)
	sr.saveMu.Lock()
	restores := sr.restores
	sr.saveMu.Unlock()
	if got, err := e.db.GetRun(t.Context(), run.ID); err != nil || got.Status != domain.RunCompleted || restores != 0 {
		t.Fatalf("the idle session = %+v, %v after %d restores; want it closed with no wake", got, err, restores)
	}
}
