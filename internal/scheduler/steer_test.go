package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type failingRunStatusStore struct {
	store.Store
	fail bool
}

func (s *failingRunStatusStore) UpdateRunStatus(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (store.RunStatusStamp, error) {
	if s.fail {
		return store.RunStatusStamp{}, errors.New("test: status transition failed")
	}
	return s.Store.UpdateRunStatus(ctx, id, status, reason, activity, startedAt, finishedAt)
}

func (s *failingRunStatusStore) FinishRunByMember(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (store.RunStatusStamp, error) {
	if s.fail {
		return store.RunStatusStamp{}, errors.New("test: status transition failed")
	}
	return s.Store.FinishRunByMember(ctx, id, status, reason, activity, startedAt, finishedAt)
}

func TestKill(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	// Kill publishes the timeline event and the abandoned transition on
	// different goroutines in either order, so each wait reads its own stream.
	status := e.subscribe(t)
	ctx := t.Context()

	run, _ := e.launchFake(t, "long haul task")
	if err := e.sched.Kill(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	waitTimelineEvent(t, sub, run.ID, events.TimelineKill)

	ev := waitStatusEvent(t, status, run.ID, domain.RunAbandoned)
	p := ev.Payload.(events.RunStatusPayload)
	if p.Reason != "killed" {
		t.Fatalf("abandoned reason = %q", p.Reason)
	}
	if ev.ActorID != e.member.ID {
		t.Fatalf("abandoned actor = %s, want %s", ev.ActorID, e.member.ID)
	}
	if p.FinishUnopened {
		t.Fatalf("abandoned event = %+v, want a member's kill to leave the finish opened", p)
	}
	fresh := e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if fresh.FinishUnopened {
		t.Fatal("a member's kill left the finish unopened")
	}
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "wip: long haul task" {
		t.Fatalf("commits = %v", got)
	}
	e.waitEnded(t, run.ID)
	if fresh, _ = e.db.GetRun(ctx, run.ID); fresh.Worktree != "" || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("worktree %q, container kept %v; want both gone once the work is on the branch", fresh.Worktree, e.rt.byName(string(run.ID)) != nil)
	}
}

// A parent's stop of a child that is no longer the parent's stops nothing.
func TestStopForParentOfAChildHandedOffStopsNothing(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "busy child")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	untouched := func(after string) {
		t.Helper()
		e.sched.mu.Lock()
		killed := entry.killRequested
		e.sched.mu.Unlock()
		if c := e.rt.byName(string(run.ID)); killed || c == nil || c.currentState() != "running" {
			t.Fatalf("%s stopped the session", after)
		}
	}

	detached := errors.New("handed off meanwhile")
	if err := e.sched.StopForParent(t.Context(), run.ID, "run-parent", func() error { return detached }); !errors.Is(err, detached) {
		t.Fatalf("stop of a child handed off meanwhile = %v, want %v", err, detached)
	}
	untouched("a stop of a child handed off meanwhile")
}

// A session recovery has not adopted has no lifecycle lock to wait for, but
// its stop still commits and publishes first, so a handoff can land then.
func TestStopForParentOfAnUnsupervisedChildHandedOffMeanwhile(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, container := e.launchFake(t, "child before recovery")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	recovered := e.newScheduler(t, e.rt, newFakePTY())
	detached := errors.New("handed off meanwhile")
	if err := recovered.StopForParent(t.Context(), run.ID, "run-parent", func() error { return detached }); !errors.Is(err, detached) {
		t.Fatalf("stop of a child handed off meanwhile = %v, want %v", err, detached)
	}
	if e.rt.byName(string(run.ID)) != container || container.currentState() != "running" {
		t.Fatal("a stop of a child handed off meanwhile stopped its container")
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

func TestPauseResumeAndStallExemption(t *testing.T) {
	t.Parallel()
	// 500ms/20ms: a tighter threshold can elapse under contention before
	// Pause takes effect.
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StallThreshold = 500 * time.Millisecond
		cfg.PollInterval = 20 * time.Millisecond
	})
	sub := e.subscribe(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		if err := e.sched.Start(ctx); err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	t.Cleanup(func() { cancel(); <-startDone })

	run, c := e.launchFake(t, "task")
	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitTimelineEvent(t, sub, run.ID, events.TimelinePause)
	if got := c.currentState(); got != "paused" {
		t.Fatalf("container state = %q, want paused", got)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || !sc.Paused {
		t.Fatalf("sidecar paused flag: %+v, %v", sc, err)
	}
	if !e.sched.Paused(run.ID) {
		t.Fatal("Paused(run) = false after Pause")
	}
	if e.sched.Paused("run_unknown") {
		t.Fatal("Paused(unknown session) = true")
	}
	if perr := e.sched.Pause(ctx, run.ID, e.member.ID); perr == nil {
		t.Fatal("double pause accepted")
	}

	time.Sleep(700 * time.Millisecond)
	r, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunRunning {
		t.Fatalf("paused session status = %s, want running", r.Status)
	}

	if rerr := e.sched.Resume(ctx, run.ID, e.member.ID); rerr != nil {
		t.Fatalf("Resume: %v", rerr)
	}
	waitTimelineEvent(t, sub, run.ID, events.TimelineResume)
	if got := c.currentState(); got != "running" {
		t.Fatalf("container state = %q, want running", got)
	}
	sc, err = e.sched.readSidecar(run.ID)
	if err != nil || sc.Paused {
		t.Fatalf("sidecar paused flag after resume: %+v, %v", sc, err)
	}
	if e.sched.Paused(run.ID) {
		t.Fatal("Paused(run) = true after Resume")
	}

	ev := waitStatusEvent(t, sub, run.ID, domain.RunNeedsAttention)
	if p := ev.Payload.(events.RunStatusPayload); !strings.HasPrefix(p.Reason, "stalled: no output or file changes for ") {
		t.Fatalf("stall reason = %q", p.Reason)
	}
}

func TestStallAndActivityResume(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StallThreshold = 500 * time.Millisecond
		cfg.PollInterval = 20 * time.Millisecond
	})
	sub := e.subscribe(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		if err := e.sched.Start(ctx); err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	t.Cleanup(func() { cancel(); <-startDone })

	run, c := e.launchFake(t, "task")
	ev := waitStatusEvent(t, sub, run.ID, domain.RunNeedsAttention)
	if p := ev.Payload.(events.RunStatusPayload); !strings.HasPrefix(p.Reason, "stalled: ") {
		t.Fatalf("stall reason = %q", p.Reason)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				c.output("still alive\r\n")
			}
		}
	}()
	resumed := waitStatusEvent(t, sub, run.ID, domain.RunRunning)
	if p := resumed.Payload.(events.RunStatusPayload); p.Reason != "activity resumed" {
		t.Fatalf("resume reason = %q", p.Reason)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

func TestFileChangeCountsAsActivity(t *testing.T) {
	t.Parallel()
	// 500ms/20ms: with ~200 parallel tests on one P, a delayed tick can
	// outrun a tighter threshold and park an active run.
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StallThreshold = 500 * time.Millisecond
		cfg.PollInterval = 20 * time.Millisecond
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		if err := e.sched.Start(ctx); err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	t.Cleanup(func() { cancel(); <-startDone })

	run, _ := e.launchFake(t, "task")
	deadline := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(deadline) {
		e.git.touch(run.ID)
		time.Sleep(20 * time.Millisecond)
	}
	r, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunRunning {
		t.Fatalf("run with file activity = %s, want running", r.Status)
	}
}

func TestInject(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	ctx := t.Context()

	run, c := e.launchFake(t, "task")
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "focus on the tests", Via: domain.ViaAssistant}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	inj := e.pty.injected()
	if len(inj) != 1 || inj[0].name != "Ada" || inj[0].color != "#e6194b" || inj[0].message != "focus on the tests" {
		t.Fatalf("injects = %+v", inj)
	}
	waitFor(t, "stdin delivery", func() bool {
		return strings.Contains(c.stdinString(), "focus on the tests\r")
	})
	ev := waitTimelineEvent(t, sub, run.ID, events.TimelineSteer)
	p := ev.Payload.(events.TimelinePayload)
	if p.Message != "focus on the tests" || p.Via != domain.ViaAssistant {
		t.Fatalf("steer message = %q via %q", p.Message, p.Via)
	}
	if ev.ActorID != e.member.ID {
		t.Fatalf("steer actor = %s", ev.ActorID)
	}
}

// The submit sequence is the harness's: a harness that steers with a
// second Enter gets it, so steered text reaches the conversation instead
// of sitting in the agent's input box.
func TestInjectUsesHarnessSubmitSequence(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	run, c := e.launchFake(t, "task")
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "one enter"}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	waitFor(t, "stdin delivery", func() bool {
		return strings.HasSuffix(c.stdinString(), "one enter\r")
	})

	opencode, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "task", "opencode", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("Launch opencode: %v", err)
	}
	if _, err := e.sched.Inject(ctx, opencode.ID, e.member.ID, domain.AgentPrompt{Text: "two enters"}, false, nil); err != nil {
		t.Fatalf("Inject opencode: %v", err)
	}
	inj := e.pty.injected()
	var last *fakeInject
	for i := range inj {
		if inj[i].run == opencode.ID {
			last = &inj[i]
		}
	}
	if last == nil || last.submit != "\r\r" {
		t.Fatalf("opencode injects = %+v, want submit %q", inj, "\r\r")
	}
}

// CloseRun resolves a stalled TUI run's disposition directly: the status
// moves to the outcome before any later relaunch, and its exact container is
// retained until DeleteRun or expiry.
func TestCloseRunResolvesStalledRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StallThreshold = 500 * time.Millisecond
		cfg.PollInterval = 20 * time.Millisecond
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		if err := e.sched.Start(ctx); err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	t.Cleanup(func() { cancel(); <-startDone })

	run, _ := e.launchFake(t, "task")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)

	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun on stalled run: %v", err)
	}
	r := e.waitStoreStatus(t, run.ID, domain.RunMerged)
	if r.FinishedAt == nil {
		t.Fatal("closed session must have FinishedAt")
	}
	e.waitEnded(t, run.ID)
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("the closed session kept its container")
	}
	if err := e.sched.DeleteRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
}

func TestReleaseRefusesUnsupervisedActiveRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, container := e.launchFake(t, "active before recovery")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	recovered := e.newScheduler(t, e.rt, newFakePTY())
	if err := recovered.Release(ctx, run.ID, e.member.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("unsupervised active Release = %v, want invalid transition", err)
	}
	if e.rt.byName(string(run.ID)) != container || container.currentState() != "running" {
		t.Fatal("unsupervised active release stopped container")
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

func syntheticDestroyPendingRun(t *testing.T, e *testEnv, task string) *domain.Run {
	t.Helper()
	run, c := e.launchFake(t, task)
	if err := e.rt.Pause(t.Context(), c.id); err != nil {
		t.Fatalf("freeze the synthetic session: %v", err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	if err := e.sched.writeSidecar(sidecar{
		RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
		DestroyPending: true, RunUser: unknownRecoveryRunUser,
	}); err != nil {
		t.Fatalf("write synthetic sidecar: %v", err)
	}
	if _, err := e.db.UpdateRunStatus(t.Context(), run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatalf("end the synthetic session: %v", err)
	}
	return run
}

func TestReleaseRetriesTerminalCreationKeyCleanup(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := syntheticDestroyPendingRun(t, e, "release pending cleanup")
	recovered := e.newScheduler(t, e.rt, newFakePTY())
	if err := recovered.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release destroy-pending session: %v", err)
	}
	if _, readErr := recovered.readSidecar(run.ID); e.rt.byName(string(run.ID)) != nil || !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal("release left creation-key container or owner")
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
}

func activeDestroyPendingRun(t *testing.T, e *testEnv, task string) *domain.Run {
	t.Helper()
	run, c := e.launchFake(t, task)
	if err := e.rt.Pause(t.Context(), c.id); err != nil {
		t.Fatalf("freeze the synthetic session: %v", err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("read active sidecar: %v", err)
	}
	sc.ContainerID = ""
	sc.Retained = false
	sc.RetainedUntil = nil
	sc.DestroyPending = true
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatalf("write active pending sidecar: %v", err)
	}
	return run
}

func TestKillUnsupervisedActiveEmptyCIDDestroyPendingSidecar(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := activeDestroyPendingRun(t, e, "kill active synthetic pending")
	recovered := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = recovered.Close() })

	if err := recovered.Kill(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("startup Kill: %v", err)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun after startup Kill: %v", err)
	}
	if row.Status != domain.RunInterrupted {
		t.Fatalf("row after startup Kill = %s, want interrupted cleanup result", row.Status)
	}
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("startup Kill left the active pending container")
	}
	recovered.mu.Lock()
	owner := recovered.runs[run.ID]
	recovered.mu.Unlock()
	if owner != nil {
		t.Fatalf("startup Kill left an active pending owner: %+v", owner)
	}
	if _, err := os.Stat(recovered.sidecarPath(run.ID)); !os.IsNotExist(err) {
		t.Fatalf("active pending sidecar after startup Kill: %v", err)
	}
}

func TestDeleteUnsupervisedActiveEmptyCIDDestroyPendingSidecar(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := activeDestroyPendingRun(t, e, "delete active synthetic pending")
	recovered := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = recovered.Close() })

	if err := recovered.DeleteRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("startup DeleteRun: %v", err)
	}
	if _, err := e.db.GetRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRun after startup DeleteRun: %v, want store.ErrNotFound", err)
	}
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("startup DeleteRun left the active pending container")
	}
	if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("startup DeleteRun left checkout: %v", err)
	}
	if _, err := os.Stat(recovered.sidecarPath(run.ID)); !os.IsNotExist(err) {
		t.Fatalf("active pending sidecar after startup DeleteRun: %v", err)
	}
}

func TestKillUnsupervisedEmptyCIDDestroyPendingSidecar(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := syntheticDestroyPendingRun(t, e, "kill synthetic pending")
	recovered := e.newScheduler(t, e.rt, newFakePTY())

	if err := recovered.Kill(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("startup Kill: %v", err)
	}
	recovered.mu.Lock()
	entry := recovered.runs[run.ID]
	recovered.mu.Unlock()
	if entry == nil || entry.end == nil || e.rt.byName(string(run.ID)) == nil {
		t.Fatal("startup Kill did not leave the ended session's sandbox to its end")
	}
	recovered.runEnd(entry)
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("the end left the synthetic pending container")
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun after the end: %v", err)
	}
	if row.Status != domain.RunMerged || row.Reason != "closed" {
		t.Fatalf("row after the end = %+v, want the merged row as it was", row)
	}
	if _, err := os.Stat(recovered.sidecarPath(run.ID)); !os.IsNotExist(err) {
		t.Fatalf("synthetic sidecar after the end: %v", err)
	}
}

func TestDeleteUnsupervisedEmptyCIDDestroyPendingSidecar(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := syntheticDestroyPendingRun(t, e, "delete synthetic pending")
	recovered := e.newScheduler(t, e.rt, newFakePTY())

	if err := recovered.DeleteRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("startup DeleteRun: %v", err)
	}
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("startup DeleteRun left the synthetic pending container")
	}
	if _, err := e.db.GetRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRun after startup DeleteRun: %v, want store.ErrNotFound", err)
	}
	if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("startup DeleteRun left checkout: %v", err)
	}
	if _, err := os.Stat(recovered.sidecarPath(run.ID)); !os.IsNotExist(err) {
		t.Fatalf("synthetic sidecar after startup DeleteRun: %v", err)
	}
}

func TestCloseRunWithoutRetentionCommitsAndPublishes(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "no-retention close")

	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	waitFor(t, "container destroyed", func() bool {
		return e.rt.byName(string(run.ID)) == nil
	})
	waitFor(t, "supervision released", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil
	})
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "cloudfield: no-retention close" {
		t.Fatalf("commits = %v", got)
	}
	if e.git.publishedCount(run.ID) == 0 {
		t.Fatal("session branch was not published")
	}
	if _, err := os.Stat(e.sched.sidecarPath(run.ID)); !os.IsNotExist(err) {
		t.Fatalf("sidecar after no-retention close: %v", err)
	}
}

// refusingOnceStore refuses the first status write a member's close makes.
type refusingOnceStore struct {
	store.Store
	refused atomic.Bool
}

func (s *refusingOnceStore) FinishRunByMember(ctx context.Context, id domain.RunID, status domain.RunStatus, reason string, activity domain.RunActivity, startedAt, finishedAt *time.Time) (store.RunStatusStamp, error) {
	if s.refused.CompareAndSwap(false, true) {
		return store.RunStatusStamp{}, errors.New("test: status transition failed")
	}
	return s.Store.FinishRunByMember(ctx, id, status, reason, activity, startedAt, finishedAt)
}

// A status write the store refuses once the agent has stopped is tried
// again, never undone: the close answers, and the end goes through.
func TestARefusedStatusWriteIsTriedAgain(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "refused status write")
	refusing := &refusingOnceStore{Store: e.db}
	e.sched.cfg.Store = refusing
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitEnded(t, run.ID)
	if row := e.waitStoreStatus(t, run.ID, domain.RunMerged); !refusing.refused.Load() || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("refused %v, row %s, container kept %v; want the refused write tried again and the container gone", refusing.refused.Load(), row.Status, e.rt.byName(string(run.ID)) != nil)
	}
}

// A finished run is re-labeled in place by the close disposition, and a
// second close at the same outcome is a no-op. The member closing it has
// dealt with it, so an unopened exit ends opened and stays so.
func TestCloseRunRelabelsFinishedRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	run, c := e.launchFake(t, "task")
	// The completion event is published after the row changes, so a
	// subscription opened once the row reads completed can still receive it.
	sub := e.subscribe(t)
	c.exitNow(0)
	waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	if row := e.waitStoreStatus(t, run.ID, domain.RunCompleted); !row.FinishUnopened {
		t.Fatal("an exit nobody asked for left the finish opened")
	}

	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun completed to abandoned: %v", err)
	}
	if p := expectOnlyStatusEvent(t, sub, run.ID, domain.RunAbandoned); p.FinishUnopened {
		t.Fatalf("close event = %+v, want a member's close to leave the finish opened", p)
	}
	if row := e.waitStoreStatus(t, run.ID, domain.RunAbandoned); row.FinishUnopened {
		t.Fatal("a member's close of an unopened run left it unopened")
	}
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun abandoned to merged: %v", err)
	}
	if row := e.waitStoreStatus(t, run.ID, domain.RunMerged); row.FinishUnopened {
		t.Fatal("a member's close of an opened session left it unopened")
	}
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun at the same outcome: %v", err)
	}
}

// A member's close or kill of a run that already finished changes no status
// and still opens its finish, telling clients once: on the relabel's
// run.status when the act relabels the row, else with run.finish_opened.
func TestMemberDismissalOpensAnAlreadyFinishedRun(t *testing.T) {
	t.Parallel()
	dismissed := func(t *testing.T, e *testEnv, run domain.RunID, act func() error) []string {
		t.Helper()
		if row, err := e.db.GetRun(t.Context(), run); err != nil || !row.FinishUnopened {
			t.Fatalf("row before the member's act = %+v, %v; want an unopened finish", row, err)
		}
		sub := e.subscribe(t)
		if err := act(); err != nil {
			t.Fatalf("member's act: %v", err)
		}
		var got []string
		deadline := time.After(200 * time.Millisecond)
		for done := false; !done; {
			select {
			case ev := <-sub.Events():
				switch p := ev.Payload.(type) {
				case events.RunStatusPayload:
					got = append(got, fmt.Sprintf("%s %s unopened=%v by %s", ev.Type, p.To, p.FinishUnopened, ev.ActorID))
				case events.RunFinishOpenedPayload, events.RunOutcomeSeenPayload:
					got = append(got, fmt.Sprintf("%s by %s", ev.Type, ev.ActorID))
				}
			case <-deadline:
				done = true
			}
		}
		if row, err := e.db.GetRun(t.Context(), run); err != nil || row.FinishUnopened {
			t.Fatalf("row after the member's act = %+v, %v; want the finish opened", row, err)
		}
		return got
	}

	t.Run("close at the outcome a kill left", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		ctx := t.Context()
		run, _ := e.launchFake(t, "killed without an actor")
		if err := e.sched.Kill(ctx, run.ID, ""); err != nil {
			t.Fatalf("Kill without an actor: %v", err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
		waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
		got := dismissed(t, e, run.ID, func() error {
			return e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned)
		})
		if want := []string{fmt.Sprintf("run.finish_opened by %s", e.member.ID)}; !slices.Equal(got, want) {
			t.Fatalf("events = %v, want %v", got, want)
		}
	})
	t.Run("kill after an exit", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		ctx := t.Context()
		run, c := e.launchFake(t, "exited on its own")
		c.exitNow(0)
		e.waitStoreStatus(t, run.ID, domain.RunCompleted)
		waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
		got := dismissed(t, e, run.ID, func() error { return e.sched.Kill(ctx, run.ID, e.member.ID) })
		if want := []string{fmt.Sprintf("run.finish_opened by %s", e.member.ID)}; !slices.Equal(got, want) {
			t.Fatalf("events = %v, want %v", got, want)
		}
	})
}

func TestCloseRunRelabelsWhileExitCleanupFinalizes(t *testing.T) {
	t.Parallel()
	barrier := &destroyBarrierRuntime{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	e := newTestEnv(t, func(cfg *Config) {
		barrier.Runtime = cfg.Runtime
		cfg.Runtime = barrier
	})
	t.Cleanup(barrier.releaseNow)

	run, c := e.launchFake(t, "close during exit cleanup")
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	select {
	case <-barrier.started:
	case <-time.After(waitTimeout):
		t.Fatal("container destroy did not start")
	}

	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun while finalizing: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)

	barrier.releaseNow()
	waitFor(t, "completed session removed from supervision", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil
	})
}

func TestInjectLiveStalledNeedsAttention(t *testing.T) {
	t.Parallel()
	const stallThreshold = 500 * time.Millisecond
	e := newTestEnv(t, func(cfg *Config) {
		cfg.StallThreshold = stallThreshold
		cfg.PollInterval = 20 * time.Millisecond
	})
	sub := e.subscribe(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		if err := e.sched.Start(ctx); err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	t.Cleanup(func() { cancel(); <-startDone })

	run, c := e.launchFake(t, "task")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)

	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "keep going"}, false, nil); err != nil {
		t.Fatalf("Inject stalled: %v", err)
	}
	inj := e.pty.injected()
	if len(inj) != 1 || inj[0].message != "keep going" {
		t.Fatalf("injects = %+v", inj)
	}
	waitTimelineEvent(t, sub, run.ID, events.TimelineSteer)

	// The steer by itself does not clear the stall. Its banner is the
	// server's own output, and this agent never answers, so unparking here
	// would hide the hang for another whole threshold.
	quiet := time.After(5 * stallThreshold)
	for watching := true; watching; {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				t.Fatal("event stream closed while watching the stalled run")
			}
			p, isStatus := ev.Payload.(events.RunStatusPayload)
			if isStatus && ev.RunID == run.ID && p.To == domain.RunRunning {
				t.Fatalf("steer alone returned the session to running (%q); only the agent's own output should",
					p.Reason)
			}
		case <-quiet:
			watching = false
		}
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				c.output("got:keep going\r\n")
			}
		}
	}()
	resumed := waitStatusEvent(t, sub, run.ID, domain.RunRunning)
	if p := resumed.Payload.(events.RunStatusPayload); p.Reason != "activity resumed" {
		t.Fatalf("resume reason = %q", p.Reason)
	}
}

func TestInjectCleanExitedCompleted(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	run, c := e.launchFake(t, "task")
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	waitFor(t, "completed session removed from supervision", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		_, ok := e.sched.runs[run.ID]
		return !ok
	})

	_, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "too late"}, false, nil)
	if !errors.Is(err, ptyhost.ErrNoSession) {
		t.Fatalf("Inject completed = %v, want ErrNoSession", err)
	}
}

func TestKillAndDeleteWaitForSleepingSessionRecovery(t *testing.T) {
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "sleep before restart")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sc.AsleepSince = &now
	sc.AsleepSaved = true
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s.Close() })
	for _, end := range []func(context.Context, domain.RunID, domain.MemberID) error{s.Kill, s.DeleteRun} {
		if err := end(t.Context(), run.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "recovering") {
			t.Fatalf("end before recovery = %v", err)
		}
		if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Status.Terminal() {
			t.Fatalf("sleeping session after refused end = %+v, %v", row, err)
		}
	}
}
