package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// stubUpdates records how often the poll loop gave it a turn.
type stubUpdates struct{ ticks chan struct{} }

func (s *stubUpdates) Tick(context.Context) {
	select {
	case s.ticks <- struct{}{}:
	default:
	}
}

// A working run holds a scheduled update back: restarting is safe for the
// run itself, but the terminals attached to it are not worth dropping
// while somebody is working. That remains true while an alive agent is
// stalled at needs-attention; it can resume and its terminal is still live.
func TestBusyCountsAWorkingRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if got := e.sched.Busy(t.Context()); !got.Idle() {
		t.Fatalf("busy on an empty scheduler = %+v, want idle", got)
	}
	run, c := e.launchFake(t, "keep the server busy")
	got := e.sched.Busy(t.Context())
	if got.Idle() || got.Runs != 1 {
		t.Fatalf("busy with a live session = %+v, want 1 working run", got)
	}

	if _, err := e.db.UpdateRunStatus(t.Context(), run.ID, domain.RunNeedsAttention, "stalled: no output", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if got = e.sched.Busy(t.Context()); got.Idle() || got.Runs != 1 {
		t.Fatalf("busy with a live stalled run = %+v, want 1 working run", got)
	}

	c.exitNow(0)
	completed := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if completed.FinishedAt == nil {
		t.Fatal("completed session must have FinishedAt")
	}
	if got = e.sched.Busy(t.Context()); !got.Idle() {
		t.Fatalf("busy with a completed session = %+v, want idle", got)
	}
}

// A paused run is a frozen container: nothing is working inside it and it
// survives a restart like any other, so it is reported but does not hold
// an update back. Pause is a flag, not a status, so the run is still
// `running` in the store and this is the only thing that separates them.
func TestBusyDoesNotCountAPausedRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, c := e.launchFake(t, "pause me")
	defer c.exitNow(0)

	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if stored.Status != domain.RunRunning {
		t.Fatalf("paused session status = %q, want it to still be running", stored.Status)
	}
	got := e.sched.Busy(t.Context())
	if !got.Idle() {
		t.Fatalf("busy with only a paused session = %+v, want idle", got)
	}
	if got.Paused != 1 || got.Runs != 0 {
		t.Fatalf("busy = %+v, want the session counted as paused, not working", got)
	}

	// Resuming puts it back to work and the update waits again.
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got = e.sched.Busy(t.Context()); got.Idle() || got.Runs != 1 {
		t.Fatalf("busy after resume = %+v, want 1 working run", got)
	}
}

// An interactive shell has no container to reattach to after a restart, so
// it holds an update back the way a working run does. The counter's next
// producer is the member terminal (Step 2); workspace shells are gone.
func TestBusyCountsAnOpenInteractiveShell(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	release := e.sched.holdShell()
	got := e.sched.Busy(t.Context())
	if got.Idle() || got.Shells != 1 {
		t.Fatalf("busy with an open shell = %+v, want 1 shell", got)
	}
	release()
	if got = e.sched.Busy(t.Context()); !got.Idle() {
		t.Fatalf("busy after the shell closed = %+v, want idle", got)
	}
}

// The poll loop is what drives a scheduled update, so it must give the
// service a turn every interval.
func TestPollLoopTicksTheUpdateService(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.PollInterval = 10 * time.Millisecond })
	svc := &stubUpdates{ticks: make(chan struct{}, 4)}
	e.sched.UseUpdates(svc)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = e.sched.Start(ctx) }()

	select {
	case <-svc.ticks:
	case <-time.After(waitTimeout):
		t.Fatal("the poll loop never gave the update service a turn")
	}
}

// Without an attached service the poll loop simply has nothing to tell.
func TestPollLoopWithoutTheUpdateService(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.tickUpdates(t.Context())
}

// A session that has not finished launching is counted as starting until it
// runs: a restart fails it, which is all an update applied whatever is
// running waits for.
func TestBusyCountsAStartingRunUntilItRuns(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "still launching",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	for _, status := range []domain.RunStatus{domain.RunQueued, domain.RunProvisioning} {
		if status != domain.RunQueued {
			if _, err := e.db.UpdateRunStatus(ctx, r.ID, status, "", "", nil, nil); err != nil {
				t.Fatalf("UpdateRunStatus: %v", err)
			}
		}
		if got := e.sched.Busy(ctx); got.Runs != 1 || got.Starting != 1 {
			t.Fatalf("busy with a %s session = %+v, want 1 run that is starting", status, got)
		}
	}
	if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	if got := e.sched.Busy(ctx); got.Runs != 1 || got.Starting != 0 {
		t.Fatalf("busy with a running session = %+v, want 1 run and none starting", got)
	}
}

// A launch is starting from its admission, before its session exists, until
// its claim is released once the agent has started.
func TestBusyCountsAnAdmittedLaunchWithNoSessionYet(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	launch, wake := &memoryClaim{op: opLaunch}, &memoryClaim{op: opWake}
	e.sched.capacityGate <- struct{}{}
	e.sched.memoryClaims = append(e.sched.memoryClaims, launch, wake)
	<-e.sched.capacityGate
	if got := e.sched.Busy(t.Context()); got.Runs != 0 || got.Starting != 2 {
		t.Fatalf("busy with an admitted launch and wake = %+v, want no run and 2 starting", got)
	}
	e.sched.capacityGate <- struct{}{}
	e.sched.memoryClaims = nil
	<-e.sched.capacityGate
	if got := e.sched.Busy(t.Context()); got.Starting != 0 {
		t.Fatalf("busy once the launch has started = %+v, want none starting", got)
	}
}
