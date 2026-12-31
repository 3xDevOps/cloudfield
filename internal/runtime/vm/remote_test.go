package vm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// fakeHosts is one host, "machine-1", that answers calls as its service
// would, keeping its VMs' state.
type fakeHosts struct {
	mu          sync.Mutex
	on          map[string]bool
	lookups     int
	calls       []string
	specs       []*hostpb.HostSpec
	vms         map[string]*hostpb.VMState
	interrupt   string
	refuse      string
	listFails   int
	unreachable bool
	groupFrozen bool
	// host and generation are where the test's VMs are, and moved what
	// OnMoved was given.
	host       domain.HostID
	generation int64
	moved      func(run string, host domain.HostID, generation int64)
}

func (f *fakeHosts) OnMoved(moved func(run string, host domain.HostID, generation int64)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moved = moved
}

// move has every VM made again on host at generation, running, and tells
// what OnMoved was given of run-a.
func (f *fakeHosts) move(host domain.HostID, generation int64) {
	f.mu.Lock()
	f.host, f.generation = host, generation
	for _, v := range f.vms {
		v.Generation = generation
	}
	moved := f.moved
	f.mu.Unlock()
	if moved != nil {
		moved("run-a", host, generation)
	}
}

func newFakeHosts(runs ...string) *fakeHosts {
	f := &fakeHosts{on: map[string]bool{}, vms: map[string]*hostpb.VMState{}, host: "machine-1", generation: 3}
	for _, run := range runs {
		f.on[run] = true
	}
	return f
}

func (f *fakeHosts) Machine(_ context.Context, run string) (domain.HostID, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if f.on[run] {
		return f.host, f.generation, nil
	}
	return "", 0, nil
}

func (f *fakeHosts) Runs(context.Context) ([]HostRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var runs []HostRun
	for run := range f.vms {
		runs = append(runs, HostRun{Run: run, Host: f.host, Generation: f.generation})
	}
	return runs, nil
}

func mustRemote(t *testing.T, hosts Hosts) *remote {
	t.Helper()
	m, err := newRemote(t.Context(), hosts)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f *fakeHosts) Call(_ context.Context, host domain.HostID, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.GetOp())
	if f.unreachable {
		return nil, errors.New("machine-1 is unreachable")
	}
	if host != f.host || req.GetGeneration() != f.generation {
		return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: "wrong machine or generation"}, nil
	}
	run := req.GetRunId()
	v := f.vms[run]
	if req.GetOp() == f.refuse {
		return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: "the host refused " + req.GetOp()}, nil
	}
	switch req.GetOp() {
	case "admit":
		return &hostpb.CallReply{Status: hostcall.StatusDone, Reservation: []byte("token")}, nil
	case "create":
		if string(req.GetReservation()) != "token" {
			return &hostpb.CallReply{Status: hostcall.StatusRefused, Error: "no reservation"}, nil
		}
		f.specs = append(f.specs, req.GetSpec())
		v = &hostpb.VMState{RunId: run, Generation: f.generation, Image: req.GetSpec().GetImage(), User: req.GetSpec().GetUser(), Env: req.GetSpec().GetEnv(),
			WorkingDir: req.GetSpec().GetWorkingDir(), Sudo: req.GetSpec().GetSudo()}
		f.vms[run] = v
	case "boot":
		v.Booted, v.Boots, v.UnitActive = true, v.Boots+1, true
	case "pause":
		v.Paused = true
	case "resume":
		v.Paused = false
	case "save":
		v.Saved, v.Snapshot, v.Exited = true, true, true
	case "destroy":
		delete(f.vms, run)
		return &hostpb.CallReply{Status: hostcall.StatusDone}, nil
	}
	if req.GetOp() == f.interrupt {
		f.interrupt = ""
		return &hostpb.CallReply{Status: hostcall.StatusInterrupted}, nil
	}
	// A call's answer carries no environment or user.
	st := &hostpb.VMState{RunId: run, Generation: f.generation, Booted: v.GetBooted(), Boots: v.GetBoots(), Saved: v.GetSaved(), Snapshot: v.GetSnapshot(), Exited: v.GetExited()}
	return &hostpb.CallReply{Status: hostcall.StatusDone, State: st}, nil
}

func (f *fakeHosts) List(_ context.Context, host domain.HostID) (*hostpb.ListReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listFails > 0 {
		f.listFails--
		return nil, errors.New("machine-1 is unreachable")
	}
	reply := &hostpb.ListReply{GroupFrozen: f.groupFrozen}
	// Only the machine the VMs are on lists them.
	if host != f.host {
		return reply, nil
	}
	for _, v := range f.vms {
		reply.Vms = append(reply.Vms, v)
	}
	return reply, nil
}

func (f *fakeHosts) DialGuest(context.Context, HostRun, uint32) (net.Conn, error) {
	return nil, errors.New("this test has no tunnel")
}

// exit ends the test's single run, run-a, with code.
func (f *fakeHosts) exit(code int32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms["run-a"].Exited, f.vms["run-a"].ExitCode = true, code
}

func (f *fakeHosts) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func TestASessionOnAnotherMachineRunsThere(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	spec := sessionSpec("run-a")
	spec.Env["TOKEN"] = "s3cret"
	id, err := r.Create(t.Context(), spec)
	if err != nil || id != "vm-run-a" {
		t.Fatalf("create = %q, %v", id, err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	info, err := r.Inspect(t.Context(), id)
	if err != nil || info.Image != spec.Image || !slices.Contains(info.Env, "TOKEN=s3cret") {
		t.Fatalf("inspect = %+v, %v", info, err)
	}
	// A call's answer carries no environment; an unreachable machine
	// answers with what it last listed.
	if err = r.Pause(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	hosts.mu.Lock()
	hosts.listFails = 1
	hosts.mu.Unlock()
	if info, err = r.Inspect(t.Context(), id); err != nil || !slices.Contains(info.Env, "TOKEN=s3cret") {
		t.Fatalf("inspect of an unreachable machine = %+v, %v", info, err)
	}
	found, err := r.FindByCreationKey(t.Context(), "run-a")
	if err != nil || found != id {
		t.Errorf("find = %q, %v", found, err)
	}
	if err = r.Halt(t.Context(), id); !errors.Is(err, errNotHere) || !strings.Contains(err.Error(), "machine-1") {
		t.Errorf("halt = %v", err)
	}
	if err = r.SetCacheMount(t.Context(), id, runtime.Mount{Kind: runtime.MountCache}); !errors.Is(err, errNotHere) {
		t.Errorf("set cache mount = %v", err)
	}
	hosts.exit(7)
	st, err := r.Wait(t.Context(), id)
	if err != nil || st.Code != 7 {
		t.Errorf("wait = %+v, %v", st, err)
	}
	if err = r.Destroy(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.remote.on("run-a"); ok {
		t.Error("a destroyed VM is still routed to its machine")
	}
	if got, want := hosts.sent(), []string{"admit", "create", "boot", "pause", "destroy"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	if _, err = h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("a VM on another machine has a record here: %v", err)
	}
}

func TestAWaitOutlastsAnUnreachableMachine(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, _ := r.Create(t.Context(), sessionSpec("run-a"))
	if err := r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	hosts.exit(3)
	hosts.mu.Lock()
	hosts.listFails = 1
	hosts.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 4*remoteWaitPoll)
	defer cancel()
	if st, err := r.Wait(ctx, id); err != nil || st.Code != 3 {
		t.Errorf("wait = %+v, %v", st, err)
	}
}

func TestAnInterruptedCallCarriesOnAsTheHostListsIt(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	hosts.interrupt = "create"
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	hosts.interrupt = "save"
	if err = r.Save(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	// The create came back interrupted: destroy and create again, each
	// create admitted once; the save is listed as done.
	want := []string{"admit", "create", "destroy", "admit", "create", "boot", "save"}
	if got := hosts.sent(); !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

func TestASessionOnThisServerTakesNoNewBranch(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts()
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err = h.engine.load("run-a"); err != nil {
		t.Fatalf("the VM is not this server's: %v", err)
	}
	if hosts.lookups != 1 || len(hosts.sent()) != 0 {
		t.Errorf("lookups %d, calls %v; want the create's one lookup and no call", hosts.lookups, hosts.sent())
	}
}

func TestASessionAHostCannotTakeIsRefusedBeforeAnyCall(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{{HostPath: "/srv/x", ContainerPath: "/x"}}
	if _, err := r.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "mounts does not run on another machine") {
		t.Errorf("create = %v", err)
	}
	if len(hosts.sent()) != 0 {
		t.Errorf("calls = %v", hosts.sent())
	}
	if _, ok := r.remote.on("run-a"); ok {
		t.Error("a refused create is routed to its machine")
	}
}

func TestAnOfflineSessionIsRefusedOnAnotherMachine(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	spec := sessionSpec("run-a")
	spec.Offline = true
	if _, err := r.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "a session with no network does not run on another machine") {
		t.Errorf("create = %v", err)
	}
	if len(hosts.sent()) != 0 {
		t.Errorf("calls = %v", hosts.sent())
	}
}

func TestARestartedServerStillReachesTheVMsOnItsHosts(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	found, err := restarted.FindByCreationKey(t.Context(), "run-a")
	if err != nil || found != id {
		t.Fatalf("find after a restart = %q, %v", found, err)
	}
	info, err := restarted.Inspect(t.Context(), id)
	if err != nil || info.Image != "cloudfield/standard:1" {
		t.Errorf("inspect after a restart = %+v, %v", info, err)
	}
	if err = restarted.Destroy(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := hosts.sent(); got[len(got)-1] != "destroy" {
		t.Errorf("calls = %v; want the destroy sent to the machine", got)
	}
}

func TestACreateWithNoAnswerStaysOnItsMachine(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	hosts.unreachable = true
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	if _, err := r.Create(t.Context(), sessionSpec("run-a")); err == nil {
		t.Fatal("a create with no answer succeeded")
	}
	if _, ok := r.remote.on("run-a"); !ok {
		t.Error("a create with no answer let go of the machine that may have made the VM")
	}
}

func TestAVMItsMachineNoLongerListsIsNotFound(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, _ := r.Create(t.Context(), sessionSpec("run-a"))
	if err := r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	hosts.mu.Lock()
	delete(hosts.vms, "run-a")
	hosts.mu.Unlock()
	if _, err := r.Wait(t.Context(), id); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("wait = %v", err)
	}
	if _, err := r.Inspect(t.Context(), id); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("inspect = %v", err)
	}
}

func TestBackgroundCompletionSignalsTheMainProcessOnItsWorker(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGUSR1, syscall.SIGUSR2} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newHarness(t)
			r, id := bootedRemoteRun(t, h, newFakeHosts("run-a"))
			main := newFakeProc(guest.ProcessSpec{ID: guest.MainID}, "", 0, false)
			h.guest("run-a").procs[guest.MainID] = main
			if err := r.Signal(t.Context(), id, sig); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(main.signals, []syscall.Signal{sig}) {
				t.Errorf("Main received %v, want %v", main.signals, sig)
			}
		})
	}
}

func TestBackgroundSignalCannotFollowAReplacement(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	send := r.WorkerSignal(id, syscall.SIGUSR1)
	hosts.move("machine-2", 4)
	if err := send(t.Context()); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("signal after replacement = %v, want the original VM gone", err)
	}
}

func TestACreateGoesOnAtTheGenerationAfterOneGivenUp(t *testing.T) {
	h := newHarness(t)
	hosts := givenUpHosts{newFakeHosts("run-a")}
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	if _, err := r.Create(t.Context(), sessionSpec("run-a")); err != nil {
		t.Fatal(err)
	}
	if v := hosts.vms["run-a"]; v == nil || v.GetGeneration() != 4 {
		t.Fatalf("the machine made %+v; want generation 4", v)
	}
}

// givenUpHosts gives up generation 3 at its create.
type givenUpHosts struct{ *fakeHosts }

func (g givenUpHosts) Call(ctx context.Context, host domain.HostID, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOp() == "create" && req.GetGeneration() == 3 {
		g.move("machine-1", 4)
		return nil, fmt.Errorf("make: %w", ErrGivenUp)
	}
	return g.fakeHosts.Call(ctx, host, req)
}

func TestAHostRunRefusesTheCallsThatOnlyRunHere(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	refused := []struct {
		name string
		call func() error
	}{
		{"halt", func() error { return r.Halt(t.Context(), id) }},
		{"unhalt", func() error { return r.Unhalt(t.Context(), id) }},
		{"signal", func() error { return r.Signal(t.Context(), id, syscall.SIGTERM) }},
		{"commit", func() error { return r.Commit(t.Context(), id, "tag", nil) }},
		{"hold disks", func() error { return r.HoldDisks(t.Context(), id) }},
		{"freeze", func() error { _, err := r.Freeze(id); return err }},
		{"thaw", func() error { return r.Thaw(id) }},
		{"set cache mount", func() error { return r.SetCacheMount(t.Context(), id, runtime.Mount{Kind: runtime.MountCache}) }},
	}
	for _, c := range refused {
		if err := c.call(); !errors.Is(err, errNotHere) {
			t.Errorf("%s = %v; want errNotHere", c.name, err)
		}
	}
}

func TestInspectHoldsBackAStateNoListHasSourced(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	id, err := r.Create(t.Context(), sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	// The link drops before any List sources the user. A call reply carries
	// none, so inspect must not report success with an empty user that reads
	// as root.
	hosts.mu.Lock()
	hosts.listFails = 1
	hosts.mu.Unlock()
	if info, err := r.Inspect(t.Context(), id); err == nil {
		t.Errorf("inspect = %+v, nil; want an error for a state no List has sourced", info)
	}
}

func TestARefusedAdmitForgetsTheRunAndItsSecrets(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	hosts.refuse = "admit"
	r := &Runtime{vms: h.engine, remote: mustRemote(t, hosts)}
	if _, err := r.Create(t.Context(), sessionSpec("run-a")); err == nil {
		t.Fatal("a refused admit created a VM")
	}
	// Forgetting the run drops its spec (and secret env) and is the sole gate
	// FindByCreationKey routes a run to its host on, so it then finds no VM.
	if _, ok := r.remote.on("run-a"); ok {
		t.Error("a refused admit left the run routed to its machine")
	}
}

// remoteRuntime is a runtime whose VMs on machine-1 answer through the
// harness's fake helper of each run, standing in for the tunnel.
func remoteRuntime(t *testing.T, h *harness, hosts *fakeHosts) *Runtime {
	t.Helper()
	m := mustRemote(t, hosts)
	m.newHelper = func(guest.Dialer) (helper, error) { return h.guest("run-a"), nil }
	h.engine.remoteGuest = m.guest
	return &Runtime{vms: h.engine, remote: m}
}

func TestACommandInAVMOnAnotherMachineRunsAsItsSession(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r := remoteRuntime(t, h, hosts)
	spec := sessionSpec("run-a")
	spec.User, spec.WorkingDir = "1000:1000", "/workspace"
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	code, _, _, err := r.Exec(t.Context(), id, []string{"true"}, "")
	if err != nil || code != 0 {
		t.Fatalf("exec = %d, %v", code, err)
	}
	spawned := h.guest("run-a").spawned()
	if len(spawned) != 1 || spawned[0].User != "1000:1000" || spawned[0].Dir != "/workspace" || !spawned[0].NoNewPrivileges ||
		!slices.Contains(spawned[0].Env, "TOKEN=s3cret") {
		t.Errorf("spawned = %+v", spawned)
	}
	if _, err = h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("a command in a VM on another machine made a record here: %v", err)
	}
	if _, err = r.Attach(t.Context(), id); err != nil {
		t.Errorf("attach = %v", err)
	}
	g, err := r.Git(t.Context(), "run-a")
	if err != nil || g == nil {
		t.Errorf("git = %v, %v", g, err)
	}
	if err = r.Pause(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = r.Exec(t.Context(), id, []string{"true"}, ""); err == nil || !strings.Contains(err.Error(), "it is paused") {
		t.Errorf("exec in a paused VM = %v", err)
	}
	hosts.exit(0)
	if _, err = r.Git(t.Context(), "run-a"); err != nil {
		t.Errorf("git of an ended session whose VM is up = %v", err)
	}
	hosts.mu.Lock()
	hosts.vms["run-a"].UnitActive = false
	hosts.mu.Unlock()
	if _, err = r.Git(t.Context(), "run-a"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("git of a VM that is off = %v", err)
	}
	if _, err = r.Freeze(id); !errors.Is(err, errNotHere) {
		t.Errorf("freeze = %v", err)
	}
}

// bootedRemoteRun creates and boots run-a on a host with a real session user,
// so a refusal test isolates the condition it sets, not an empty user.
func bootedRemoteRun(t *testing.T, h *harness, hosts *fakeHosts) (*Runtime, runtime.ID) {
	t.Helper()
	r := remoteRuntime(t, h, hosts)
	spec := sessionSpec("run-a")
	spec.User, spec.WorkingDir = "1000:1000", "/workspace"
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	return r, id
}

func TestARoutedExecRefusesAVMWithNoSourcedUser(t *testing.T) {
	for _, tc := range []struct {
		name  string
		taint func(*hostpb.VMState)
	}{
		{"partial", func(st *hostpb.VMState) { st.Partial = true }},
		{"empty user", func(st *hostpb.VMState) { st.User = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			hosts := newFakeHosts("run-a")
			r, id := bootedRemoteRun(t, h, hosts)
			hosts.mu.Lock()
			tc.taint(hosts.vms["run-a"])
			hosts.mu.Unlock()
			if _, _, _, err := r.Exec(t.Context(), id, []string{"true"}, ""); err == nil {
				t.Fatal("a routed exec ran against a VM with no sourced user")
			}
			if n := len(h.guest("run-a").spawned()); n != 0 {
				t.Errorf("spawned %d processes; a VM with no sourced user must not spawn one as root", n)
			}
		})
	}
}

func TestARoutedExecRefusesAFrozenHostGroup(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	hosts.mu.Lock()
	hosts.groupFrozen = true
	hosts.mu.Unlock()
	if _, _, _, err := r.Exec(t.Context(), id, []string{"true"}, ""); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("exec on a frozen host group = %v; want a frozen refusal", err)
	}
	if n := len(h.guest("run-a").spawned()); n != 0 {
		t.Errorf("spawned %d processes into a frozen group", n)
	}
}

// An agent that finished before anybody attached is attached to once, for
// what it printed; an end after that has nothing left to attach to.
func TestTheFirstAttachReachesAnAgentThatFinished(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	hosts.exit(0)
	if _, err := r.Attach(t.Context(), id); err != nil {
		t.Errorf("the first attach = %v", err)
	}
	if _, err := r.Attach(t.Context(), id); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("a later attach = %v; want ErrVMNotRunning", err)
	}
}

// A background session is ended by a signal to its main process.
func TestASignalReachesTheAgentOnAnotherMachine(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	main := newFakeProc(guest.ProcessSpec{}, "", 0, false)
	h.guest("run-a").procs[guest.MainID] = main
	if err := r.Signal(t.Context(), id, syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(main.signals, []syscall.Signal{syscall.SIGUSR1}) {
		t.Errorf("the main process was sent %v", main.signals)
	}
	hosts.exit(0)
	if err := r.Signal(t.Context(), id, syscall.SIGUSR1); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("a signal after the end = %v; want ErrVMNotRunning", err)
	}
}

func TestRemoteGitSurfacesATransientListFailure(t *testing.T) {
	h := newHarness(t)
	hosts := newFakeHosts("run-a")
	r, id := bootedRemoteRun(t, h, hosts)
	// A transient List failure of a live VM must not read as not running, or
	// Files would serve its old recorded tree as if it were current.
	hosts.mu.Lock()
	hosts.listFails = 2
	hosts.mu.Unlock()
	if _, err := r.Git(t.Context(), "run-a"); !errors.As(err, new(*runtime.MachineListError)) || errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("git on a transient List failure = %v; want a machine list error", err)
	}
	if err := r.BootForCapture(t.Context(), id); !errors.As(err, new(*runtime.MachineListError)) {
		t.Errorf("capture on a transient List failure = %v; want a machine list error", err)
	}
	// Once Main has exited the VM stays up for the work on its checkout, and
	// its git answers. Once it is off, git reports it not running.
	hosts.exit(0)
	if _, err := r.Git(t.Context(), "run-a"); err != nil {
		t.Errorf("git of a VM whose Main exited = %v; want it to answer", err)
	}
	hosts.mu.Lock()
	hosts.vms["run-a"].UnitActive = false
	hosts.mu.Unlock()
	if _, err := r.Git(t.Context(), "run-a"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("git of an ended VM = %v; want ErrVMNotRunning", err)
	}
}

type sleepingHosts struct {
	*fakeHosts
	slept   HostRun
	refused bool
}

func (h *sleepingHosts) SleepSession(_ context.Context, at HostRun) (int64, error) {
	h.slept = at
	h.vms[at.Run].Paused = true
	return 7, nil
}

func (h *sleepingHosts) WakeSession(_ context.Context, at HostRun, saved int64) error {
	if h.refused || at != h.slept || saved != 7 {
		return errors.New("cannot wake")
	}
	h.vms[at.Run].Paused = false
	return nil
}

func TestWorkerSleepObservesTheCurrentSession(t *testing.T) {
	hosts := &sleepingHosts{fakeHosts: newFakeHosts("run-a")}
	r := &Runtime{vms: newHarness(t).engine, remote: mustRemote(t, hosts)}
	ctx := t.Context()
	id, err := r.Create(ctx, sessionSpec("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	hosts.groupFrozen = true
	if r.Halted(ctx, id) {
		t.Fatal("a frozen group was read as an idle session")
	}
	hosts.groupFrozen = false
	if err = r.Halt(ctx, id); err != nil {
		t.Fatal(err)
	}
	if hosts.slept != (HostRun{Run: "run-a", Host: "machine-1", Generation: 3}) || !r.Halted(ctx, id) {
		t.Fatalf("pause: %+v", hosts.slept)
	}
	info, err := r.Inspect(ctx, id)
	if err != nil || !info.Paused {
		t.Fatalf("inspect: %+v, %v", info, err)
	}
	hosts.listFails = 2
	if r.Halted(ctx, id) {
		t.Fatal("used an old pause after losing contact")
	}
	if _, err = r.Inspect(ctx, id); err == nil {
		t.Fatal("inspected an unreachable worker from stale state")
	}
	hosts.refused = true
	if err = r.Unhalt(ctx, id); !errors.Is(err, runtime.ErrHaltPending) {
		t.Fatalf("refused wake: %v", err)
	}
	hosts.refused = false
	if err = r.Unhalt(ctx, id); err != nil || r.Halted(ctx, id) {
		t.Fatalf("wake: %v", err)
	}
}

func TestCanceledRemoteExecStopsOnTheWorker(t *testing.T) {
	h := newHarness(t)
	r := remoteRuntime(t, h, newFakeHosts("run-a"))
	worker := h.guest("worker")
	worker.output = map[string]string{"hang": "hang"}
	r.remote.newHelper = func(guest.Dialer) (helper, error) { return worker, nil }
	spec := sessionSpec("run-a")
	spec.User = "1000:1000"
	id, err := r.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, _, _, err = r.Exec(ctx, id, []string{"hang"}, "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("exec = %v", err)
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if len(worker.stops) != 1 || worker.procs[worker.stops[0]] == nil {
		t.Fatalf("worker stops = %v, want the spawned command", worker.stops)
	}
}
