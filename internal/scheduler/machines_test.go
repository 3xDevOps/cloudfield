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
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type fakeMachines struct {
	answer   string
	err      error
	needs    []MachineNeed
	unpicked []string
}

func (f *fakeMachines) Unpick(session string) { f.unpicked = append(f.unpicked, session) }

func (f *fakeMachines) Pick(_ context.Context, need MachineNeed) (string, error) {
	f.needs = append(f.needs, need)
	return f.answer, f.err
}

// newMachineEnv is an environment with one joined machine, called rack, in
// mode.
func newMachineEnv(t *testing.T, mode domain.HostMode) (*testEnv, *fakeMachines, *domain.Host) {
	t.Helper()
	machines := &fakeMachines{}
	e := newTestEnv(t, func(c *Config) {
		c.WorkerSessions, c.Machines = &fakeWorkerSessions{}, machines
		hostMemoryAvailable(24 << 30)(c)
	})
	h := joinMachine(t, e, mode)
	machines.answer = string(h.ID)
	return e, machines, h
}

func joinMachine(t *testing.T, e *testEnv, mode domain.HostMode) *domain.Host {
	t.Helper()
	h := joinMachineBeforeConsent(t, e, mode)
	if err := e.db.SetHostMember(t.Context(), h.ID, e.member.ID, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	return h
}

func joinMachineBeforeConsent(t *testing.T, e *testEnv, mode domain.HostMode) *domain.Host {
	t.Helper()
	if err := e.db.SetHostJoinCode(t.Context(), "hash", time.Now().Add(time.Hour), 1, ""); err != nil {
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
		"saved environment without a copy": {domain.HostOn, func(e *testEnv, _ *domain.Host, _ *domain.LaunchOptions) error {
			e.member.Image = "aether/member-one:1"
			return nil
		}, "saved environment"},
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
			if len(machines.needs) != 1 || !slices.Equal(machines.unpicked, []string{machines.needs[0].Session}) {
				t.Fatalf("given back %v after picks %+v; want the one pick", machines.unpicked, machines.needs)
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

// A launch that ends after its pick gives the pick back, whether it was
// refused before its row was stored or failed before its machine was asked
// for a sandbox. One that starts keeps it.
func TestARefusedLaunchGivesItsPickBack(t *testing.T) {
	t.Parallel()
	e, machines, _ := newMachineEnv(t, domain.HostOn)
	if _, err := e.launchLimited(t, domain.LaunchOptions{}); err != nil || len(machines.unpicked) != 0 {
		t.Fatalf("a launch that went there: %v, given back %v; want nothing given back", err, machines.unpicked)
	}
	e.base.err = errors.New("the base cannot be read")
	if _, err := e.launchLimited(t, domain.LaunchOptions{}); err == nil {
		t.Fatal("a launch with no base succeeded")
	}
	if len(machines.needs) != 2 || !slices.Equal(machines.unpicked, []string{machines.needs[1].Session}) {
		t.Fatalf("given back %v after picks %+v; want the second", machines.unpicked, machines.needs)
	}
	e.base.err, machines.unpicked = nil, nil
	e.git.mu.Lock()
	e.git.createErr = errors.New("the checkout cannot be made")
	e.git.mu.Unlock()
	if _, err := e.launchLimited(t, domain.LaunchOptions{}); err == nil || !strings.Contains(err.Error(), "the checkout cannot be made") {
		t.Fatalf("a launch with no checkout: %v", err)
	}
	if len(machines.needs) != 3 || !slices.Equal(machines.unpicked, []string{machines.needs[2].Session}) {
		t.Fatalf("given back %v after picks %+v; want the third", machines.unpicked, machines.needs)
	}
}

func TestClosingAJoinedSessionRetriesItsSaveBeforeRemoval(t *testing.T) {
	for _, failure := range []string{"commit", "publish", "both", "slow after reconnect", "asleep", "capture", "refusal", "local", "hosted"} {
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
			case "both", "slow after reconnect":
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
			if failure == "slow after reconnect" {
				for range captureTries - 2 {
					if e.endAgain(t, run.ID) == nil {
						t.Fatal("ended while disconnected")
					}
				}
				e.git.mu.Lock()
				e.git.commitFail, e.git.publishErr = context.DeadlineExceeded, nil
				e.git.mu.Unlock()
				if end := e.endAgain(t, run.ID); end == nil || end.Published != "" || end.Step != protocol.SandboxStepSave {
					t.Fatalf("after the first slow save on reconnect: %+v", end)
				}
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
			advance(cleanupRetryMax)
			e.sched.drainOne(t.Context())
			e.waitEnded(t, run.ID)
			if rows := e.refusals(t, run.ID); len(rows) != 0 {
				t.Fatalf("after retry: %+v", rows)
			}
		})
	}
}

func TestAJoinedSessionRestartsWithTheMainServerFull(t *testing.T) {
	for _, start := range []string{"resume", "rebuild"} {
		for _, shortage := range []string{"memory", "disk"} {
			t.Run(start+"/"+shortage, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				machines := &fakeMachines{}
				e, rt := newAdmissionEnv(t, func(c *Config) {
					c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
					c.MinFreeBytes, c.filesystemCapacity = 1<<30, healthyAdmissionData
				})
				host := joinMachine(t, e, domain.HostOn)
				machines.answer = string(host.ID)
				run, err := e.launchLimited(t, domain.LaunchOptions{})
				if err != nil {
					t.Fatal(err)
				}
				if run.ChosenMachine != host.ID {
					t.Fatal("expected a session on the joined machine")
				}
				if start == "resume" {
					if err = e.end(t, run.ID, "close"); err != nil {
						t.Fatal(err)
					}
					e.waitEnded(t, run.ID)
					_, reopen := e.sched.CloseStarts(ctx, true)
					_, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{})
					reopen()
					if !errors.Is(err, ErrServerUpdating) {
						t.Fatalf("resume during update: %v", err)
					}
				} else {
					if err = e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
						t.Fatal(err)
					}
					e.waitReleased(t, run.ID)
				}
				full := healthyAdmissionHost()
				if shortage == "memory" {
					full.MemoryAvailableBytes = 1
				} else {
					full.Filesystems[0].FreeBytes = 1
				}
				rt.setHost(full)
				if _, err = e.launchLimited(t, domain.LaunchOptions{Machine: protocol.RunMachineServer}); !IsCapacityRefusal(err) {
					t.Fatalf("local start under %s pressure: %v", shortage, err)
				}
				if start == "resume" {
					_, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{})
				} else {
					err = e.sched.Resume(ctx, run.ID, e.member.ID)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got := waitBuilt(t, e.sched, run.ID); got.State != protocol.SandboxAwake {
					t.Fatalf("sandbox after %s: %+v", start, got)
				}
				if row, readErr := e.db.GetRun(ctx, run.ID); readErr != nil || row.ChosenMachine != host.ID {
					t.Fatalf("placement after %s: %v, %v", start, row, readErr)
				}
			})
		}
	}
}

func TestOnlySessionsHereCountAgainstTheServersCores(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 4, true }
	t.Cleanup(func() { hostCores = cores })
	e, _, host := newMachineEnv(t, domain.HostOn)
	settings := domain.AwakeSettings{CPUFloor: 1.5, HostCPUReserve: 1}
	e.setAwake(t, settings)
	launch := func(machine string) *domain.Run {
		t.Helper()
		run, err := e.launchLimited(t, domain.LaunchOptions{Machine: machine})
		if err != nil {
			t.Fatalf("launch on %q: %v", machine, err)
		}
		if machine == protocol.RunMachineServer && run.ChosenMachine != "" || machine != protocol.RunMachineServer && run.ChosenMachine != host.ID {
			t.Fatalf("launch on %q chose %q", machine, run.ChosenMachine)
		}
		return run
	}
	launch(protocol.RunMachineServer)
	launch(protocol.RunMachineServer)
	if load, err := e.sched.Here(t.Context()); err != nil || !strings.Contains(load.Full, "2 awake sessions") {
		t.Errorf("main machine offered for a third local start: %+v, %v", load, err)
	}
	hold, err := e.sched.admitLaunch(t.Context(), domain.StartAsk{Member: e.member.ID, OnMachine: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.takeLocalCores(t.Context(), nil, hold); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("return to a full main machine: %v", err)
	}
	hold.release()
	joined := launch(string(host.ID))
	launch("")
	if err := e.end(t, joined.ID, "close"); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, joined.ID)
	if _, err := e.sched.ResumeSession(t.Context(), joined.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitAwake(t, e.sched, joined.ID)
	settings.MaxAwakeSessions = 4
	e.setAwake(t, settings)
	var refused *AwakeRefusal
	if _, err := e.launchLimited(t, domain.LaunchOptions{Machine: string(host.ID)}); !errors.As(err, &refused) || refused.Room || refused.Awake != 4 {
		t.Fatalf("joined start at the awake limit: %v", err)
	}
	settings.MaxAwakeSessions = 0
	settings.CPUFloor = 1
	e.setAwake(t, settings)
	if load, err := e.sched.Here(t.Context()); err != nil || load.Full != "" {
		t.Fatalf("main machine with cores free: %+v, %v", load, err)
	}
	launch(protocol.RunMachineServer)
	if _, err := e.launchLimited(t, domain.LaunchOptions{Machine: protocol.RunMachineServer}); !errors.As(err, &refused) || !refused.Room || refused.Awake != 3 {
		t.Fatalf("local start with three local sessions: %v", err)
	}
}

func TestAJoinedSessionWakesWithTheMainServerFull(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{}
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return mr }, func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
		cfg.Machines, cfg.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
	})
	machines.answer = string(joinMachine(t, e, domain.HostOn).ID)
	ctx := t.Context()
	run := e.runOf(t, e.launchVM(t, mr, "say pong", 1<<30))
	if machine, err := e.db.PlacedMachine(ctx, run); err != nil || machine != machines.answer {
		t.Fatalf("placement: %q, %v", machine, err)
	}
	e.sleepRun(t, run)
	mr.setAvailable(100 << 20)
	if err := e.sched.WakeRun(ctx, run, e.member.ID); err != nil || e.asleep(run) {
		t.Fatalf("wake on joined machine: %v, asleep %t", err, e.asleep(run))
	}
}

func TestALaunchReturnedToTheServerKeepsRoomUntilTheAgentStarts(t *testing.T) {
	t.Parallel()
	workers, machines := &returningWorkers{fakeWorkerSessions: &fakeWorkerSessions{machine: "workers:none"}}, &fakeMachines{}
	e, rt := newACPEnv(t, func(c *Config) { c.WorkerSessions, c.Machines = workers, machines })
	machines.answer, workers.rt = string(joinMachine(t, e, domain.HostOn).ID), e.rt
	e.rt.createErr = errors.New("the machine has no room")
	room := func() uint64 {
		e.sched.capacityGate <- struct{}{}
		defer func() { <-e.sched.capacityGate }()
		var bytes uint64
		for _, claim := range e.sched.memoryClaims {
			bytes += claim.bytes
		}
		return bytes
	}
	run, open := e.launchOpening(t, rt, "")
	if workers.asked != 1 {
		t.Fatalf("asked to return %d times", workers.asked)
	}
	if got := room(); got != startupMemoryBytes {
		t.Fatalf("memory held while opening: %d, want %d", got, startupMemoryBytes)
	}
	open(nil)
	e.opened(t, run.ID)
	waitFor(t, "the returned session to release its memory claim", func() bool { return room() == 0 })
}

func TestAFullMainServerOnlyQueuesStartsThatNeedIt(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 4, true }
	t.Cleanup(func() { hostCores = cores })
	machines := &fakeMachines{}
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return mr }, func(c *Config) {
		c.VMSleepAfter = time.Nanosecond
		c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
	})
	host := joinMachine(t, e, domain.HostOn)
	ctx := t.Context()
	local := e.runOf(t, e.launchVM(t, mr, "say pong", 1<<30))
	e.sleepRun(t, local)
	machines.answer = string(host.ID)
	settings := domain.AwakeSettings{CPUFloor: 1.5, HostCPUReserve: 1}
	e.setAwake(t, settings)
	for range 2 {
		if _, err := e.launchLimited(t, domain.LaunchOptions{Machine: protocol.RunMachineServer}); err != nil {
			t.Fatal(err)
		}
	}
	var refused *AwakeRefusal
	if err := e.sched.WakeRun(ctx, local, e.member.ID); !errors.As(err, &refused) || !refused.Room {
		t.Fatalf("local wake: %v, want a wait for cores", err)
	}
	for _, pin := range []string{string(host.ID), ""} {
		got, err := e.launchLimited(t, domain.LaunchOptions{Machine: pin})
		if err != nil || got.ChosenMachine != host.ID {
			t.Fatalf("joined start with pin %q: %v, %v", pin, got, err)
		}
	}
	settings.MaxAwakeSessions = 4
	e.setAwake(t, settings)
	if _, err := e.launchLimited(t, domain.LaunchOptions{Machine: string(host.ID)}); !errors.As(err, &refused) || refused.Room || refused.Behind {
		t.Fatalf("at team limit: %v", err)
	}
	settings.MaxAwakeSessions, settings.CPUFloor = 0, 1
	e.setAwake(t, settings)
	if _, err := e.launchLimited(t, domain.LaunchOptions{}); !errors.As(err, &refused) || !refused.Behind {
		t.Fatalf("with local cores available: %v, want the older wake first", err)
	}
}

func TestAJoinedSessionClosesWithTheMainServerFull(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{}
	e, vr, _, _ := newVMEnv(t, func(c *Config) {
		c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
		hostMemoryAvailable(100 << 20)(c)
	})
	machines.answer = string(joinMachine(t, e, domain.HostOn).ID)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, withLimits(domain.LaunchOptions{}))
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	waitItems(t, e.sched, run.ID, "the turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the close to finish or wait", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run.ID]
		return entry == nil || entry.end != nil && entry.endDone == nil && !entry.end.RetryAt.IsZero()
	})
	if vr.boots.Load() != 1 || e.git.commitCount(run.ID) != 1 || e.git.publishedCount(run.ID) != 1 || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("close on the joined machine: %+v, boots %d, commits %d, publishes %d", e.sched.Sandbox(run.ID), vr.boots.Load(), e.git.commitCount(run.ID), e.git.publishedCount(run.ID))
	}
}

func TestAJoinedSessionReopensAfterItsWorkspaceOriginChanges(t *testing.T) {
	for _, tc := range []struct {
		name, pin, origin, want string
	}{
		{"joined", "", "https://example.org/repo.git?ref=main", gitengine.NoCheckoutOrigin},
		{"main", protocol.RunMachineServer, "https://example.org/repo.git?ref=main", "https://example.org/repo.git?ref=main"},
		{"allowed", "", "https://example.org/new.git", "https://example.org/new.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, _, _ := newMachineEnv(t, domain.HostOn)
			ctx := t.Context()
			if err := e.db.SetWorkspaceOrigin(ctx, e.ws.ID, "https://example.org/repo.git"); err != nil {
				t.Fatal(err)
			}
			run, err := e.launchLimited(t, domain.LaunchOptions{Machine: tc.pin})
			if err != nil {
				t.Fatal(err)
			}
			if err = e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			e.waitReleased(t, run.ID)
			if err = e.db.SetWorkspaceOrigin(ctx, e.ws.ID, tc.origin); err != nil {
				t.Fatal(err)
			}
			if err = e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			if got := waitBuilt(t, e.sched, run.ID); got.State != protocol.SandboxAwake {
				t.Fatalf("sandbox after resume: %+v", got)
			}
			e.git.mu.Lock()
			defer e.git.mu.Unlock()
			if e.git.reopenOrigins[e.ws.ID] != tc.want {
				t.Error("unexpected origin passed to the reopened checkout")
			}
		})
	}
}
func TestClosingAJoinedSessionBoundsSlowSavesWhileTheMachineAnswers(t *testing.T) {
	for _, failure := range []string{"commit", "publish", "link down"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			clock, advance := movableClock()
			machines := &fakeMachines{}
			e, _, _, _ := newVMEnv(t, func(c *Config) {
				c.Now = clock
				c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
			})
			machines.answer = string(joinMachine(t, e, domain.HostOn).ID)
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, withLimits(domain.LaunchOptions{}))
			if err != nil {
				t.Fatal(err)
			}
			e.opened(t, run.ID)
			waitItems(t, e.sched, run.ID, "the turn", turnEnded("end_turn", 1))
			e.git.mu.Lock()
			if failure == "publish" {
				e.git.publishErr = status.Error(codes.DeadlineExceeded, "publish timed out")
			} else {
				e.git.commitFail = context.DeadlineExceeded
			}
			e.git.mu.Unlock()
			if failure == "link down" {
				e.rt.mu.Lock()
				e.rt.waitErr = &runtime.MachineListError{Host: machines.answer, Err: errors.New("machine link lost")}
				e.rt.mu.Unlock()
			}
			if err = e.end(t, run.ID, "close"); err != nil {
				t.Fatal(err)
			}
			for attempt := 1; attempt <= captureTries+1; attempt++ {
				waitFor(t, "the end to complete or back off", func() bool {
					e.sched.mu.Lock()
					defer e.sched.mu.Unlock()
					entry := e.sched.runs[run.ID]
					return entry == nil || entry.end != nil && entry.endDone == nil && entry.end.Failures >= attempt
				})
				if e.entryOf(run.ID) == nil {
					if failure == "link down" || len(e.refusals(t, run.ID)) == 0 || e.rt.byName(string(run.ID)) != nil {
						t.Fatal("ended without a recorded failure, left a VM, or ended while disconnected")
					}
					return
				}
				if attempt <= captureTries {
					advance(cleanupRetryMax)
					e.sched.drainOne(t.Context())
				}
			}
			if failure != "link down" {
				t.Fatalf("still waiting after repeated save timeouts with a healthy machine: %+v", e.sched.Sandbox(run.ID))
			}
			if e.rt.byName(string(run.ID)) == nil {
				t.Fatal("removed the VM before the machine answered")
			}
			e.rt.mu.Lock()
			e.rt.waitErr = nil
			e.rt.mu.Unlock()
			e.git.mu.Lock()
			e.git.commitFail = nil
			e.git.mu.Unlock()
			advance(cleanupRetryMax)
			e.sched.drainOne(t.Context())
			e.waitEnded(t, run.ID)
			if len(e.refusals(t, run.ID)) != 0 {
				t.Fatal("save failure still recorded after reconnect")
			}
		})
	}
}

func TestAJoinedWakeCanUseTheLastTeamPlaceWhenLocalCoresAreFull(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 2, true }
	t.Cleanup(func() { hostCores = cores })
	machines := &fakeMachines{}
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return mr }, func(c *Config) {
		c.VMSleepAfter = time.Nanosecond
		c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
	})
	machines.answer = string(joinMachine(t, e, domain.HostOn).ID)
	ctx := t.Context()
	joined := e.runOf(t, e.launchVM(t, mr, "say pong", 1<<30))
	e.sleepRun(t, joined)
	settings := domain.AwakeSettings{MaxAwakeSessions: 1, CPUFloor: 1, HostCPUReserve: 1}
	e.setAwake(t, settings)
	hold, err := e.sched.admitLaunch(ctx, domain.StartAsk{Member: e.member.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer hold.release()
	if err = e.sched.StartWaits(ctx, "launch", domain.StartAsk{Run: "run-local", Member: e.member.ID, AskedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.WakeRun(ctx, joined, e.member.ID); !errors.Is(err, ErrAwakeLimit) {
		t.Fatalf("joined wake at the team limit: %v", err)
	}
	settings.MaxAwakeSessions = 2
	e.setAwake(t, settings)
	e.sched.wakeWaiting()
	e.sched.awake.mu.Lock()
	w, waits := e.sched.awake.waiting[joined]
	e.sched.awake.mu.Unlock()
	if waits && w.tried.IsZero() {
		t.Fatal("the waiting local start took the place only the joined wake could use")
	}
	waitFor(t, "the joined session to wake", func() bool { return !e.asleep(joined) })
}

func TestALocalWakeWaitingForMemoryLetsAJoinedLaunchStart(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{}
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime { return mr }, func(c *Config) {
		c.VMSleepAfter = time.Nanosecond
		c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
	})
	host := joinMachine(t, e, domain.HostOn)
	local := e.runOf(t, e.launchVM(t, mr, "say pong", 1<<30))
	e.sleepRun(t, local)
	machines.answer = string(host.ID)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 2})
	mr.setAvailable(100 << 20)
	if err := e.sched.WakeRun(t.Context(), local, e.member.ID); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("wake on the main machine: %v, want no memory", err)
	}
	if run, err := e.launchLimited(t, domain.LaunchOptions{Machine: string(host.ID)}); err != nil || run.ChosenMachine != host.ID {
		t.Fatalf("joined launch: %v, %v", run, err)
	}
	mr.setAvailable(24 << 30)
	if err := e.sched.WakeRun(t.Context(), local, e.member.ID); err != nil {
		t.Fatalf("local wake once memory is free: %v", err)
	}
}

func TestLaunchAdmissionUsesTheSelectedMachine(t *testing.T) {
	for _, tc := range []struct {
		name, pin, mainFull, want string
		continued, joinedFull     bool
	}{
		{"automatic", "", "memory", "joined", false, false},
		{"pinned", "rack", "disk", "joined", false, false},
		{"pin main", protocol.RunMachineServer, "", "main", false, false},
		{"pin full main", protocol.RunMachineServer, "disk", "wait", false, false},
		{"pin full machine", "rack", "", "refuse", false, true},
		{"automatic fallback", "", "", "main", false, true},
		{"both full", "", "memory", "wait", false, true},
		{"continue", "", "", "main", true, false},
		{"continue when full", "", "memory", "wait", true, false},
		{"continue pinned", "rack", "", "refuse", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			machines := &fakeMachines{}
			e, rt := newAdmissionEnv(t, func(c *Config) {
				c.Machines, c.WorkerSessions = machines, &fakeWorkerSessions{machine: "workers:none"}
				c.MinFreeBytes, c.filesystemCapacity = 1<<30, healthyAdmissionData
			})
			host := joinMachine(t, e, domain.HostOn)
			machines.answer = string(host.ID)
			opts := domain.LaunchOptions{Machine: tc.pin}
			if tc.pin == "rack" {
				opts.Machine = string(host.ID)
			}
			if tc.continued {
				opts.Base = &domain.LaunchBase{Commit: strings.Repeat("a", 40), Branch: "main", WorkingBranch: "orders"}
			}
			if tc.joinedFull {
				machines.answer = ""
				if tc.pin != "" {
					machines.err = errors.New("machine rack has no free memory")
				}
			}
			main := healthyAdmissionHost()
			switch tc.mainFull {
			case "memory":
				main.MemoryAvailableBytes = 1
			case "disk":
				main.Filesystems[0].FreeBytes = 1
			}
			rt.setHost(main)
			run, err := e.launchLimited(t, opts)
			switch tc.want {
			case "wait":
				if !IsCapacityRefusal(err) {
					t.Fatalf("want a capacity refusal, got %v", err)
				}
			case "refuse":
				var refusal *protocol.Error
				if !errors.As(err, &refusal) || refusal.Code != protocol.CodeInvalidParams {
					t.Fatalf("want a pin refusal, got %v", err)
				}
			default:
				if err != nil || tc.want == "joined" && run.ChosenMachine != host.ID || tc.want == "main" && run.ChosenMachine != "" {
					t.Fatalf("want %s, got %+v, %v", tc.want, run, err)
				}
			}
			if (tc.continued || tc.pin == protocol.RunMachineServer) && len(machines.needs) != 0 {
				t.Fatal("asked a joined machine for a local session")
			}
		})
	}
}

func TestLaunchBeforeMemberAllowsMachine(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{}
	e := newTestEnv(t, func(c *Config) { c.WorkerSessions, c.Machines = &fakeWorkerSessions{}, machines })
	h := joinMachineBeforeConsent(t, e, domain.HostOn)
	machines.answer = string(h.ID)
	if run, err := e.launchLimited(t, domain.LaunchOptions{}); err != nil || run.ChosenMachine != "" {
		t.Errorf("automatic launch = %+v, %v; want main machine", run, err)
	}
	if _, err := e.launchLimited(t, domain.LaunchOptions{Machine: string(h.ID)}); err == nil || !strings.Contains(err.Error(), "takes no session") {
		t.Errorf("pinned launch = %v; want refusal", err)
	}
	if len(machines.needs) != 0 {
		t.Error("asked the picker before the member allowed the machine")
	}
}
