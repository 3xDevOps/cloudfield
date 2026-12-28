package hostvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

type fakeEngine struct {
	mu           sync.Mutex
	stopErr      error
	saveErr      error
	memoryMiB    int64
	bootDeadline bool
	// halfMake leaves a create's VM half made, as an agent that stopped
	// in the middle of it does.
	halfMake bool
	// createErr, when set, fails every create before it makes anything.
	createErr error
	// creating, when set, gets a value when a create begins, and the
	// create goes on when it gets one back.
	creating chan struct{}
	calls    []string
	vms      map[string]*vm.VM
}

func (f *fakeEngine) record(call, key string) *vm.VM {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call+" "+key)
	return f.vms[key]
}

func (f *fakeEngine) Create(ctx context.Context, spec runtime.Spec) error {
	f.record("create", spec.CreationKey)
	if f.creating != nil {
		f.creating <- struct{}{}
		<-f.creating
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return f.createErr
	}
	if f.vms[spec.CreationKey] != nil {
		return fmt.Errorf("vm runtime: VM %s already exists", spec.CreationKey)
	}
	if f.halfMake {
		f.vms[spec.CreationKey] = &vm.VM{Key: spec.CreationKey, Partial: true}
		return errors.New("the agent stopped")
	}
	var env []string
	for k, v := range spec.Env {
		env = append(env, k+"="+v)
	}
	slices.Sort(env)
	f.vms[spec.CreationKey] = &vm.VM{Key: spec.CreationKey, Image: spec.Image, User: spec.User, Env: env, SecretEnv: spec.SecretEnv, EndsAt: vm.End(ctx)}
	return nil
}

func (f *fakeEngine) Start(ctx context.Context, key string) error {
	v := f.record("boot", key)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, f.bootDeadline = ctx.Deadline()
	v.Booted, v.UnitActive = true, true
	return nil
}

func (f *fakeEngine) Stop(_ context.Context, key string, _ time.Duration) error {
	v := f.record("stop", key)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopErr != nil {
		return f.stopErr
	}
	v.Exited = true
	return nil
}

func (f *fakeEngine) End(_ context.Context, key string) error {
	f.record("end", key).Exited = true
	return nil
}

func (f *fakeEngine) Save(_ context.Context, key string) error {
	v := f.record("save", key)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveErr != nil {
		// As the engine: thawed for the save, resumed after it failed.
		v.Frozen = false
		return f.saveErr
	}
	v.Saved = true
	return nil
}

func (f *fakeEngine) Restore(_ context.Context, key string) error {
	f.record("restore", key).Saved = false
	return nil
}

func (f *fakeEngine) Pause(_ context.Context, key string) error {
	f.record("pause", key).Paused = true
	return nil
}

func (f *fakeEngine) Resume(_ context.Context, key string) error {
	f.record("resume", key).Paused = false
	return nil
}

func (f *fakeEngine) Destroy(_ context.Context, key string) error {
	f.record("destroy", key)
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.vms, key)
	return nil
}

func (f *fakeEngine) State(_ context.Context, key string) (vm.VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.vms[key]; v != nil {
		return *v, nil
	}
	return vm.VM{}, runtime.ErrNotFound
}

func (f *fakeEngine) Freeze(key string) (bool, error) {
	f.record("freeze", key).Frozen = true
	return true, nil
}

func (f *fakeEngine) Thaw(key string) error {
	f.record("thaw", key).Frozen = false
	return nil
}

func (f *fakeEngine) MemoryMiB(string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.memoryMiB, nil
}

func (f *fakeEngine) List(context.Context) ([]vm.VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var vms []vm.VM
	for _, v := range f.vms {
		vms = append(vms, *v)
	}
	slices.SortFunc(vms, func(a, b vm.VM) int { return strings.Compare(a.Key, b.Key) })
	return vms, nil
}

func (f *fakeEngine) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type fakeEgress struct {
	mu    sync.Mutex
	lists map[string]*hostpb.EgressRequest
}

func (f *fakeEgress) Set(req *hostpb.EgressRequest) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists[req.GetRunId()] = req
	return req.GetVersion(), nil
}

func (f *fakeEgress) Remove(run string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.lists, run)
}

func (f *fakeEgress) has(run string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists[run] != nil
}

type fakeHolds struct {
	mu         sync.Mutex
	frozen     bool
	generation map[string]int64
	held       map[string][]string
	ops        []string
	open       int
	// operating, when set, runs as an operation is let through.
	operating func()
}

func newFakeHolds() *fakeHolds {
	return &fakeHolds{generation: map[string]int64{}, held: map[string][]string{}}
}

func (f *fakeHolds) Operation(kind string, bound time.Duration) (func(), error) {
	if f.operating != nil {
		f.operating()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, kind+" "+bound.String())
	f.open++
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.open--
	}, nil
}

func (f *fakeHolds) Group(_ context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch req.GetAction() {
	case "freeze":
		f.frozen = true
	case "thaw":
		f.frozen = false
	}
	return &hostpb.GroupReply{Frozen: f.frozen}, nil
}

func (f *fakeHolds) Hold(run string, generation int64, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation[run] = generation
	f.held[run] = append(f.held[run], reason)
	return nil
}

func (f *fakeHolds) Release(run string, _ int64, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held[run] = slices.DeleteFunc(f.held[run], func(r string) bool { return r == reason })
	return nil
}

func (f *fakeHolds) Of(run string) (int64, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation[run], slices.Clone(f.held[run])
}

type fixture struct {
	t      *testing.T
	engine *fakeEngine
	egress *fakeEgress
	holds  Holds
	gate   error
	// inGate counts the calls that passed the gate and have not ended.
	inGate  atomic.Int32
	machine scheduler.MachineStatus
	journal string
	svc     *Service
	seq     int64
}

// roomy is a machine with room for four starts and no more.
var roomy = scheduler.MachineStatus{
	MemoryTotalBytes: 16 << 30, MemoryAvailableBytes: 4<<30 + 4*(512<<20), MemoryFloorBytes: 4 << 30, StartMemoryBytes: 512 << 20,
	StartDiskBytes: 1 << 30, Filesystems: []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 60 << 30, ReserveBytes: 10 << 30}},
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, machine: roomy, engine: &fakeEngine{vms: map[string]*vm.VM{}}, egress: &fakeEgress{lists: map[string]*hostpb.EgressRequest{}},
		journal: filepath.Join(t.TempDir(), "host", "journal.jsonl")}
	f.open()
	return f
}

func (f *fixture) measure() scheduler.MachineStatus { return f.machine }

func (f *fixture) open() {
	svc, err := New(f.engine, f.egress, f.holds, f.measure, f.journal, time.Now(), func(run string) (func(), error) {
		if f.gate != nil {
			return nil, f.gate
		}
		f.inGate.Add(1)
		return func() { f.inGate.Add(-1) }, nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = svc.Close() })
	f.svc = svc
}

func (f *fixture) call(run, op string, spec *hostpb.HostSpec) *hostpb.CallReply {
	f.t.Helper()
	return f.send(&hostpb.CallRequest{RunId: run, Op: op, Spec: spec})
}

func (f *fixture) send(req *hostpb.CallRequest) *hostpb.CallReply {
	f.t.Helper()
	if req.GetOp() == "create" && req.GetReservation() == nil {
		admitted := f.send(&hostpb.CallRequest{RunId: req.GetRunId(), Op: "admit"})
		if admitted.GetStatus() != hostcall.StatusDone {
			f.t.Fatalf("admit = %v", admitted)
		}
		req.Reservation = admitted.GetReservation()
	}
	f.seq++
	req.OpId, req.Generation, req.Seq = fmt.Sprintf("op-%s-%d", req.GetOp(), f.seq), 1, f.seq
	reply, err := f.svc.Call(f.t.Context(), req)
	if err != nil {
		f.t.Fatal(err)
	}
	return reply
}

func hostSpec(run string) *hostpb.HostSpec {
	return &hostpb.HostSpec{
		Image: "cloudfield/standard:1", Command: []string{"/bin/sh", "-c", "agent"}, Tty: true,
		Env: []string{"CLOUDFIELD_RUN_ID=" + run, "TOKEN=s3cret"}, SecretEnv: []string{"TOKEN"}, User: "1000:1000",
		MemoryLimitBytes: 2 << 30, Fingerprint: "fp-1",
		Egress: true, EgressList: &hostpb.EgressRequest{RunId: run, Generation: 1, Hosts: []string{"example.com"}, Version: 3},
	}
}

func TestCreateBootAndListCarryTheSecretsOnlyInTheList(t *testing.T) {
	f := newFixture(t)
	const run = "run-aaaaaaaaaa"
	if r := f.call(run, "create", hostSpec(run)); r.GetStatus() != hostcall.StatusDone || len(r.GetState().GetEnv()) != 0 {
		t.Fatalf("create = %v", r)
	}
	if !f.egress.has(run) {
		t.Error("create did not set the VM's egress list")
	}
	r := f.call(run, "boot", nil)
	if r.GetStatus() != hostcall.StatusDone || !r.GetState().GetBooted() || r.GetState().GetSeq() != 3 || r.GetState().GetUser() != "" {
		t.Fatalf("boot = %v", r)
	}
	list, err := f.svc.List(t.Context(), &hostpb.ListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.GetVms()) != 1 || list.GetVms()[0].GetGeneration() != 1 || list.GetVms()[0].GetSeq() != 3 ||
		!slices.Contains(list.GetVms()[0].GetEnv(), "TOKEN=s3cret") || list.GetVms()[0].GetUser() != "1000:1000" {
		t.Fatalf("list = %v", list)
	}
	data, err := os.ReadFile(f.journal)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "s3cret") {
		t.Errorf("the journal holds a secret: %s", data)
	}
}

func TestARepeatIsAnsweredFromTheJournalAfterARestart(t *testing.T) {
	f := newFixture(t)
	const run = "run-bbbbbbbbbb"
	admitted, _ := f.svc.Call(t.Context(), &hostpb.CallRequest{OpId: "op-0", RunId: run, Generation: 1, Seq: 1, Op: "admit"})
	req := &hostpb.CallRequest{OpId: "op-1", RunId: run, Generation: 1, Seq: 2, Op: "create", Spec: hostSpec(run), Reservation: admitted.GetReservation()}
	if r, _ := f.svc.Call(t.Context(), req); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	_ = f.svc.Close()
	f.open()
	r, _ := f.svc.Call(t.Context(), req)
	if r.GetStatus() != hostcall.StatusDone || !r.GetRepeat() {
		t.Fatalf("repeat after a restart = %v", r)
	}
	if got := f.engine.called(); !slices.Equal(got, []string{"create " + run}) {
		t.Errorf("engine calls = %v", got)
	}
	list, _ := f.svc.List(t.Context(), &hostpb.ListRequest{})
	if len(list.GetVms()) != 1 || list.GetVms()[0].GetGeneration() != 1 || list.GetVms()[0].GetSeq() != 2 {
		t.Errorf("list after a restart = %v", list)
	}
}

func TestDestroyAndEndDropTheEgressList(t *testing.T) {
	f := newFixture(t)
	for _, run := range []string{"run-cccccccccc", "run-dddddddddd"} {
		f.call(run, "create", hostSpec(run))
	}
	if r := f.call("run-cccccccccc", "destroy", nil); r.GetStatus() != hostcall.StatusDone || r.GetState() != nil {
		t.Fatalf("destroy = %v", r)
	}
	if r := f.call("run-dddddddddd", "end", nil); r.GetStatus() != hostcall.StatusDone || !r.GetState().GetExited() {
		t.Fatalf("end = %v", r)
	}
	if f.egress.has("run-cccccccccc") || f.egress.has("run-dddddddddd") {
		t.Error("an ended or destroyed VM kept its egress list")
	}
}

func TestCallsTheHostCannotServeAreRefusedBeforeTheEngine(t *testing.T) {
	f := newFixture(t)
	const run = "run-eeeeeeeeee"
	sockets := hostSpec(run)
	sockets.Sockets = []*hostpb.GuestSocket{{Port: 1025, Path: "/run/x.sock"}}
	wrongRun := hostSpec(run)
	wrongRun.Env = []string{"CLOUDFIELD_RUN_ID=run-ffffffffff"}
	wrongList := hostSpec(run)
	wrongList.EgressList.RunId = "run-ffffffffff"
	for _, c := range []struct {
		run, op string
		spec    *hostpb.HostSpec
		want    string
	}{
		{"../../etc", "boot", nil, `no session "../../etc"`},
		{run, "create", sockets, "does not take a VM with sockets yet"},
		{run, "create", wrongRun, `CLOUDFIELD_RUN_ID is "run-ffffffffff", not the session's`},
		{run, "create", wrongList, `the egress list is for session "run-ffffffffff"`},
		{run, "create", nil, "a create carries the VM's spec"},
	} {
		r := f.call(c.run, c.op, c.spec)
		if r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), c.want) {
			t.Errorf("%s %s = %v, want refused with %q", c.op, c.run, r, c.want)
		}
	}
	if got := f.engine.called(); len(got) != 0 {
		t.Errorf("engine calls = %v", got)
	}
	if f.egress.has(run) {
		t.Error("a refused create set an egress list")
	}
}

func TestHoldsAndTheGroupWaitForTheirOwner(t *testing.T) {
	f := newFixture(t)
	const run = "run-gggggggggg"
	f.call(run, "create", hostSpec(run))
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "admin"}); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "does not take hold calls yet") {
		t.Errorf("hold with no holds = %v", r)
	}
	if _, err := f.svc.Group(t.Context(), &hostpb.GroupRequest{Action: "thaw"}); err == nil {
		t.Error("group with no holds answered")
	}

	holds := newFakeHolds()
	f.holds = holds
	_ = f.svc.Close()
	f.open()
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "memory"}); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), `no hold reason "memory"`) {
		t.Errorf("hold for memory = %v", r)
	}
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "admin"}); r.GetStatus() != hostcall.StatusDone || !slices.Equal(r.GetState().GetHolds(), []string{"admin"}) {
		t.Fatalf("hold = %v", r)
	}
	if _, err := f.svc.Group(t.Context(), &hostpb.GroupRequest{Action: "freeze"}); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.List(t.Context(), &hostpb.ListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !list.GetGroupFrozen() || len(list.GetVms()) != 1 || !slices.Equal(list.GetVms()[0].GetHolds(), []string{"admin"}) {
		t.Errorf("list = %v", list)
	}
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "release", HoldReason: "admin"}); r.GetStatus() != hostcall.StatusDone || len(r.GetState().GetHolds()) != 0 {
		t.Errorf("release = %v", r)
	}
}

func TestAHeldVMIsFrozenAndRunsOnlyOnceReleased(t *testing.T) {
	f := newFixture(t)
	holds := newFakeHolds()
	f.holds = holds
	_ = f.svc.Close()
	f.open()
	const run = "run-kkkkkkkkkk"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "admin"}); r.GetStatus() != hostcall.StatusDone || !r.GetState().GetFrozen() {
		t.Fatalf("hold = %v", r)
	}
	for _, op := range []string{"stop", "pause", "resume", "boot", "restore"} {
		if r := f.call(run, op, nil); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "is held (admin)") {
			t.Errorf("%s of a held VM = %v", op, r)
		}
	}
	f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "unknown"})
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "release", HoldReason: "admin"}); !r.GetState().GetFrozen() {
		t.Errorf("released one of two holds = %v; want it still frozen", r)
	}
	if r := f.send(&hostpb.CallRequest{RunId: run, Op: "release", HoldReason: "unknown"}); r.GetStatus() != hostcall.StatusDone || r.GetState().GetFrozen() {
		t.Errorf("released the last hold = %v; want it thawed", r)
	}
	if r := f.call(run, "stop", nil); r.GetStatus() != hostcall.StatusDone {
		t.Errorf("stop after the release = %v", r)
	}
	if calls := strings.Join(f.engine.called(), ","); strings.Count(calls, "boot "+run) != 1 || strings.Count(calls, "freeze "+run) != 1 || strings.Count(calls, "thaw "+run) != 1 {
		t.Errorf("engine calls = %v; want one boot, one freeze and one thaw", calls)
	}
}

func TestAHeldVMIsFrozenAgainAfterAFailedSave(t *testing.T) {
	f := newFixture(t)
	f.holds = newFakeHolds()
	_ = f.svc.Close()
	f.open()
	const run = "run-nnnnnnnnnn"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "admin"})
	f.engine.saveErr = errors.New("snapshot failed")
	if r := f.call(run, "save", nil); r.GetStatus() != hostcall.StatusFailed || !r.GetState().GetFrozen() {
		t.Errorf("failed save of a held VM = %v; want it frozen again", r)
	}
}

func TestAHeldVMIsKilledBeforeItsDestroy(t *testing.T) {
	f := newFixture(t)
	f.holds = newFakeHolds()
	_ = f.svc.Close()
	f.open()
	const run = "run-oooooooooo"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "ended"})
	if r := f.call(run, "destroy", nil); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("destroy = %v", r)
	}
	calls := f.engine.called()
	if i := slices.Index(calls, "end "+run); i < 0 || i+1 >= len(calls) || calls[i+1] != "destroy "+run {
		t.Errorf("engine calls = %v; want an end just before the destroy", calls)
	}
}

func TestAGroupThawFreezesAHeldVMFirst(t *testing.T) {
	f := newFixture(t)
	holds := newFakeHolds()
	f.holds = holds
	_ = f.svc.Close()
	f.open()
	const run = "run-qqqqqqqqqq"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	// The agent wrote the hold down and stopped before it froze the VM.
	holds.generation[run], holds.held[run] = 1, []string{"admin"}
	if _, err := f.svc.Group(t.Context(), &hostpb.GroupRequest{Action: "thaw"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.engine.State(t.Context(), run); !v.Frozen {
		t.Errorf("a held VM runs after the group's thaw: %+v", v)
	}
}

func TestAHoldOfAnotherGenerationIsRefused(t *testing.T) {
	f := newFixture(t)
	f.holds = newFakeHolds()
	_ = f.svc.Close()
	f.open()
	const run = "run-rrrrrrrrrr"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	f.send(&hostpb.CallRequest{RunId: run, Op: "hold", HoldReason: "admin"})
	f.seq++
	r, err := f.svc.Call(t.Context(), &hostpb.CallRequest{RunId: run, Op: "release", HoldReason: "admin", OpId: "op-newer", Generation: 2, Seq: f.seq})
	if err != nil {
		t.Fatal(err)
	}
	if r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "generation 1 on this machine, not 2") {
		t.Errorf("release of generation 2 for a VM of generation 1 = %v", r)
	}
	if v, _ := f.engine.State(t.Context(), run); !v.Frozen {
		t.Errorf("the refused release thawed the VM: %+v", v)
	}
}

func TestANewerGenerationOnlyEndsAndDestroysTheOlderVM(t *testing.T) {
	f := newFixture(t)
	f.holds = newFakeHolds()
	_ = f.svc.Close()
	f.open()
	const run = "run-ssssssssss"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	at := func(op string, req *hostpb.CallRequest) *hostpb.CallReply {
		t.Helper()
		f.seq++
		req.RunId, req.Op, req.OpId, req.Generation, req.Seq = run, op, fmt.Sprintf("op-%s-%d", op, f.seq), 2, f.seq
		r, err := f.svc.Call(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, op := range []string{"boot", "stop", "pause", "resume", "save", "restore", "hold", "release"} {
		if r := at(op, &hostpb.CallRequest{HoldReason: "admin"}); r.GetStatus() != hostcall.StatusRefused || !strings.Contains(r.GetError(), "generation 1 on this machine, not 2") {
			t.Errorf("%s at generation 2 = %v", op, r)
		}
	}
	newer := hostSpec(run)
	newer.EgressList.Generation = 2
	admitted := at("admit", &hostpb.CallRequest{})
	if r := at("create", &hostpb.CallRequest{Spec: newer, Reservation: admitted.GetReservation()}); r.GetStatus() != hostcall.StatusFailed || !strings.Contains(r.GetError(), "already has a VM") {
		t.Errorf("create at generation 2 over generation 1's VM = %v", r)
	}
	for _, op := range []string{"end", "destroy"} {
		if r := at(op, &hostpb.CallRequest{}); r.GetStatus() != hostcall.StatusDone {
			t.Errorf("%s at generation 2 of generation 1's VM = %v", op, r)
		}
	}
	admitted = at("admit", &hostpb.CallRequest{})
	if r := at("create", &hostpb.CallRequest{Spec: newer, Reservation: admitted.GetReservation()}); r.GetStatus() != hostcall.StatusDone || r.GetState().GetGeneration() != 2 {
		t.Errorf("create at generation 2 after the destroy = %v", r)
	}
}

func TestAHoldAboutAnotherGenerationLeavesTheVMRunning(t *testing.T) {
	f := newFixture(t)
	holds := newFakeHolds()
	f.holds = holds
	_ = f.svc.Close()
	f.open()
	const run = "run-llllllllll"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	holds.generation[run], holds.held[run] = 7, []string{"admin"}
	if r := f.call(run, "stop", nil); r.GetStatus() != hostcall.StatusDone || len(r.GetState().GetHolds()) != 0 {
		t.Errorf("stop with a hold of generation 7 = %v", r)
	}
}

func TestEachOperationTellsTheFreezeHowLongItRuns(t *testing.T) {
	f := newFixture(t)
	holds := newFakeHolds()
	f.holds = holds
	_ = f.svc.Close()
	f.open()
	const run = "run-mmmmmmmmmm"
	f.call(run, "create", hostSpec(run))
	f.engine.memoryMiB = 2048
	for _, op := range []string{"boot", "pause", "resume", "save", "restore", "stop", "end", "destroy"} {
		if r := f.call(run, op, nil); r.GetStatus() != hostcall.StatusDone {
			t.Fatalf("%s = %v", op, r)
		}
	}
	want := []string{
		"create " + opTimeout.String(), "boot " + vm.BootBound.String(), "pause " + vm.PauseBound.String(), "resume " + vm.ResumeBound.String(),
		"save " + vm.SaveBound(2048).String(), "restore " + vm.RestoreBound.String(), "stop " + vm.StopBound.String(), "destroy " + vm.DestroyBound.String(),
	}
	holds.mu.Lock()
	defer holds.mu.Unlock()
	if !slices.Equal(holds.ops, want) || holds.open != 0 {
		t.Errorf("operations = %v, %d open; want %v, none open", holds.ops, holds.open, want)
	}
}

func TestAStopInAFrozenGroupIsRefused(t *testing.T) {
	f := newFixture(t)
	const run = "run-hhhhhhhhhh"
	f.call(run, "create", hostSpec(run))
	f.engine.stopErr = vm.ErrGroupFrozen
	if r := f.call(run, "stop", nil); r.GetStatus() != hostcall.StatusRefused || r.GetError() != vm.ErrGroupFrozen.Error() {
		t.Errorf("stop in a frozen group = %v", r)
	}
}

func TestARefusedNewerCreateLeavesTheVMItsGenerationAndList(t *testing.T) {
	f := newFixture(t)
	const run = "run-jjjjjjjjjj"
	f.call(run, "create", hostSpec(run))
	newer := hostSpec(run)
	newer.EgressList = &hostpb.EgressRequest{RunId: run, Generation: 2, Hosts: []string{"other.example"}, Version: 9}
	admitted, _ := f.svc.Call(t.Context(), &hostpb.CallRequest{OpId: "op-newer-admit", RunId: run, Generation: 2, Seq: 1, Op: "admit"})
	r, _ := f.svc.Call(t.Context(), &hostpb.CallRequest{OpId: "op-newer", RunId: run, Generation: 2, Seq: 2, Op: "create", Spec: newer, Reservation: admitted.GetReservation()})
	if r.GetStatus() != hostcall.StatusFailed || r.GetState().GetGeneration() != 1 || r.GetState().GetSeq() != 0 {
		t.Fatalf("create over a live VM = %v", r)
	}
	list, _ := f.svc.List(t.Context(), &hostpb.ListRequest{})
	if len(list.GetVms()) != 1 || list.GetVms()[0].GetGeneration() != 1 || list.GetVms()[0].GetSeq() != 0 {
		t.Errorf("list = %v", list)
	}
	f.egress.mu.Lock()
	defer f.egress.mu.Unlock()
	if got := f.egress.lists[run]; got.GetVersion() != 3 {
		t.Errorf("the live VM's egress list became %v", got)
	}
}

func TestAMalformedEnvironmentEntryIsNotRepeated(t *testing.T) {
	f := newFixture(t)
	const run = "run-kkkkkkkkkk"
	spec := hostSpec(run)
	spec.Env = append(spec.Env, "sk-live-s3cret")
	r := f.call(run, "create", spec)
	if r.GetStatus() != hostcall.StatusRefused || r.GetError() != "environment entry 3 is not KEY=value" {
		t.Errorf("create = %v", r)
	}
	data, _ := os.ReadFile(f.journal)
	if strings.Contains(string(data), "sk-live") {
		t.Errorf("the journal holds the entry: %s", data)
	}
}

func TestAnEngineCallHasADeadline(t *testing.T) {
	f := newFixture(t)
	const run = "run-llllllllll"
	f.call(run, "create", hostSpec(run))
	f.call(run, "boot", nil)
	f.engine.mu.Lock()
	defer f.engine.mu.Unlock()
	if !f.engine.bootDeadline {
		t.Error("boot ran with no deadline")
	}
}

func TestAHalfMadeVMListsByTheCreateThatMadeIt(t *testing.T) {
	f := newFixture(t)
	const run = "run-mmmmmmmmmm"
	f.engine.halfMake = true
	if r := f.call(run, "create", hostSpec(run)); r.GetStatus() != hostcall.StatusFailed {
		t.Fatalf("create = %v", r)
	}
	created := f.seq
	// The agent restarts; a newer generation's create then finds the VM.
	_ = f.svc.Close()
	f.open()
	newer := hostSpec(run)
	newer.EgressList.Generation = 2
	admitted, _ := f.svc.Call(t.Context(), &hostpb.CallRequest{OpId: "op-newer-admit", RunId: run, Generation: 2, Seq: 1, Op: "admit"})
	r, _ := f.svc.Call(t.Context(), &hostpb.CallRequest{OpId: "op-newer", RunId: run, Generation: 2, Seq: 2, Op: "create", Spec: newer, Reservation: admitted.GetReservation()})
	if r.GetStatus() != hostcall.StatusFailed || r.GetState().GetGeneration() != 1 || r.GetState().GetSeq() != 0 {
		t.Errorf("newer create = %v", r)
	}
	list, err := f.svc.List(t.Context(), &hostpb.ListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.GetVms()) != 1 || !list.GetVms()[0].GetPartial() || list.GetVms()[0].GetGeneration() != 1 || list.GetVms()[0].GetSeq() != 0 {
		t.Errorf("list = %v, want the half-made VM at generation 1 (create was sequence %d)", list, created)
	}
}

func TestNoStartWhileTheGateIsShut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	admitted := f.call("run-b", "admit", nil)
	f.gate = errors.New("this machine is draining")
	if r := f.call("run-a", "admit", nil); r.GetStatus() != hostcall.StatusRefused || r.GetError() != "this machine is draining" || r.GetReservation() != nil {
		t.Fatalf("admit behind a shut gate = %v", r)
	}
	create := &hostpb.CallRequest{RunId: "run-b", Op: "create", Spec: hostSpec("run-b"), Reservation: admitted.GetReservation()}
	if r := f.send(create); r.GetStatus() != hostcall.StatusRefused || r.GetError() != "this machine is draining" || len(f.engine.vms) != 0 {
		t.Fatalf("create of a start admitted before the gate shut = %v, %d VMs", r, len(f.engine.vms))
	}
	f.gate = nil
	if r := f.call("run-a", "admit", nil); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit once the gate opened = %v", r)
	}
}

// A create holds the gate from before it makes anything until it has
// ended, so a drain that begins meanwhile does not find the machine empty.
func TestACreateHoldsTheGateUntilItEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	admitted := f.call("run-a", "admit", nil)
	if n := f.inGate.Load(); n != 0 {
		t.Fatalf("%d calls hold the gate after an admit", n)
	}
	f.engine.creating = make(chan struct{})
	done := make(chan *hostpb.CallReply, 1)
	go func() {
		done <- f.send(&hostpb.CallRequest{RunId: "run-a", Op: "create", Spec: hostSpec("run-a"), Reservation: admitted.GetReservation()})
	}()
	<-f.engine.creating
	if n := f.inGate.Load(); n != 1 {
		t.Fatalf("%d calls hold the gate while the VM is being made, want the create", n)
	}
	f.engine.creating <- struct{}{}
	if r := <-done; r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if n := f.inGate.Load(); n != 0 {
		t.Fatalf("%d calls hold the gate after the create ended", n)
	}
}
