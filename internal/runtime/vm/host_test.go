package vm

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// stopsRefused fails the test on a unit stop, which End and a Destroy in a
// frozen slice must never send.
type stopsRefused struct {
	*fakeUnits
	t *testing.T
}

func (u stopsRefused) Stop(_ context.Context, name string) error {
	u.t.Errorf("unit %s stopped through systemd", name)
	return errors.New("refused")
}

// stopsOnlyEnded fails the test on a systemd stop of a unit that still
// runs, which a Destroy in a frozen slice must kill first.
type stopsOnlyEnded struct {
	*fakeUnits
	t *testing.T
}

func (u stopsOnlyEnded) Stop(ctx context.Context, name string) error {
	if up, _ := u.State(ctx, name); up.Active {
		u.t.Errorf("running unit %s stopped through systemd", name)
	}
	return u.fakeUnits.Stop(ctx, name)
}

// killedByKernel stands in for the kernel: once something writes 1 to the
// cgroup.kill of run-a's unit, its processes are gone.
func killedByKernel(t *testing.T, u *fakeUnits) {
	const key = "run-a"
	t.Helper()
	kill := filepath.Join(u.cgroup(unitName(key)), "cgroup.kill")
	if err := os.WriteFile(kill, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range 1000 {
			if data, _ := os.ReadFile(kill); string(data) == "1" {
				_ = u.Stop(context.Background(), unitName(key))
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
}

func freezeGroup(t *testing.T, u *fakeUnits, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(u.cgroups, runtime.SessionSlice, "cgroup.freeze"), []byte(value+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHostListsAHalfMadeVMThatTheServerNeverSees(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := os.MkdirAll(filepath.Join(h.engine.root, "run-p"), 0o700); err != nil {
		t.Fatal(err)
	}
	vms, err := host.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(vms) != 2 || vms[0].Key != "run-a" || vms[0].Partial || !vms[0].Booted || !vms[0].UnitActive || vms[0].Exited ||
		vms[1].Key != "run-p" || !vms[1].Partial || vms[1].UnitActive {
		t.Fatalf("list = %+v", vms)
	}
	if !slices.Equal(vms[0].MountTargets, mountTargets(mustLoad(t, h.engine, "run-a"))) || vms[0].Image != "cloudfield/standard:1" || vms[0].Fingerprint != "fp-1" {
		t.Errorf("run-a = %+v", vms[0])
	}
	// A server lists, settles and freezes only VMs with a record.
	if keys, err := h.engine.keys(); err != nil || !slices.Equal(keys, []string{"run-a"}) {
		t.Errorf("keys = %v, %v", keys, err)
	}
	if err := host.Destroy(t.Context(), "run-p"); err != nil {
		t.Fatal(err)
	}
	if _, err := host.State(t.Context(), "run-p"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("state of a destroyed partial VM = %v", err)
	}
}

func TestHostCensusMonitorTiming(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	keys := []string{teamA + "-a", teamA + "-b", teamB + "-c"}
	for _, key := range keys {
		h.createStarted(key, sessionSpec(key))
	}
	if err := newCHAPI(h.engine.path(keys[2], apiSocket)).pause(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The first two monitors accept connections but cannot answer vm.info.
	for _, key := range keys[:2] {
		vmm := h.units.vmm(key)
		vmm.mu.Lock()
		defer vmm.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	vms, err := host.ListForCensus(ctx)
	if err != nil || ctx.Err() != nil || len(vms) != len(keys) {
		t.Fatalf("census returned %d VMs, error %v, context %v", len(vms), err, ctx.Err())
	}
	for i, v := range vms {
		if v.Key != keys[i] || !v.UnitActive || v.Exited || v.Paused != (i == 2) {
			t.Errorf("VM %d = %s, active %t, exited %t, paused %t", i, v.Key, v.UnitActive, v.Exited, v.Paused)
		}
	}
}

func TestHostListGivesUpWaitingToRecordALostVM(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	h.createStarted(key, sessionSpec(key))
	if err := h.units.Stop(t.Context(), unitName(key)); err != nil {
		t.Fatal(err)
	}
	unlock := h.engine.lock(key)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	listed := make(chan error, 1)
	go func() {
		_, err := (&Host{e: h.engine}).List(ctx)
		listed <- err
	}()
	select {
	case err := <-listed:
		unlock()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("list behind a held lock = %v, want deadline exceeded", err)
		}
	case <-time.After(5 * time.Second):
		unlock()
		<-listed
		t.Fatal("list waited for the VM lock past its deadline")
	}
	if rec := mustLoad(t, h.engine, key); rec.Exited || rec.Lost {
		t.Fatal("the canceled list recorded a lost VM")
	}
}

func TestHostEndKillsTheUnitInAFrozenGroupWithoutStoppingIt(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	freezeGroup(t, h.units, "1")
	h.engine.units = stopsRefused{h.units, t}
	killedByKernel(t, h.units)
	if err := host.End(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	vm, err := host.State(t.Context(), "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if vm.UnitActive || !vm.Exited || vm.ExitCode != killedExitCode {
		t.Errorf("state after end = %+v", vm)
	}
	// Ending an ended VM, or one never made, waits for nothing.
	if err := host.End(t.Context(), "run-a"); err != nil {
		t.Errorf("second end = %v", err)
	}
	if err := host.End(t.Context(), "run-none"); err != nil {
		t.Errorf("end of no VM = %v", err)
	}
}

func TestHostEndKillsAVMWhoseLockAStuckCallHolds(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	killedByKernel(t, h.units)
	unlock := h.engine.lock("run-a")
	ended := make(chan error, 1)
	go func() { ended <- host.End(context.Background(), "run-a") }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if up, err := h.engine.running(t.Context(), "run-a"); err == nil && !up {
			break
		}
		if time.Now().After(deadline) {
			unlock()
			t.Fatal("the VM still runs while a call holds its lock")
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("end returned before the call let go of the VM: %v", err)
	default:
	}
	// The call that holds the lock starts the unit again before it lets go,
	// once the first kill has seen the unit go.
	time.Sleep(20 * powerOffPoll)
	last := h.units.last()
	if err := h.units.Start(t.Context(), last.name, last.argv, last.properties); err != nil {
		unlock()
		t.Fatal(err)
	}
	killedByKernel(t, h.units)
	unlock()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	vm, err := host.State(t.Context(), "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if vm.UnitActive || !vm.Exited || vm.ExitCode != killedExitCode {
		t.Errorf("state after end = %+v", vm)
	}
}

func TestHostEndWaitsForADeactivatingUnit(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	cgroup := h.units.cgroup(unitName("run-a"))
	kill := filepath.Join(cgroup, "cgroup.kill")
	if err := os.WriteFile(kill, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var gone atomic.Bool
	go func() {
		for range 1000 {
			if data, _ := os.ReadFile(kill); string(data) == "1" {
				break
			}
			time.Sleep(time.Millisecond)
		}
		// Inactive at once, its cgroup gone only later, as systemd's
		// deactivating state reads.
		h.units.mu.Lock()
		vmm := h.units.active[unitName("run-a")]
		delete(h.units.active, unitName("run-a"))
		h.units.mu.Unlock()
		vmm.close()
		time.Sleep(100 * time.Millisecond)
		gone.Store(true)
		_ = os.RemoveAll(cgroup)
	}()
	if err := host.End(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if !gone.Load() {
		t.Error("end returned while the unit still held its cgroup")
	}
}

func TestHostStateReadsAPausedVM(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := host.Pause(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if vm, err := host.State(t.Context(), "run-a"); err != nil || !vm.Paused {
		t.Fatalf("state after pause = %+v, %v", vm, err)
	}
	if err := host.Resume(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if vm, err := host.State(t.Context(), "run-a"); err != nil || vm.Paused {
		t.Errorf("state after resume = %+v, %v", vm, err)
	}
}

func TestHostMemoryIsTheUnitsAsTheSaveTimesIt(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	// The monitor is gone: the memory comes from the record alone.
	h.units.vmm("run-a").close()
	got, err := host.MemoryMiB("run-a")
	if err != nil || got != unitMemoryMiB(mustLoad(t, h.engine, "run-a")) || got <= 0 {
		t.Errorf("memory = %d, %v", got, err)
	}
	if _, err = host.MemoryMiB("run-none"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("memory of no VM = %v", err)
	}
}

func TestHostStateOfAFrozenVMAsksNothingOfItsMonitor(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	h.createStarted("run-b", sessionSpec("run-b"))
	if froze, err := host.Freeze("run-a"); !froze || err != nil {
		t.Fatalf("freeze = %v, %v", froze, err)
	}
	// Frozen monitors: each API socket takes a connection and never answers.
	for _, key := range []string{"run-a", "run-b"} {
		h.units.vmm(key).close()
		l, err := net.Listen("unix", h.engine.path(key, apiSocket))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				t.Cleanup(func() { _ = c.Close() })
			}
		}()
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if vm, err := host.State(ctx, "run-a"); err != nil || !vm.Frozen || vm.Paused {
		t.Errorf("state of a frozen VM = %+v, %v", vm, err)
	}
	freezeGroup(t, h.units, "1")
	if vm, err := host.State(ctx, "run-b"); err != nil || vm.Paused {
		t.Errorf("state of a VM in a frozen group = %+v, %v", vm, err)
	}
	if ctx.Err() != nil {
		t.Error("state waited for a frozen monitor")
	}
}

func TestHostStopIsRefusedWhileTheGroupIsFrozen(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	freezeGroup(t, h.units, "1")
	if err := host.Stop(t.Context(), "run-a", time.Second); err == nil || err.Error() != "the machine's VMs are frozen; a stop now would run the VM" {
		t.Fatalf("stop in a frozen group = %v", err)
	}
	if up, _ := h.engine.running(t.Context(), "run-a"); !up {
		t.Fatal("a refused stop ended the VM")
	}
	freezeGroup(t, h.units, "0")
	if err := host.Stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if vm, err := host.State(t.Context(), "run-a"); err != nil || !vm.Exited {
		t.Errorf("state after stop = %+v, %v", vm, err)
	}
}

func TestHostDestroyInAFrozenGroupKillsFirst(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	freezeGroup(t, h.units, "1")
	h.engine.units = stopsOnlyEnded{h.units, t}
	killedByKernel(t, h.units)
	if err := host.Destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.engine.dir("run-a")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("VM directory after destroy: %v", err)
	}
}

func TestHostRefusesAKeyThatLeavesTheVMsSlice(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	outside := filepath.Join(h.units.cgroups, "system.slice", "sshd.service")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cgroup.kill", "cgroup.freeze"} {
		if err := os.WriteFile(filepath.Join(outside, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	key := "x/../../system.slice/sshd"
	if err := host.End(t.Context(), key); err == nil {
		t.Error("end of a key outside the slice succeeded")
	}
	if _, err := host.Freeze(key); err == nil {
		t.Error("freeze of a key outside the slice succeeded")
	}
	if err := host.Thaw(key); err == nil {
		t.Error("thaw of a key outside the slice succeeded")
	}
	if _, err := host.VsockPath(key); err == nil {
		t.Error("vsock path of a key outside the slice")
	}
	for _, name := range []string{"cgroup.kill", "cgroup.freeze"} {
		if data, _ := os.ReadFile(filepath.Join(outside, name)); len(data) != 0 {
			t.Errorf("%s outside the slice was written: %q", name, data)
		}
	}
}

func TestHostCreatesSessionsOnly(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	spec := sessionSpec("run-a")
	spec.CreationKey = "terminal:m-1"
	if err := host.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "a host runs session VMs only") {
		t.Errorf("create of a terminal = %v", err)
	}
	if err := host.Create(t.Context(), sessionSpec("run-b")); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-b"); rec.Key != "run-b" || !rec.session() {
		t.Errorf("record = %+v", rec)
	}
}

func mustLoad(t *testing.T, e *engine, key string) *record {
	t.Helper()
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestWakeCountSurvivesAnEngineReload(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	ctx := t.Context()
	const key = "run-a"
	h.createStarted(key, sessionSpec(key))
	check := func(want uint64) {
		t.Helper()
		rec, err := h.engine.load(key)
		if err != nil {
			t.Fatal(err)
		}
		state, err := host.State(ctx, key)
		if err != nil || state.WakeCount != want || rec.WakeCount != want || state.Boots != 1 {
			t.Fatalf("record %d, state %d, boots %d, want wake %d: %v", rec.WakeCount, state.WakeCount, state.Boots, want, err)
		}
	}
	check(1)
	if err := host.Pause(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := host.Resume(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(2)
	if err := host.Save(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(2)
	if err := host.Restore(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(3)
}

func TestWakeCountIsReservedBeforeThaw(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	h.createWithCheckoutDisk(key)
	ctx := t.Context()
	if err := h.engine.pause(ctx, key); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load(key)
	if err != nil {
		t.Fatal(err)
	}
	rec.WakeCount = ^uint64(0)
	if err := h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.resume(ctx, key); err == nil || !h.guest(key).isSessionFrozen() {
		t.Fatal("ran a session without recording the wake")
	}
}
