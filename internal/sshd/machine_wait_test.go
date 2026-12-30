package sshd

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

type startsOnMachines struct {
	*fakeRuns
	local domain.RunID
}

func (r startsOnMachines) StartsOnMachines() bool { return true }

func (r startsOnMachines) LaunchWithOptions(ctx context.Context, ws domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	if opts.Machine == protocol.RunMachineServer {
		return nil, &scheduler.AwakeRefusal{Room: true}
	}
	return r.fakeRuns.LaunchWithOptions(ctx, ws, member, account, task, harness, mode, opts)
}

func (r startsOnMachines) Resume(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	if run == r.local {
		return &scheduler.AwakeRefusal{Room: true}
	}
	return r.fakeRuns.Resume(ctx, run, actor)
}

func enableTestMachine(t *testing.T, e *testEnv) {
	t.Helper()
	h := joinTestHost(t, e, "queue-worker")
	mode := domain.HostOn
	if _, err := e.db.UpdateHost(t.Context(), h.ID, domain.HostChange{Mode: &mode}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestWaitingLaunchesStopAtLocalMemoryUntilAMachineIsEnabled(t *testing.T) {
	e := newWaitEnv(t)
	e.srv.cfg.Runs = startsOnMachines{fakeRuns: e.runs}
	for _, task := range []string{"first", "second"} {
		if got, err := e.launch(e.member.ID, protocol.RunLaunchParams{Task: task, Wait: true}); err != nil || got.Waiting == nil {
			t.Fatalf("%s: %+v, %v", task, got, err)
		}
	}
	for _, want := range []int{1, 2} {
		if want == 2 {
			enableTestMachine(t, e.testEnv)
		}
		before := e.launches()
		e.srv.startWaitingLaunches(t.Context(), time.Now().Add(time.Duration(want)*launchRetryEvery))
		if got := e.launches() - before; got != want {
			t.Fatalf("tried %d waiting launches, want %d", got, want)
		}
	}
}

func TestAWaitingLaunchOnAJoinedMachineGetsATryWhenLocalCoresAreFull(t *testing.T) {
	e := newWaitEnv(t)
	enableTestMachine(t, e.testEnv)
	local, err := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "local", MachineID: protocol.RunMachineServer, Wait: true})
	if err != nil || local.Waiting == nil {
		t.Fatalf("local: %+v, %v", local, err)
	}
	other, err := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "joined", MachineID: "host-0000000001", Wait: true})
	if err != nil || other.Waiting == nil {
		t.Fatalf("joined: %+v, %v", other, err)
	}
	e.runs.startOrder = func([]domain.RunID) []domain.RunID {
		return []domain.RunID{domain.RunID(local.Waiting.ID), domain.RunID(other.Waiting.ID)}
	}
	e.srv.cfg.Runs = startsOnMachines{fakeRuns: e.runs}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	if state := e.intent(local.Waiting.ID).State; state != domain.IntentWaiting {
		t.Fatalf("local start: %v", state)
	}
	if state := e.intent(other.Waiting.ID).State; state != domain.IntentStarted {
		t.Fatalf("joined start: %v, want started", state)
	}
}

func TestAWaitingResumeOnAJoinedMachineGetsATryWhenLocalCoresAreFull(t *testing.T) {
	e := newTestEnv(t, nil)
	enableTestMachine(t, e)
	e.runs.setErr(&scheduler.AwakeRefusal{Awake: 2, Limit: 2})
	var ids []domain.RunID
	for range 2 {
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
		if err := e.store.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, run.ID)
		e.runs.setPaused(run.ID, true)
		_, perr := callJSON(t, e, e.member.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)})
		if perr == nil || perr.Code != protocol.CodeUnavailable {
			t.Fatalf("resume: %v", perr)
		}
	}
	e.runs.setErr(nil)
	e.runs.startOrder = func([]domain.RunID) []domain.RunID { return ids }
	e.srv.cfg.Runs = startsOnMachines{fakeRuns: e.runs, local: ids[0]}
	e.srv.resumeWaiting(t.Context(), time.Now())
	if !e.srv.resumeWaitsFor(ids[0]) || e.srv.resumeWaitsFor(ids[1]) {
		t.Fatal("only the local resume should still wait")
	}
}

type recordingStarts struct {
	startsOnMachines
	ask domain.StartAsk
}

func (r *recordingStarts) StartWaits(_ context.Context, _ string, ask domain.StartAsk) error {
	r.ask = ask
	return nil
}

func TestAQueuedLaunchRecordsOnlyLocalShortages(t *testing.T) {
	for _, tc := range []struct {
		err   error
		local bool
	}{
		{scheduler.ErrMemoryPressure, true},
		{scheduler.ErrDiskFull, true},
		{scheduler.ErrCapacityUnknown, true},
		{&scheduler.AwakeRefusal{Room: true}, false},
		{&scheduler.AwakeRefusal{Awake: 2, Limit: 2}, false},
	} {
		e := newWaitEnv(t)
		enableTestMachine(t, e.testEnv)
		runs := &recordingStarts{startsOnMachines: startsOnMachines{fakeRuns: e.runs}}
		e.srv.cfg.Runs = runs
		params := protocol.RunLaunchParams{Task: "queued", WorkspaceID: string(e.ws.ID), Harness: "claude", MachineID: protocol.RunMachineServer, Wait: true}
		in, _, perr := e.srv.waitForRoom(t.Context(), e.member.ID, "", params, domain.RunLimits{}, tc.err, nil, time.Now())
		if perr != nil || in == nil || runs.ask.Run != in.ID || runs.ask.LocalRefusal != tc.local {
			t.Fatalf("after %v: %+v, %v", tc.err, runs.ask, perr)
		}
	}
}
