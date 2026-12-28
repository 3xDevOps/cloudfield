package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestKillDuringProvisioning pins the invariant that a Kill landing while
// the run is still provisioning (e.g. mid image pull) terminates the run:
// abandoned is terminal, the launch fails, and no container survives.
func TestKillDuringProvisioning(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	ctx := t.Context()

	provisioning := make(chan struct{})
	release := make(chan struct{})
	e.rt.createHook = func() {
		close(provisioning)
		<-release
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "slow image pull", "fake", domain.LaunchTUI)
		done <- err
	}()
	<-provisioning
	ev := waitStatusEvent(t, sub, "", domain.RunProvisioning)
	runID := ev.RunID

	if err := e.sched.Kill(ctx, runID, e.member.ID); err != nil {
		t.Fatalf("Kill during provisioning: %v", err)
	}
	close(release)
	// The stop shows where it ends the launch, once the container exists.
	waitTimelineEvent(t, sub, runID, events.TimelineKill)

	if err := <-done; err == nil {
		t.Fatal("Launch must not succeed after a kill during provisioning")
	}
	aband := waitStatusEvent(t, sub, runID, domain.RunAbandoned)
	if p := aband.Payload.(events.RunStatusPayload); p.Reason != "killed" {
		t.Fatalf("abandoned reason = %q", p.Reason)
	}
	r := e.waitStoreStatus(t, runID, domain.RunAbandoned)
	if r.FinishedAt == nil {
		t.Fatal("abandoned session must have FinishedAt")
	}
	if r.Worktree == "" {
		t.Fatal("kill must preserve the worktree")
	}
	if got := e.git.commitsFor(runID); len(got) != 1 || got[0] != "wip: slow image pull" {
		t.Fatalf("commits = %v", got)
	}
	waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(runID)) == nil })
	waitFor(t, "sidecar removed", func() bool {
		_, err := os.Stat(e.sched.sidecarPath(runID))
		return os.IsNotExist(err)
	})
	// The terminal state must stick: no late provisioning step may
	// resurrect the run.
	time.Sleep(50 * time.Millisecond)
	r, err := e.db.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunAbandoned {
		t.Fatalf("run resurrected to %s after kill", r.Status)
	}
}

// TestConcurrentCloseAndKill pins that racing terminal transitions on a
// completed run resolve to one terminal status. Kill may lose after another
// terminal transition wins.
func TestConcurrentCloseAndKill(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	run, c := e.launchFake(t, "finished work")
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged) }()
	go func() { defer wg.Done(); errs[1] = e.sched.Kill(ctx, run.ID, e.member.ID) }()
	wg.Wait()

	for _, err := range errs {
		if err != nil && !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("terminal transition error = %v, want nil or ErrInvalidTransition", err)
		}
	}
	if errs[0] != nil && errs[1] != nil {
		t.Fatalf("both terminal operations failed: %v", errs)
	}
	r, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunMerged && r.Status != domain.RunAbandoned {
		t.Fatalf("terminal status = %s, want merged or abandoned", r.Status)
	}
	if r.FinishedAt == nil {
		t.Fatal("terminal session must have FinishedAt")
	}
}

// Whichever lifecycle operation wins, release cannot destroy a relaunched
// run. Both contend on the same retained container's lifecycle lock.
func TestReleaseRacingRelaunchNeverDestroysActiveRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, container := e.launchFake(t, "release versus relaunch")
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	start := make(chan struct{})
	released := make(chan error, 1)
	relaunched := make(chan error, 1)
	go func() {
		<-start
		released <- e.sched.Release(ctx, run.ID, e.member.ID)
	}()
	go func() {
		<-start
		_, err := e.sched.Relaunch(ctx, run.ID, e.member.ID)
		relaunched <- err
	}()
	close(start)
	releaseErr, relaunchErr := <-released, <-relaunched
	if relaunchErr != nil || releaseErr != nil && !errors.Is(releaseErr, ErrInvalidTransition) {
		t.Fatalf("release = %v; relaunch = %v, want the resume to go on and the release to find nothing or be refused", releaseErr, relaunchErr)
	}
	waitFor(t, "the resumed session's sandbox to run", func() bool {
		c := e.rt.byName(string(run.ID))
		return c != nil && c.currentState() == "running"
	})
	if c := e.rt.byName(string(run.ID)); c == container {
		t.Fatal("the resume reused the sandbox the close removed")
	}
}

type beforeReleaseRead struct{}

type releaseReadStore struct{ storetest.Unscoped }

func (s releaseReadStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if before, ok := ctx.Value(beforeReleaseRead{}).(func()); ok {
		before()
	}
	return s.Unscoped.GetRun(ctx, id)
}

// Delay only Release's first read. The relaunched sandbox is idle and
// eligible for a new release before that read returns.
func TestReleaseDelayedUntilAfterRelaunch(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Store = releaseReadStore{cfg.Store.(storetest.Unscoped)}
	})
	ctx := t.Context()
	run, _ := e.launchFake(t, "release before a relaunch")
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}

	var replacement *fakeContainer
	releaseCtx := context.WithValue(ctx, beforeReleaseRead{}, sync.OnceFunc(func() {
		if _, err := e.sched.Relaunch(ctx, run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitAwake(t, e.sched, run.ID)
		entry := e.entryOf(run.ID)
		waitFor(t, "the new sandbox to be idle", func() bool { return e.sched.releaseHold(entry) == "" })
		replacement = e.rt.byName(string(run.ID))
	}))
	err := e.sched.Release(releaseCtx, run.ID, e.member.ID)
	if err != nil && !errors.Is(err, ErrInvalidTransition) {
		t.Fatal(err)
	}
	if replacement == nil || e.rt.byName(string(run.ID)) != replacement || replacement.currentState() != "running" {
		t.Fatal("the delayed release did not leave the replacement sandbox running")
	}
}

func TestReleaseKeepsItsTargetThroughSleep(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.Store = rowReadStore{cfg.Store}
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	instance := e.sched.Sandbox(run.ID).Instance
	ctx := context.WithValue(t.Context(), afterRowRead{}, sync.OnceFunc(func() {
		e.sleepRun(t, run.ID)
	}))
	if err := e.sched.ReleaseSandbox(ctx, run.ID, e.member.ID, instance); err != nil {
		t.Fatalf("release after sleep: %v", err)
	}
	e.waitReleased(t, run.ID)
}

func TestReleaseDuringAccountMoveWithSameRuntimeID(t *testing.T) {
	t.Parallel()
	e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Store = rowReadStore{cfg.Store}
	})
	e.rt.mu.Lock()
	e.rt.idByName = true
	e.rt.mu.Unlock()
	run := e.launchOwn(t)
	original := e.rt.byName(string(run.ID))
	entry := e.entryOf(run.ID)
	var replacement *fakeContainer
	ctx := context.WithValue(t.Context(), afterRowRead{}, sync.OnceFunc(func() {
		e.switchLogin(t, run.ID, second)
		e.report(t, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle})
		waitFor(t, "the replacement to be idle", func() bool { return e.sched.releaseHold(entry) == "" })
		replacement = e.rt.byName(string(run.ID))
		if replacement == nil || replacement == original || replacement.id != original.id || e.entryOf(run.ID) != entry {
			t.Fatal("the account move did not replace the sandbox on the same entry and runtime ID")
		}
	}))
	if err := e.sched.Release(ctx, run.ID, e.member.ID); !errors.Is(err, ErrSandboxChanged) {
		t.Errorf("release across an account move = %v, want ErrSandboxChanged", err)
	}
	if replacement == nil || e.rt.byName(string(run.ID)) != replacement || replacement.currentState() != "running" {
		t.Fatal("the replacement sandbox did not stay running")
	}
}

func TestKillSucceedsWhenContainerIsAlreadyGone(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.rt.stopErr = runtime.ErrNotFound
	run, c := e.launchFake(t, "already gone")

	if err := e.sched.Kill(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	c.exitNow(137)
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
}

// TestRecoveryReissuesPersistedKill pins that a kill persisted to the
// sidecar but interrupted by a reboot is re-issued when supervision
// resumes: the durable kill_requested flag is the whole point of the
// sidecar (§6.6).
func TestRecoveryReissuesPersistedKill(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)

	run, _ := e.launchFake(t, "killed mid reboot")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The server died after persisting kill_requested but before stopping
	// the container.
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("readSidecar: %v", err)
	}
	sc.KillRequested = true
	data, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal sidecar: %v", err)
	}
	if err := os.WriteFile(e.sched.sidecarPath(run.ID), data, 0o644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}

	s2 := e.newScheduler(t, e.rt, newFakePTY())
	startScheduler(t, s2)

	ev := waitStatusEvent(t, sub, run.ID, domain.RunAbandoned)
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "killed" {
		t.Fatalf("abandoned reason = %q", p.Reason)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
}

// TestRecoveryDestroysProvisioningContainer pins that recovery of a run
// that died mid-provisioning consults the sidecar and destroys the
// container it names instead of leaking it (the wide crash window spans
// Attach/StartSession/StartDiffWatch).
func TestRecoveryDestroysProvisioningContainer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "halfway there",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	path, branch, err := e.git.CreateRunCheckout(ctx, e.ws.ID, r.ID, "main", r.Task, "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	r.Worktree, r.Branch = path, branch
	if uerr := e.db.SetRunCheckout(ctx, r.ID, r.Worktree, r.Branch); uerr != nil {
		t.Fatalf("SetRunCheckout: %v", uerr)
	}
	if _, uerr := e.db.UpdateRunStatus(ctx, r.ID, domain.RunProvisioning, "", "", nil, nil); uerr != nil {
		t.Fatalf("UpdateRunStatus: %v", uerr)
	}
	cid, err := e.rt.Create(ctx, runtime.Spec{
		Name: string(r.ID), Image: "busybox:1.36", Command: []string{"fake-agent"},
		WorktreeHostPath: path, WorktreeMountPath: "/workspace", TTY: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if serr := e.rt.Start(ctx, cid); serr != nil {
		t.Fatalf("Start: %v", serr)
	}
	data, err := json.Marshal(sidecar{
		RunID: string(r.ID), ContainerID: string(cid),
		WorkspaceID: string(e.ws.ID),
	})
	if err != nil {
		t.Fatalf("marshal sidecar: %v", err)
	}
	if err := os.WriteFile(e.sched.sidecarPath(r.ID), data, 0o644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}

	startScheduler(t, e.sched)
	e.waitStoreStatus(t, r.ID, domain.RunInterrupted)
	waitFor(t, "orphaned container destroyed", func() bool { return e.rt.byName(string(r.ID)) == nil })
	if got := e.git.commitsFor(r.ID); len(got) != 1 || got[0] != "wip: halfway there" {
		t.Fatalf("commits = %v", got)
	}
	if e.git.publishedCount(r.ID) == 0 {
		t.Fatal("branch not published during recovery")
	}
	waitFor(t, "sidecar removed", func() bool {
		_, err := os.Stat(e.sched.sidecarPath(r.ID))
		return os.IsNotExist(err)
	})
}

// TestSweepSkipsCheckoutSharedWithActiveRun pins that checkout GC never
// removes a checkout an active (relaunched) run is still working in, even
// when the old terminal row that names it has expired.
func TestSweepSkipsCheckoutSharedWithActiveRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	old := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "interrupted",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, old); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	path, branch, err := e.git.CreateRunCheckout(ctx, e.ws.ID, old.ID, "main", old.Task, "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	old.Worktree, old.Branch = path, branch
	if uerr := e.db.SetRunCheckout(ctx, old.ID, old.Worktree, old.Branch); uerr != nil {
		t.Fatalf("SetRunCheckout: %v", uerr)
	}
	finished := time.Now().UTC().Add(-2 * time.Hour)
	if _, uerr := e.db.UpdateRunStatus(ctx, old.ID, domain.RunInterrupted, "", "", nil, &finished); uerr != nil {
		t.Fatalf("UpdateRunStatus: %v", uerr)
	}
	// A leftover active row still names the old checkout (the pre-fix
	// shared-tree case). GC must not reclaim it.
	relaunched := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: old.Task,
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning,
		Branch: branch, Worktree: path,
	}
	if cerr := e.db.CreateRun(ctx, relaunched); cerr != nil {
		t.Fatalf("CreateRun relaunched: %v", cerr)
	}

	e.sched.sweepKept(t, ctx)

	if _, serr := os.Stat(path); serr != nil {
		t.Fatalf("shared checkout removed under the live session: %v", serr)
	}
	oldAgain, err := e.db.GetRun(ctx, old.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if oldAgain.Worktree == "" {
		t.Fatal("old session's worktree cleared while the checkout is still in use")
	}
}

// TestSweepRechecksInMemoryLifecycle prevents checkout GC from trusting a
// stale terminal row after the same run has been reopened in memory.
func TestSweepSkipsReopenedCheckoutFromStaleTerminalSnapshot(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "reopened",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	path, branch, err := e.git.CreateRunCheckout(ctx, e.ws.ID, run.ID, "main", run.Task, "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	run.Worktree, run.Branch = path, branch
	if updateErr := e.db.SetRunCheckout(ctx, run.ID, run.Worktree, run.Branch); updateErr != nil {
		t.Fatalf("SetRunCheckout: %v", updateErr)
	}
	finished := time.Now().UTC().Add(-2 * time.Hour)
	if _, statusErr := e.db.UpdateRunStatus(ctx, run.ID, domain.RunInterrupted, "", "", nil, &finished); statusErr != nil {
		t.Fatalf("UpdateRunStatus: %v", statusErr)
	}
	entry := &supervised{
		runID: run.ID, workspaceID: run.WorkspaceID, containerID: "retained-container",
		status: domain.RunRunning, launchMode: domain.LaunchTUI, done: make(chan struct{}),
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID] = entry
	e.sched.mu.Unlock()

	e.sched.sweepKept(t, ctx)

	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("reopened checkout removed from stale terminal snapshot: %v", statErr)
	}
	fresh, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if fresh.Worktree != path {
		t.Fatalf("reopened worktree = %q, want %q", fresh.Worktree, path)
	}
}

// TestKillRacingAgentExit pins that a Kill made while an exit's end saves
// the work succeeds, as it does for an ended session, and the session ends
// as it exited.
func TestKillRacingAgentExit(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	ctx := t.Context()

	var entered sync.Once
	inCommit := make(chan struct{})
	release := make(chan struct{})
	e.git.commitHook = func(domain.RunID, string) {
		entered.Do(func() { close(inCommit) })
		<-release
	}

	run, c := e.launchFake(t, "exit vs kill")
	c.exitNow(0)
	<-inCommit // finalize is past its early snapshot, blocked in CommitAll

	err := e.sched.Kill(ctx, run.ID, e.member.ID)
	close(release)
	if err != nil {
		t.Fatalf("Kill of a session whose exit is ending it = %v, want success", err)
	}

	waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
}
