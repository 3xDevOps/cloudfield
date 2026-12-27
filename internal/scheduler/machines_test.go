package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type fakeMachines struct {
	answer string
	err    error
	needs  []MachineNeed
}

func (f *fakeMachines) Pick(_ context.Context, need MachineNeed) (string, error) {
	f.needs = append(f.needs, need)
	return f.answer, f.err
}

// newMachineEnv is an environment with one joined machine, called rack, in
// mode.
func newMachineEnv(t *testing.T, mode domain.HostMode) (*testEnv, *fakeMachines, *domain.Host) {
	t.Helper()
	machines := &fakeMachines{}
	e := newTestEnv(t, func(c *Config) { c.WorkerSessions, c.Machines = &fakeWorkerSessions{}, machines })
	h := joinMachine(t, e, mode)
	machines.answer = string(h.ID)
	return e, machines, h
}

func joinMachine(t *testing.T, e *testEnv, mode domain.HostMode) *domain.Host {
	t.Helper()
	if err := e.db.SetHostJoinCode(t.Context(), "hash", time.Now().Add(time.Hour), 1); err != nil {
		t.Fatal(err)
	}
	h := &domain.Host{Name: "rack", PublicKey: testPublicKey(t)}
	if err := e.db.JoinHost(t.Context(), "hash", h, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.UpdateHost(t.Context(), h.ID, domain.HostChange{Mode: &mode}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	return h
}

func (e *testEnv) launchLimited(t *testing.T, opts domain.LaunchOptions) (*domain.Run, error) {
	t.Helper()
	opts.Limits = domain.RunLimits{CPUs: 1.5, MemoryBytes: 2 << 30}
	return e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "fake", domain.LaunchTUI, opts)
}

func TestALaunchStoresTheMachineItWasGiven(t *testing.T) {
	t.Parallel()
	e, machines, h := newMachineEnv(t, domain.HostOn)
	run, err := e.launchLimited(t, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, readErr := e.db.PlacedMachine(t.Context(), run.ID); readErr != nil || got != string(h.ID) {
		t.Fatalf("PlacedMachine = %q, %v; want %s", got, readErr, h.ID)
	}
	if len(machines.needs) != 1 || machines.needs[0].Session != string(run.ID) || machines.needs[0].CPUMillis != 1500 || machines.needs[0].MemoryBytes != 2<<30 ||
		machines.needs[0].Pin != "" || !slices.Equal(machines.needs[0].Among, []string{string(h.ID)}) {
		t.Fatalf("picked for %+v; want one ask with the session's limits among the machine", machines.needs)
	}
	machines.err = errors.New("no view was read")
	if run, err = e.launchLimited(t, domain.LaunchOptions{}); err != nil || run.ChosenMachine != "" {
		t.Fatalf("a launch no machine was picked for: %+v, %v; want it on this server", run, err)
	}
}

// What no machine can run stays on this server without a word, and is
// refused with the reason where the launch names the machine.
func TestWhatAMachineCannotRunStaysHere(t *testing.T) {
	t.Parallel()
	refuse := func(e *testEnv, h *domain.Host, workspace, member bool) error {
		if workspace {
			return e.db.SetHostWorkspace(t.Context(), h.ID, e.ws.ID, false, "", time.Now())
		}
		return e.db.SetHostMember(t.Context(), h.ID, e.member.ID, !member, time.Now())
	}
	for name, tc := range map[string]struct {
		mode   domain.HostMode
		change func(*testEnv, *domain.Host, *domain.LaunchOptions) error
		want   string
	}{
		"origin with a query": {domain.HostOn, func(e *testEnv, _ *domain.Host, _ *domain.LaunchOptions) error {
			e.ws.Origin = "https://example.org/team/repo.git?ref=main"
			return nil
		}, "the workspace origin"},
		"existing branch": {domain.HostOn, func(_ *testEnv, _ *domain.Host, o *domain.LaunchOptions) error {
			o.Base = &domain.LaunchBase{WorkingBranch: "orders", Branch: "main"}
			return nil
		}, "it continues an existing branch"},
		"limited network": {domain.HostOn, func(_ *testEnv, _ *domain.Host, o *domain.LaunchOptions) error {
			o.Permission = domain.PermissionIsolated
			return nil
		}, "its network access is limited"},
		"a refused member": {domain.HostOn, func(e *testEnv, h *domain.Host, _ *domain.LaunchOptions) error {
			return refuse(e, h, false, true)
		}, "takes no session of this workspace or member"},
		"a refused workspace": {domain.HostOn, func(e *testEnv, h *domain.Host, _ *domain.LaunchOptions) error {
			return refuse(e, h, true, false)
		}, "takes no session of this workspace or member"},
		"a machine turned off": {domain.HostOff, func(*testEnv, *domain.Host, *domain.LaunchOptions) error { return nil }, "it is turned off"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, machines, h := newMachineEnv(t, tc.mode)
			var opts domain.LaunchOptions
			if err := tc.change(e, h, &opts); err != nil {
				t.Fatal(err)
			}
			machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, "run-0000000001", withLimits(opts))
			if err != nil || machine != "" {
				t.Fatalf("chooseMachine = %q, %v; want this server", machine, err)
			}
			opts.Machine = string(h.ID)
			_, err = e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, "run-0000000001", withLimits(opts))
			var refusal *protocol.Error
			if !errors.As(err, &refusal) || refusal.Code != protocol.CodeInvalidParams || !strings.Contains(refusal.Message, "machine rack") || !strings.Contains(refusal.Message, tc.want) {
				t.Fatalf("a pinned launch: %v; want a refusal that names rack and says %q", err, tc.want)
			}
			if len(machines.needs) != 0 {
				t.Fatalf("a machine was picked for %+v; want nothing asked", machines.needs)
			}
		})
	}
}

func withLimits(opts domain.LaunchOptions) domain.LaunchOptions {
	opts.Limits = domain.RunLimits{CPUs: 1, MemoryBytes: 1 << 30}
	return opts
}

func TestAPinnedLaunchGoesOnlyWhereItNames(t *testing.T) {
	t.Parallel()
	e, machines, h := newMachineEnv(t, domain.HostNamed)
	if machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, "run-0000000001", withLimits(domain.LaunchOptions{})); err != nil || machine != "" {
		t.Fatalf("a launch that names no machine: %q, %v; want this server", machine, err)
	}
	pinned := withLimits(domain.LaunchOptions{Machine: string(h.ID)})
	if machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, "run-0000000001", pinned); err != nil || machine != h.ID {
		t.Fatalf("a launch that names the machine: %q, %v; want %s", machine, err, h.ID)
	}
	pinned.Machine = protocol.RunMachineServer
	if machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, "run-0000000001", pinned); err != nil || machine != "" {
		t.Fatalf("a launch that names this server: %q, %v", machine, err)
	}
	if len(machines.needs) != 1 || machines.needs[0].Pin != string(h.ID) {
		t.Fatalf("picked for %+v; want the pinned launch alone", machines.needs)
	}
	pinned.Machine, machines.err = string(h.ID), errors.New("machine rack has no free memory")
	if _, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, "run-0000000001", pinned); err == nil || !strings.Contains(err.Error(), "no free memory") {
		t.Fatalf("a pin to a full machine: %v; want its reason", err)
	}
}

// A member's own switch for a machine holds for a session that is on it
// already: its next account, its resume and its next VM follow it.
func TestAnAccountChangeFollowsTheMembersMachineChoice(t *testing.T) {
	t.Parallel()
	machines, workers := &fakeMachines{}, &fakeWorkerSessions{}
	e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Machines, cfg.WorkerSessions = machines, workers
	})
	ctx := t.Context()
	h := joinMachine(t, e.testEnv, domain.HostOn)
	machines.answer = string(h.ID)
	// A member's saved environment keeps their sessions on this server.
	if err := e.db.UpdateMemberImage(ctx, e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	startScheduler(t, e.sched)
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchHeadless, withLimits(domain.LaunchOptions{}))
	if err != nil || run.ChosenMachine != h.ID {
		t.Fatalf("launch = %+v, %v; want it on %s", run, err, h.ID)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	<-e.sched.RecoveryReady()
	if err = e.db.SetHostMember(ctx, h.ID, e.member.ID, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	want := func(what string, got error) {
		t.Helper()
		if !errors.Is(got, permissions.ErrDenied) || !strings.Contains(got.Error(), "machine rack") || !strings.Contains(got.Error(), e.member.DisplayName) {
			t.Fatalf("%s: %v; want a refusal that names rack and %s", what, got, e.member.DisplayName)
		}
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want("a switch by hand", e.sched.checkSubscriptionLogin(ctx, row, second))

	e.rt.byName(string(run.ID)).exitNow(1)
	if row = e.waitStoreStatus(t, run.ID, domain.RunFailed); row.Account() != domain.AccountOf(e.member.ID) {
		t.Fatalf("the session went on as %+v; want it left on its own account", row.Account())
	}
	_, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{Account: &second})
	want("a resume on that account", err)

	workers.mu.Lock()
	workers.machine = "workers:none"
	workers.mu.Unlock()
	next := *row
	next.AccountLogin = second.Login
	_, err = e.sched.startRunContainer(ctx, &supervised{runID: run.ID}, &next, nil, nil, harness.Profile{}, nil, nil, nil)
	want("a VM on that account", err)
}

// returningWorkers has its machine take no session: Session names the
// workers until BackToServer, whose error is back.
type returningWorkers struct {
	*fakeWorkerSessions
	rt    *fakeRuntime
	back  error
	asked int
}

func (r *returningWorkers) BackToServer(context.Context, domain.RunID) error {
	r.asked++
	if r.back != nil {
		return r.back
	}
	r.mu.Lock()
	r.machine = ""
	r.mu.Unlock()
	r.rt.mu.Lock()
	r.rt.createErr = nil
	r.rt.mu.Unlock()
	return nil
}

// A launch whose machine did not take it goes on on this server, once. One
// that named its machine, and one the machine may have made something of,
// end with the reason.
func TestALaunchItsMachineDidNotTakeStartsHere(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pinned bool
		back   error
		asked  int
	}{
		"nothing was made":      {asked: 1},
		"it named its machine":  {pinned: true},
		"something may be made": {back: errors.New("its create may have made a sandbox"), asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workers, machines := &returningWorkers{fakeWorkerSessions: &fakeWorkerSessions{machine: "workers:none"}, back: tc.back}, &fakeMachines{}
			e := newTestEnv(t, func(c *Config) { c.WorkerSessions, c.Machines = workers, machines })
			h := joinMachine(t, e, domain.HostOn)
			machines.answer, workers.rt = string(h.ID), e.rt
			e.rt.createErr = errors.New("the machine has no room for it now")
			opts := domain.LaunchOptions{}
			if tc.pinned {
				opts.Machine = string(h.ID)
			}
			run, err := e.launchLimited(t, opts)
			if workers.asked != tc.asked {
				t.Fatalf("asked to come back %d times; want %d", workers.asked, tc.asked)
			}
			if name == "nothing was made" {
				if err != nil || run.Status != domain.RunRunning {
					t.Fatalf("launch = %+v, %v; want it running on this server", run, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "no room for it now") {
				t.Fatalf("launch: %v; want the machine's reason", err)
			}
		})
	}
}

// A launch whose first boot fails on a machine has failed at once. Its
// sandbox, whose removal stores it first, is removed after that.
func TestAFailedStartOnAMachineIsRecordedBeforeTheRemoval(t *testing.T) {
	t.Parallel()
	workers, machines := &fakeWorkerSessions{machine: "workers:none"}, &fakeMachines{}
	e := newTestEnv(t, func(c *Config) { c.WorkerSessions, c.Machines = workers, machines })
	machines.answer = string(joinMachine(t, e, domain.HostOn).ID)
	storing, stored := make(chan struct{}), make(chan struct{})
	e.rt.startErr = errors.New("mount the home: function not implemented")
	e.rt.destroyHook = func(runtime.ID) {
		select {
		case storing <- struct{}{}:
		case <-t.Context().Done():
		}
		<-stored
	}
	launched := make(chan error, 1)
	go func() { _, err := e.launchLimited(t, domain.LaunchOptions{}); launched <- err }()
	select {
	case err := <-launched:
		if err == nil || !strings.Contains(err.Error(), "function not implemented") {
			t.Fatalf("launch: %v; want the start's own error", err)
		}
	case <-storing:
		t.Fatal("the sandbox was being removed before the launch had failed")
	case <-time.After(20 * time.Second):
		t.Fatal("the launch did not end")
	}
	runs, err := e.db.ListRunsByWorkspace(t.Context(), e.ws.ID)
	if err != nil || len(runs) != 1 || runs[0].Status != domain.RunFailed || !strings.Contains(runs[0].Reason, "function not implemented") {
		t.Fatalf("sessions = %+v, %v; want one failed with its reason", runs, err)
	}
	select {
	case <-storing:
		close(stored)
	case <-time.After(20 * time.Second):
		t.Fatal("the sandbox is not removed")
	}
	waitFor(t, "the removal to end", func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return len(e.rt.containers) == 0
	})
}

// A launch that fails with the answer to its create lost has no sandbox
// that it knows of. What the machine made is found and removed all the
// same, with no server restart.
func TestASandboxWhoseCreateWasNotAnsweredIsRemoved(t *testing.T) {
	t.Parallel()
	for _, pinned := range []bool{false, true} {
		workers := &returningWorkers{fakeWorkerSessions: &fakeWorkerSessions{machine: "workers:none"}, back: errors.New("its create may have made a sandbox")}
		machines := &fakeMachines{}
		e := newTestEnv(t, func(c *Config) { c.WorkerSessions, c.Machines = workers, machines })
		h := joinMachine(t, e, domain.HostOn)
		machines.answer, workers.rt = string(h.ID), e.rt
		e.rt.createErr = errors.New("the link ended before the answer")
		var opts domain.LaunchOptions
		if pinned {
			opts.Machine = string(h.ID)
		}
		opts.Created = func(id domain.RunID) {
			e.rt.mu.Lock()
			defer e.rt.mu.Unlock()
			e.rt.containers["fc-unanswered"] = &fakeContainer{id: "fc-unanswered", spec: runtime.Spec{CreationKey: string(id)}, state: "created", done: make(chan struct{})}
		}
		if _, err := e.launchLimited(t, opts); err == nil || !strings.Contains(err.Error(), "the link ended") {
			t.Fatalf("pinned %v: launch: %v; want the create's error", pinned, err)
		}
		waitFor(t, "the sandbox to be removed", func() bool {
			e.rt.mu.Lock()
			defer e.rt.mu.Unlock()
			return len(e.rt.containers) == 0
		})
	}
}

func TestClosingAJoinedSessionRetriesItsSaveBeforeRemoval(t *testing.T) {
	for _, failure := range []string{"commit", "publish", "both", "asleep", "capture", "refusal", "local", "hosted"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			clock, advance := movableClock()
			machines := &fakeMachines{}
			e, vr, _, _ := newVMEnv(t, func(c *Config) {
				c.Now = clock
				if failure != "hosted" {
					c.Machines = machines
				}
				if failure != "local" {
					c.WorkerSessions = &fakeWorkerSessions{machine: "workers:none"}
				}
			})
			if failure != "local" && failure != "hosted" {
				machines.answer = string(joinMachine(t, e, domain.HostOn).ID)
			}
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{Limits: domain.RunLimits{CPUs: 1.5, MemoryBytes: 2 << 30}})
			if err != nil {
				t.Fatal(err)
			}
			if string(run.ChosenMachine) != machines.answer {
				t.Fatal("the session was not given to the machine")
			}
			e.opened(t, run.ID)
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			down := &runtime.MachineListError{Host: machines.answer, Err: errors.New("machine link lost")}
			if failure == "asleep" {
				e.sleepRun(t, run.ID)
			}
			if failure == "capture" {
				vr.setDown(e.container(t, run.ID).id, true)
			}
			if failure == "asleep" || failure == "capture" {
				vr.mu.Lock()
				vr.bootErr = down
				vr.mu.Unlock()
			}
			e.git.mu.Lock()
			switch failure {
			case "commit", "local", "hosted":
				e.git.commitFail = status.Error(codes.Unavailable, "machine link lost")
			case "publish":
				e.git.publishErr = context.DeadlineExceeded
			case "both":
				e.git.commitFail, e.git.publishErr = down, down
			case "refusal":
				e.git.publishErr = refusalOf(run)
			}
			e.git.mu.Unlock()
			if failure == "refusal" || failure == "local" || failure == "hosted" {
				if err := e.end(t, run.ID, "close"); err != nil {
					t.Fatal(err)
				}
				e.waitEnded(t, run.ID)
				return
			}
			e.rt.mu.Lock()
			e.rt.destroyErr = down
			e.rt.destroyHook = func(runtime.ID) { t.Error("attempted removal while the save was unanswered") }
			e.rt.mu.Unlock()
			_ = e.end(t, run.ID, "close")
			waitFor(t, "the end to wait for the machine", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				entry := e.sched.runs[run.ID]
				return entry != nil && entry.end != nil && entry.endDone == nil && !entry.end.RetryAt.IsZero()
			})
			sc, readErr := e.sched.readSidecar(run.ID)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if sc.Ending == nil || sc.Ending.Step != protocol.SandboxStepSave || sc.Ending.Published != "" {
				t.Errorf("recorded end after losing the link: %+v", sc.Ending)
			}
			e.git.mu.Lock()
			e.git.commitFail, e.git.publishErr = nil, nil
			e.git.mu.Unlock()
			vr.mu.Lock()
			vr.bootErr = nil
			vr.mu.Unlock()
			if failure == "capture" {
				vr.setDown(e.container(t, run.ID).id, false)
			}
			commits, publishes := e.git.commitCount(run.ID), e.git.publishedCount(run.ID)
			e.rt.mu.Lock()
			e.rt.destroyErr = nil
			e.rt.destroyHook = func(runtime.ID) {
				if e.git.commitCount(run.ID) <= commits || e.git.publishedCount(run.ID) <= publishes {
					t.Error("removed before the session's work was committed and published")
				}
			}
			e.rt.mu.Unlock()
			advance(cleanupRetryBase)
			e.sched.drainOne(t.Context())
			e.waitEnded(t, run.ID)
			if rows := e.refusals(t, run.ID); len(rows) != 0 {
				t.Fatalf("after retry: %+v", rows)
			}
		})
	}
}
