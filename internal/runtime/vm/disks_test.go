package vm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"golang.org/x/sys/unix"
)

// A session takes no more of the host through /tmp and nested Docker than
// its data disk holds, half what a member's environment VM gets. Its swap
// file is added to the disk, so a larger memory limit leaves the session the
// same room, and root keeps a share of the disk. The session's database disk
// stays the session's whole.
func TestANewVMsDataDiskHoldsTheSessionsRoomAndItsSwap(t *testing.T) {
	h := newHarness(t)
	state := t.TempDir()
	small, large := sessionSpec("run-a"), sessionSpec("run-b")
	small.Mounts = []runtime.Mount{{HostPath: state, Subpath: "0", ContainerPath: "/root/.codex/vm-sqlite", Kind: runtime.MountState}}
	large.MemoryLimitBytes = 64 << 30
	env := terminalSpec()
	env.MemoryLimitBytes = 2 << 30
	for _, vm := range []struct {
		key  string
		spec runtime.Spec
		opts options
	}{{"run-a", small, options{Kind: vmkind.Session}}, {"run-b", large, options{Kind: vmkind.Session}}, {"run-c", sessionSpec("run-c"), options{Kind: vmkind.Session, NoSwap: true}}, {"terminal-m1", env, options{Kind: vmkind.Terminal}}} {
		if _, err := h.engine.create(t.Context(), vm.key, vm.spec, vm.opts); err != nil {
			t.Fatal(err)
		}
	}
	want := []fakeDataDisk{
		{h.engine.path("run-a", dataDisk), 16<<30 + 512<<20, 5},
		{filepath.Join(state, stateDiskFile), 1 << 30, 0},
		{h.engine.path("run-b", dataDisk), 16<<30 + 16<<30, 5},
		{h.engine.path("run-c", dataDisk), 16 << 30, 5},
		{h.engine.path("terminal-m1", dataDisk), 32<<30 + 512<<20, 5},
	}
	if !slices.Equal(h.images.dataDisks, want) {
		t.Errorf("the VMs' data disks, each with its size and root's percent:\n got %+v\nwant %+v", h.images.dataDisks, want)
	}
}

// A data disk's size is its file's, set when the VM was created: a VM from
// before a server update keeps the disk it has through a stop and start, a
// sleep and wake, and a server restart.
func TestAnExistingVMKeepsItsDataDisk(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	disk := h.engine.path("run-a", dataDisk)
	const before = 128 << 30
	if err := os.Truncate(disk, before); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	after := h.newEngine(filepath.Dir(h.engine.root))
	if err := after.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := after.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(disk); err != nil || info.Size() != before || len(h.images.dataDisks) != 1 {
		t.Errorf("after a stop, a sleep and a server restart: data disk %v, %v, with %d made; want the one of %d bytes", info, err, len(h.images.dataDisks), int64(before))
	}
	if got := launchDisks(t, h.units.last().launch.Args)["data"]["path"]; got != disk {
		t.Errorf("the VM started on the data disk %q, want %s", got, disk)
	}
}

func TestSessionDiskReadingRejectsAPartialCount(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	id := runtime.ID(idPrefix + key)
	if _, err := h.engine.create(t.Context(), key, sessionSpec(key), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.engine.path(key, rootDisk), bytes.Repeat([]byte{1}, 1<<14), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{vms: h.engine}
	if parts, whole := rt.SessionDiskReading(id); !whole || parts.Root == 0 {
		t.Fatalf("intact VM: %+v, whole %t", parts, whole)
	}
	if err := os.Remove(h.engine.path(key, dataDisk)); err != nil {
		t.Fatal(err)
	}
	if parts, whole := rt.SessionDiskReading(id); whole || parts.Root == 0 {
		t.Errorf("missing data disk: %+v, whole %t, want partial root count", parts, whole)
	}
	if err := os.Remove(h.engine.recordPath(key)); err != nil {
		t.Fatal(err)
	}
	if _, whole := rt.SessionDiskReading(id); whole {
		t.Error("VM without a record reported a complete disk count")
	}
}

func TestDiskUseCountsTheBlocksOfEachVMsDisks(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	h.createStarted("run-b", sessionSpec("run-b"))
	for _, name := range []string{rootDisk, dataDisk} {
		if err := os.WriteFile(h.engine.path("run-a", name), bytes.Repeat([]byte{1}, 1<<20), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	use, err := h.engine.diskUse()
	if err != nil {
		t.Fatal(err)
	}
	a, b := use[runtime.ID(idPrefix+"run-a")], use[runtime.ID(idPrefix+"run-b")]
	if a.Root < 1<<20 || a.Data < 1<<20 || a.Total() != a.Root+a.Data || b.Total() >= 1<<20 || len(use) != 2 {
		t.Errorf("disk use = %+v; want 1 MiB each for run-a's root and data disks and nothing for run-b", use)
	}
}

// A VM's saved memory goes with it, and so does the prepared base of its
// checkout disk while no other session or kept disk links it. The base of
// its root disk, an image other sessions start from, is not its own.
func TestDiskUseCountsSavedMemoryAndABaseOnlyThisSessionPins(t *testing.T) {
	h := newHarness(t)
	h.createWithCheckoutDisk("run-a")
	write := func(path string, n int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.Repeat([]byte{1}, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	disk, prepared := filepath.Join(t.TempDir(), "disk.qcow2"), filepath.Join(t.TempDir(), "disk.raw")
	write(disk, 1<<20)
	write(prepared, 4<<20)
	write(h.engine.path("run-a", "root.img.sha256-b.base"), 2<<20)
	write(h.engine.path("run-a", snapshotDir+"/memory-ranges"), 3<<20)
	if err := os.Link(prepared, disk+".prepared-checkout-ws-c1-1000-1000.base"); err != nil {
		t.Fatal(err)
	}
	unlock := h.engine.lock("run-a")
	rec, err := h.engine.load("run-a")
	if err == nil {
		rec.CheckoutDisks[0].Disk = vmimage.Disk{Path: disk, Format: vmimage.FormatQcow2}
		err = h.engine.store(rec)
	}
	unlock()
	if err != nil {
		t.Fatal(err)
	}
	parts := func() runtime.DiskParts {
		t.Helper()
		use, err := h.engine.diskUse()
		if err != nil {
			t.Fatal(err)
		}
		return use[runtime.ID(idPrefix+"run-a")]
	}
	if p := parts(); p.Checkouts < 1<<20 || p.Base < 4<<20 || p.Memory < 3<<20 || p.Root != 0 {
		t.Errorf("disk use = %+v; want the checkout disk, its 4 MiB base and 3 MiB of saved memory, and no root disk", p)
	}
	if err := os.Link(prepared, filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	if p := parts(); p.Base != 0 || p.Checkouts < 1<<20 {
		t.Errorf("disk use with the base linked elsewhere too = %+v; want the base left out", p)
	}
}

func TestHoldDisksStopsAFrozenVMUntilItsResume(t *testing.T) {
	h := newHarness(t)
	h.createWithCheckoutDisk("run-b")
	if err := h.engine.pause(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.holdDisks(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if !h.engine.halted(t.Context(), "run-b") || !h.guest("run-b").isSessionFrozen() {
		t.Fatal("a held VM runs on, or its session thawed")
	}
	if err := h.engine.holdDisks(t.Context(), "run-b"); err != nil {
		t.Errorf("holding a held VM again = %v", err)
	}
	if err := h.engine.resume(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if h.engine.halted(t.Context(), "run-b") || h.guest("run-b").isSessionFrozen() {
		t.Error("resume left the held VM stopped or its session frozen")
	}
}

// A VM the disk guard holds still runs, so a capture only starts its vCPUs:
// no second boot, and its session stays frozen.
func TestBootForCaptureStartsTheVCPUsOfAHeldVM(t *testing.T) {
	h := newHarness(t)
	h.createWithCheckoutDisk("run-b")
	if err := h.engine.pause(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.holdDisks(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-b")
	boots := len(g.boots)
	if err := (&Runtime{vms: h.engine}).BootForCapture(t.Context(), runtime.ID(idPrefix+"run-b")); err != nil {
		t.Fatal(err)
	}
	if h.engine.halted(t.Context(), "run-b") || !g.isSessionFrozen() || len(g.boots) != boots {
		t.Errorf("after the capture boot: halted %v, frozen %v, boots %d, want %d", h.engine.halted(t.Context(), "run-b"), g.isSessionFrozen(), len(g.boots), boots)
	}
}

// A capture boot waits for the lock of a VM no longer than its context, as
// a call that holds the lock can run on past the capture's limit.
func TestBootForCaptureGivesUpWaitingForAHeldLock(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	unlock := h.engine.lock("run-a")
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	booted := make(chan error, 1)
	go func() { booted <- (&Runtime{vms: h.engine}).BootForCapture(ctx, runtime.ID(idPrefix+"run-a")) }()
	select {
	case err := <-booted:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("capture boot behind a held lock = %v, want its context's deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the capture boot still waits for the lock after its context ended")
	}
}

// Stopping a VM waits for its lock no longer than its context: a capture
// boot that gave up behind a held lock stops the VM after.
func TestStopGivesUpWaitingForAHeldLock(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	unlock := h.engine.lock("run-a")
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- h.engine.stop(ctx, "run-a", 0) }()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stop behind a held lock = %v, want its context's deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stop still waits for the lock after its context ended")
	}
}

// A VM that boots for capture serves no git until the boot returns: a
// caller would wait on its guest for as long as the boot.
func TestAVMBootingForCaptureServesNoGit(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	hold := make(chan struct{})
	g.mu.Lock()
	g.pingHold = hold
	g.mu.Unlock()
	rt := &Runtime{vms: h.engine}
	booted := make(chan error, 1)
	go func() { booted <- rt.BootForCapture(t.Context(), runtime.ID(idPrefix+"run-a")) }()
	deadline := time.After(10 * time.Second)
	for up, _ := h.engine.running(t.Context(), "run-a"); !up; up, _ = h.engine.running(t.Context(), "run-a") {
		select {
		case <-deadline:
			t.Fatal("the capture boot did not start the VM")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := rt.Git(t.Context(), "run-a"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("git of a VM booting for capture = %v, want %v", err, guest.ErrVMNotRunning)
	}
	close(hold)
	if err := <-booted; err != nil {
		t.Fatal(err)
	}
}

// A restore's wait for its guest's answer ends with the caller's context,
// as a capture boot's limit does, and leaves the guest running.
func TestARestoreStopsWaitingForTheGuestWithItsContext(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	hold := make(chan struct{})
	defer close(hold)
	g.mu.Lock()
	g.pingHold = hold
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	restored := make(chan error, 1)
	go func() { restored <- h.engine.restore(ctx, "run-a") }()
	select {
	case err := <-restored:
		g.mu.Lock()
		held := g.pingHeld
		g.mu.Unlock()
		if !held || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("restore = %v, held a live ping = %t, want the deadline while waiting for the helper", err, held)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the restore still waits for its guest after its context ended")
	}
	if up, err := h.engine.running(t.Context(), "run-a"); err != nil || !up {
		t.Errorf("after the restore gave up the VM runs = %v, %v; want it left running", up, err)
	}
}

// A saved VM is restored for capture, not started from its disks: its saved
// memory may hold writes its disks do not. Its session stays frozen, so the
// agent a sleep saved running does not work on.
func TestBootForCaptureRestoresASavedVM(t *testing.T) {
	h := newHarness(t)
	h.createWithCheckoutDisk("run-a")
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	g := h.guest("run-a")
	boots := len(g.boots)
	if err := (&Runtime{vms: h.engine}).BootForCapture(t.Context(), runtime.ID(idPrefix+"run-a")); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil || rec.Saved || len(g.boots) != boots || !g.isSessionFrozen() {
		t.Errorf("after the capture boot: %v, saved %v, boots %d (want %d), frozen %v; want the VM restored with its session frozen",
			err, rec != nil && rec.Saved, len(g.boots), boots, g.isSessionFrozen())
	}
}

// A capture of a VM still running its session reattaches to it: the VM
// holds that session, not a capture's stand-in.
func TestBootForCaptureOfARunningVMLeavesItTheSession(t *testing.T) {
	h := newHarness(t)
	id := h.createStarted("run-a", sessionSpec("run-a"))
	g := h.guest("run-a")
	main := g.procs[guest.MainID]
	rt := &Runtime{vms: h.engine}
	if err := rt.BootForCapture(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if g.procs[guest.MainID] != main {
		t.Fatal("the capture replaced the main process of the running VM")
	}
	if rt.CaptureCold(id) {
		t.Fatal("during the capture the running session VM reads as a capture's stand-in")
	}
	rt.EndCapture(id)
	restarted := &Runtime{vms: h.newEngine(filepath.Dir(h.engine.root))}
	if rt.CaptureCold(id) || restarted.CaptureCold(id) {
		t.Errorf("CaptureCold = %v, after a restart %v; want the running session VM never marked a capture's stand-in",
			rt.CaptureCold(id), restarted.CaptureCold(id))
	}
}

// A VM booted for capture serves git only to the capture's own calls until
// EndCapture: a write that reached it after the capture staged the tree
// would be in no commit. Nor is it frozen meanwhile.
func TestAVMBootedForCaptureServesOnlyTheCaptureUntilItEnds(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-a")
	if err := rt.BootForCapture(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Git(t.Context(), "run-a"); !errors.Is(err, guest.ErrVMNotRunning) {
		t.Errorf("git for another caller of a VM booted for capture = %v, want %v", err, guest.ErrVMNotRunning)
	}
	if _, err := rt.Git(runtime.ForCapture(t.Context()), "run-a"); err != nil {
		t.Errorf("git for the capture of a VM booted for it: %v", err)
	}
	if froze, err := h.engine.freeze("run-a"); froze || err == nil {
		t.Errorf("freeze of a VM booted for capture = %t, %v; want it refused", froze, err)
	}
	rt.EndCapture(id)
	if _, err := rt.Git(t.Context(), "run-a"); err != nil {
		t.Errorf("git of a VM whose capture ended: %v", err)
	}
}

// The saved memory of a VM whose lock is held is measured no longer than
// its caller's context, as the most the VM may load.
func TestSavedMemoryGivesUpWaitingForAHeldLock(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	unlock := h.engine.lock("run-a")
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	measured := make(chan error, 1)
	go func() {
		_, err := h.engine.savedMemory(ctx, "run-a")
		measured <- err
	}()
	select {
	case err := <-measured:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("saved memory behind a held lock = %v, want its context's deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the saved memory still waits for the lock after its context ended")
	}
}

// A restore resumes its guest no longer than its caller's context: a
// resume that hangs leaves the guest paused, and the saved state kept.
func TestARestoreStopsResumingWithItsContext(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	defer close(hold)
	h.units.mu.Lock()
	h.units.resumeHold = hold
	h.units.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	restored := make(chan error, 1)
	go func() { restored <- h.engine.restore(ctx, "run-a") }()
	select {
	case err := <-restored:
		if err == nil {
			t.Fatal("a restore whose resume hung went ahead")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the restore still resumes its guest after its context ended")
	}
	if rec, err := h.engine.load("run-a"); err != nil || !rec.Saved {
		t.Errorf("after the resume gave up the VM is saved = %v, %v; want its saved state kept", rec != nil && rec.Saved, err)
	}
}

// A stop whose guest never confirms its end powers the VM off no longer
// than the stop's context, its unit's stop included.
func TestAStopPowersOffWithinItsContext(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	h.guest("run-a").unresponsive = true
	h.units.mu.Lock()
	h.units.stopHangs = true
	h.units.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- h.engine.stop(ctx, "run-a", 0) }()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stop past its context = %v, want its deadline", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stop still powers the VM off after its context ended")
	}
}

func TestStateCaptureRequiresStoppedGuest(t *testing.T) {
	h := newHarness(t)
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{{HostPath: t.TempDir(), Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted("run-a", spec)
	rt := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-a")
	visited := false
	visit := func(disk *os.File, wake uint64, clean bool) error {
		visited = true
		if disk.Name() != filepath.Join(spec.Mounts[0].HostPath, stateDiskFile) || wake != 1 {
			t.Fatalf("unexpected captured disk %s at wake %d", disk.Name(), wake)
		}
		return nil
	}
	if err := rt.WithStoppedState(t.Context(), id, visit); err == nil || visited {
		t.Fatal("read a running guest's disk")
	}
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := rt.WithStoppedState(t.Context(), id, visit); err != nil || !visited {
		t.Fatalf("saved state: visited %v, err %v", visited, err)
	}
}

func TestStoppedVisitWithoutStateDisk(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	rt := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-a")
	var visits []uint64
	visit := func(disk *os.File, wake uint64, _ bool) error {
		if disk != nil {
			t.Fatalf("visited a state disk %s", disk.Name())
		}
		visits = append(visits, wake)
		return nil
	}
	if err := rt.WithStoppedState(t.Context(), id, visit); err != nil || len(visits) != 0 {
		t.Fatalf("running guest: visits %v, err %v", visits, err)
	}
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := rt.WithStoppedState(t.Context(), id, visit); err != nil || len(visits) != 1 || visits[0] != 1 {
		t.Fatalf("saved guest: visits %v, err %v", visits, err)
	}
}

// Work staged while a session is frozen is of the wake its save keeps; the
// restore and the thaw after it take new ones.
func TestFrozenWakeSurvivesTheSaveOnly(t *testing.T) {
	h := newHarness(t)
	h.createWithCheckoutDisk("run-b")
	rt := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-b")
	if _, err := rt.FrozenWake(t.Context(), id); err == nil {
		t.Fatal("read the wake of a session that runs")
	}
	if err := h.engine.pause(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	wake, err := rt.FrozenWake(t.Context(), id)
	if err != nil || wake == 0 {
		t.Fatalf("frozen wake %d, %v", wake, err)
	}
	if err = h.engine.save(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	var stopped uint64
	if err = rt.WithStoppedState(t.Context(), id, func(_ *os.File, at uint64, _ bool) error {
		stopped = at
		return nil
	}); err != nil || stopped != wake {
		t.Fatalf("stopped at wake %d, staged at %d: %v", stopped, wake, err)
	}
	if err = h.engine.restore(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.resume(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if h.guest("run-b").isSessionFrozen() {
		t.Fatal("the session stayed frozen after its wake")
	}
	rec, err := h.engine.load("run-b")
	if err != nil || rec.WakeCount <= wake {
		t.Fatalf("wake after the restore %d, staged %d: %v", rec.WakeCount, wake, err)
	}
}

func TestLiveStateCloneLeavesNoFile(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{{HostPath: dir, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted("run-a", spec)
	rt := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-a")
	if _, _, err := rt.CloneRunningState(t.Context(), id, "another session"); err == nil {
		t.Fatal("cloned the wrong state disk")
	}
	path := filepath.Join(dir, stateDiskFile)
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	clone, wake, err := rt.CloneRunningState(t.Context(), id, path)
	if err == nil {
		defer func() { _ = clone.Close() }()
		if err = os.WriteFile(path, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		var data [3]byte
		if _, err = clone.ReadAt(data[:], 0); err != nil || string(data[:]) != "old" || wake != 1 {
			t.Fatalf("captured %q at wake %d: %v", data, wake, err)
		}
	} else if !errors.Is(err, unix.EOPNOTSUPP) && !errors.Is(err, unix.ENOTTY) {
		t.Fatal(err)
	}
	left, err := filepath.Glob(filepath.Join(dir, ".point-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary disks %v: %v", left, err)
	}
}

func TestRemovalWaitsForTheStoppedDiskReceipt(t *testing.T) {
	h := newHarness(t)
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{{HostPath: t.TempDir(), Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted("run-a", spec)
	// Simulate a VM started before wake counts were recorded.
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.WakeCount = 0
	rec.CacheSynced = true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{vms: h.engine}
	id := runtime.ID(idPrefix + "run-a")
	failure := errors.New("store unavailable")
	visits := 0
	visit := func(disk *os.File, wake uint64, clean bool) error {
		visits++
		up, err := h.engine.running(t.Context(), "run-a")
		if err != nil || up || wake != 1 || disk.Name() != filepath.Join(spec.Mounts[0].HostPath, stateDiskFile) {
			t.Fatalf("capture before removal: up %v, wake %d, disk %s, err %v", up, wake, disk.Name(), err)
		}
		if clean {
			t.Fatal("a retry reported a forced stop as clean")
		}
		if visits == 1 {
			return failure
		}
		return nil
	}
	if err := rt.DestroyWithState(t.Context(), id, visit); !errors.Is(err, failure) {
		t.Fatalf("first removal: %v", err)
	}
	if _, err := h.engine.load("run-a"); err != nil {
		t.Fatalf("lost record after failed capture: %v", err)
	}
	for range 2 {
		if err := rt.DestroyWithState(t.Context(), id, visit); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) || visits != 2 {
		t.Fatalf("record after removal: %v, visits %d", err, visits)
	}
}

func TestStopWithUnresponsiveMonitor(t *testing.T) {
	h := newHarness(t)
	const key = "run-a"
	h.createStarted(key, sessionSpec(key))
	vmm := h.units.vmm(key)
	hold := make(chan struct{})
	defer close(hold)
	vmm.mu.Lock()
	vmm.infoHold = hold
	vmm.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 2*helperCallTimeout)
	defer cancel()
	if err := h.engine.stop(ctx, key, 0); err != nil || ctx.Err() != nil {
		t.Fatalf("stop with a hung monitor = %v, context = %v", err, ctx.Err())
	}
}
