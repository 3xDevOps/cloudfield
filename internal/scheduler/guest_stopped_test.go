package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A VM whose guest can start no program stays awake only for
// guestUnusableAfter: then it is stopped with its disks kept, its owner finds
// it in Needs you, and a message starts it again from its disk.
func TestAVMThatCanStartNoProgramIsStoppedAndItsOwnerTold(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.guestFindsNoShell()
	sub := e.subscribe(t)
	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "its guest had only begun to fail to start programs")

	e.guestStopped(t, sub, sr, run.ID)
	e.idleGuestCPU()
	e.prompt(t, e.sched, run.ID, "after the stop")
	if n := len(rt.all()); n != 2 {
		t.Fatalf("agents after the wake = %d, want a second one started from the disks", n)
	}
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(got.Reason, domain.GuestStoppedReasonPrefix) {
		t.Fatalf("after the wake the reason is %q; want the stop's reason gone", got.Reason)
	}
	waitItems(t, e.sched, run.ID, "a turn after the wake", turnEnded("end_turn", 2))
}

// An Enhanced session whose agent could not start is held awake by its
// closed agent session while its guest answers, and stopped like any other
// once its guest has started no program for guestUnusableAfter.
func TestAVMWithNoAgentSessionThatCanStartNoProgramIsStopped(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	unlock := e.sched.acp.lockOp(run.ID)
	e.sched.acp.fail(entry, errors.New("open the agent conversation: no such file or directory"))
	unlock()
	waitFor(t, "the agent session closed", func() bool { return e.sched.acp.session(run.ID) == nil })
	sub := e.subscribe(t)

	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "its agent session was closed and its guest answered")
	e.sched.mu.Lock()
	since := entry.guestFailingSince
	e.sched.mu.Unlock()
	if !since.IsZero() {
		t.Fatalf("a guest that answers was counted failing since %v", since)
	}

	e.guestFindsNoShell()
	e.stayAwake(t, run.ID, "its guest had only begun to fail to start programs")
	e.guestStopped(t, sub, sr, run.ID)
}

// guestFindsNoShell answers the sleep's CPU probe as a guest that cannot find
// its shell does.
func (e *testEnv) guestFindsNoShell() {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, guestCPUScript) {
			return 127, "", nil
		}
		return 0, "", nil
	}
}

// guestStopped moves the start of run's guest failures back by
// guestUnusableAfter and checks that the next sweep stops its VM without
// saving it, puts the session in Needs you, and notes the error.
func (e *testEnv) guestStopped(t *testing.T, sub events.Subscription, sr *saveRuntime, run domain.RunID) {
	t.Helper()
	e.sched.mu.Lock()
	e.sched.runs[run].guestFailingSince = time.Now().UTC().Add(-guestUnusableAfter)
	e.sched.mu.Unlock()
	e.sleepRun(t, run)
	cid := e.cid(t, run)
	if state := containerState(e.container(t, run)); state != "stopped" || sr.isSaved(cid) {
		t.Fatalf("the VM is %s, saved %v; want it stopped, not saved", state, sr.isSaved(cid))
	}
	got, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if !got.NeedsAttention(false) || !strings.HasPrefix(got.Reason, domain.GuestStoppedReasonPrefix) {
		t.Fatalf("the session is %s with %q; want it in Needs you, saying its VM was stopped", got.Activity, got.Reason)
	}
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if strings.HasPrefix(msg, "Stopped this session's VM") {
			if !strings.Contains(msg, "exit 127") {
				t.Fatalf("the stop's note %q does not give the error", msg)
			}
			return
		}
	}
}

// Any probe of the guest that starts a program, the memory guard's too,
// starts the count of failures over: the VM is stopped only when every
// probe failed for guestUnusableAfter.
func TestAnAnswerFromTheGuestStartsItsFailuresOver(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.guestFindsNoShell()
	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "its guest had only begun to fail to start programs")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.guestFailingSince = time.Now().UTC().Add(-guestUnusableAfter)
	e.sched.mu.Unlock()

	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, guestCPUScript) {
			return 0, "97\n", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	if e.sched.saveCandidate(t.Context(), memoryCandidate{e: entry, cid: e.cid(t, run.ID), idle: true}, false) {
		t.Fatal("the memory guard saved a guest that works")
	}

	e.guestFindsNoShell()
	e.stayAwake(t, run.ID, "its guest had answered since its failures began")
}

// A stop the server wrote outranks the wait its agent reported before it,
// across a restart too, until the session starts again.
func TestAStoppedVMOutranksItsReportedWaitAcrossARestart(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.ReportWaiting(t.Context(), run.ID, "wait-ci", protocol.CoordWaitingForCI, "CI checks", time.Now()); err != nil {
		t.Fatal(err)
	}
	overdue(e.sched, run.ID)
	waitFor(t, "the wait shown", func() bool {
		got, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && got.Activity == domain.ActivityWaitingCI
	})
	e.guestFindsNoShell()
	sub := e.subscribe(t)
	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "its guest had only begun to fail to start programs")
	e.guestStopped(t, sub, sr, run.ID)

	s2 := e.restartACP(t)
	overdue(s2, run.ID)
	s2.refreshActivities(t.Context())
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || got.Activity != domain.ActivityNeedsYou || !strings.HasPrefix(got.Reason, domain.GuestStoppedReasonPrefix) {
		t.Fatalf("after the restart: %s %q, %v; want the stopped VM still in Needs you", got.Activity, got.Reason, err)
	}
}

// The question an agent asked before its VM was stopped is shown again once
// a wake that answers nothing starts the VM.
func TestAWakeAfterAStoppedVMKeepsTheAgentsQuestion(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	asked := needsInputReasonPrefix + "Which branch should the fix go on?"
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "ask-1", "Which branch should the fix go on?", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the agent's question", func() bool {
		got, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && got.Reason == asked && got.Activity == domain.ActivityNeedsYou
	})
	e.guestFindsNoShell()
	sub := e.subscribe(t)
	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "its guest had only begun to fail to start programs")
	e.guestStopped(t, sub, sr, run.ID)

	e.idleGuestCPU()
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.wake(context.WithValue(t.Context(), resuming{}, true), entry); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || got.Reason != asked || got.Activity != domain.ActivityNeedsYou {
		t.Fatalf("after the wake: %s %q, %v; want the agent's question %q in Needs you", got.Activity, got.Reason, err, asked)
	}
}

// overdue moves run's reported outcome past its deadline and settles it.
func overdue(s *Scheduler, run domain.RunID) {
	s.mu.Lock()
	if entry := s.runs[run]; entry != nil {
		entry.idleReportAt = entry.idleReportAt.Add(-reportFinishDeadline)
	}
	s.mu.Unlock()
	s.finishOverdueReports()
}
