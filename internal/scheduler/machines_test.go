package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
	machines.answer = string(h.ID)
	return e, machines, h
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
	if len(machines.needs) != 1 || machines.needs[0].CPUMillis != 1500 || machines.needs[0].MemoryBytes != 2<<30 ||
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
			machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, withLimits(opts))
			if err != nil || machine != "" {
				t.Fatalf("chooseMachine = %q, %v; want this server", machine, err)
			}
			opts.Machine = string(h.ID)
			_, err = e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, withLimits(opts))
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
	if machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, withLimits(domain.LaunchOptions{})); err != nil || machine != "" {
		t.Fatalf("a launch that names no machine: %q, %v; want this server", machine, err)
	}
	pinned := withLimits(domain.LaunchOptions{Machine: string(h.ID)})
	if machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, pinned); err != nil || machine != h.ID {
		t.Fatalf("a launch that names the machine: %q, %v; want %s", machine, err, h.ID)
	}
	pinned.Machine = protocol.RunMachineServer
	if machine, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, pinned); err != nil || machine != "" {
		t.Fatalf("a launch that names this server: %q, %v", machine, err)
	}
	if len(machines.needs) != 1 || machines.needs[0].Pin != string(h.ID) {
		t.Fatalf("picked for %+v; want the pinned launch alone", machines.needs)
	}
	pinned.Machine, machines.err = string(h.ID), errors.New("machine rack has no free memory")
	if _, err := e.sched.chooseMachine(t.Context(), e.ws, e.member, e.member.ID, pinned); err == nil || !strings.Contains(err.Error(), "no free memory") {
		t.Fatalf("a pin to a full machine: %v; want its reason", err)
	}
}
