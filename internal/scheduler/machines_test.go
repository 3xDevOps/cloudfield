package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/guest"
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
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Machines, cfg.WorkerSessions = machines, workers
	})
	e.share(t)
	ctx := t.Context()
	h := joinMachine(t, e.testEnv, domain.HostOn)
	machines.answer = string(h.ID)
	// A member's saved environment keeps their sessions on this server.
	if err := e.db.UpdateMemberImage(ctx, e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetHostMember(ctx, h.ID, e.owner.ID, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.sched.UseUsageFallback(UsageFallback{Usage: claudeUsage{e.owner.ID: 10}, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	startScheduler(t, e.sched)
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchHeadless, withLimits(domain.LaunchOptions{}))
	if err != nil || run.ChosenMachine != h.ID {
		t.Fatalf("launch = %+v, %v; want it on %s", run, err, h.ID)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	<-e.sched.RecoveryReady()
	owner := domain.AccountOf(e.owner.ID)
	want := func(what string, got error) {
		t.Helper()
		if !errors.Is(got, permissions.ErrDenied) || !strings.Contains(got.Error(), "machine rack") || !strings.Contains(got.Error(), e.owner.DisplayName) {
			t.Fatalf("%s: %v; want a refusal that names rack and %s", what, got, e.owner.DisplayName)
		}
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want("a switch by hand", e.sched.checkSubscriptionLogin(ctx, row, owner))

	if _, err = e.bus.Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: run.ID, Payload: events.RunUsageLimitPayload{
		Message: "You've hit your session limit · resets 3pm (UTC)", SessionID: "sess-1",
	}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the usage limit recorded", func() bool {
		sc, scErr := e.sched.readSidecar(run.ID)
		return scErr == nil && sc.UsageLimit != ""
	})
	e.rt.byName(string(run.ID)).exitNow(1)
	if row = e.waitStoreStatus(t, run.ID, domain.RunFailed); row.Account() != domain.AccountOf(e.member.ID) {
		t.Fatalf("the session went on as %+v; want it left on its own account", row.Account())
	}
	_, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{Account: &owner})
	want("a resume on that account", err)

	workers.mu.Lock()
	workers.machine = "workers:none"
	workers.mu.Unlock()
	next := *row
	next.AccountMemberID = e.owner.ID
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

// heldEnvironments is the machines that hold each saved environment.
type heldEnvironments map[string][]string

func (h heldEnvironments) Holding(image string, machines []string) []string {
	return slices.DeleteFunc(slices.Clone(machines), func(m string) bool { return !slices.Contains(h[image], m) })
}

// A session that starts from a saved environment goes only to a machine that
// holds a copy, and stays here without a word until one does.
func TestASavedEnvironmentGoesOnlyWhereACopyIs(t *testing.T) {
	t.Parallel()
	const image = "aether/member-one:1"
	held := heldEnvironments{}
	machines := &fakeMachines{}
	e := newTestEnv(t, func(c *Config) {
		c.WorkerSessions, c.Machines, c.Environments = &fakeWorkerSessions{}, machines, held
	})
	h := joinMachine(t, e, domain.HostOn)
	machines.answer = string(h.ID)
	member := *e.member
	member.Image = image
	choose := func(pin string) (domain.HostID, error) {
		return e.sched.chooseMachine(t.Context(), e.ws, &member, e.member.ID, "run-0000000001", withLimits(domain.LaunchOptions{Machine: pin}))
	}
	if machine, err := choose(""); err != nil || machine != "" || len(machines.needs) != 0 {
		t.Fatalf("without a copy = %q, %v, asked %v; want this server", machine, err, machines.needs)
	}
	var refusal *protocol.Error
	if _, err := choose(string(h.ID)); !errors.As(err, &refusal) || !strings.Contains(refusal.Message, "machine rack has no copy of your saved environment yet") {
		t.Fatalf("pinned without a copy: %v; want a refusal that says so", err)
	}
	held[image] = []string{string(h.ID)}
	for _, pin := range []string{"", string(h.ID)} {
		if machine, err := choose(pin); err != nil || machine != h.ID {
			t.Fatalf("with a copy, pin %q = %q, %v; want %s", pin, machine, err, h.ID)
		}
	}
	// One that does not start is passed over, as the launch itself does: the
	// session starts from the standard image, which needs no copy.
	delete(held, image)
	e.sched.mu.Lock()
	e.sched.unstartableImages[image] = "it does not boot"
	e.sched.mu.Unlock()
	if machine, err := choose(string(h.ID)); err != nil || machine != h.ID {
		t.Fatalf("pinned with an environment that does not start = %q, %v; want %s", machine, err, h.ID)
	}
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, image); err != nil {
		t.Fatal(err)
	}
	if used, err := e.sched.EnvironmentInUse(t.Context(), e.member.ID); err != nil || used != "" {
		t.Fatalf("the environment in use = %q, %v; want the standard image", used, err)
	}
}

// The note of a session closed after its machine switched its VM off names
// the machine as people do. Any other failure keeps its own reason.
func TestACloseOfAVMItsMachineSwitchedOffSaysWhatIsKept(t *testing.T) {
	t.Parallel()
	e, _, h := newMachineEnv(t, domain.HostOn)
	run, err := e.launchLimited(t, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("capture on %s: %w", h.ID, guest.ErrVMNotRunning),
			"rack had switched this session's VM off, so its uncommitted files were not committed; they are kept, and Resume brings them back."},
		{errors.New("no space left"), "Cloudfield could not boot this session's VM before removing it, so it keeps the session's checkout: no space left. " +
			"Resume starts a new sandbox with that checkout, and Discard deletes it."},
	} {
		e.sched.noBoot(t.Context(), entry, &captureBootFailure{c.err})
		for {
			got := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
			if got == c.want {
				break
			}
			if strings.Contains(got, "switched") || strings.Contains(got, "could not boot") {
				t.Fatalf("the note = %q, want %q", got, c.want)
			}
		}
	}
}
