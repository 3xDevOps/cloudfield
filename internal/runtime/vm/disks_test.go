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

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A session takes no more of the host through /tmp and nested Docker than
// its data disk holds. Its swap file is added to the disk, so a larger
// memory limit leaves the session the same room, and root keeps a share of
// the disk. The session's database disk stays the session's whole.
func TestANewVMsDataDiskHoldsTheSessionsRoomAndItsSwap(t *testing.T) {
	h := newHarness(t)
	state := t.TempDir()
	small, large := sessionSpec("run-a"), sessionSpec("run-b")
	small.Mounts = []runtime.Mount{{HostPath: state, Subpath: "0", ContainerPath: "/root/.codex/vm-sqlite", Kind: runtime.MountState}}
	large.MemoryLimitBytes = 64 << 30
	for _, vm := range []struct {
		spec runtime.Spec
		opts options
	}{{small, options{}}, {large, options{}}, {sessionSpec("run-c"), options{NoSwap: true}}} {
		if _, err := h.engine.create(t.Context(), vm.spec.CreationKey, vm.spec, vm.opts); err != nil {
			t.Fatal(err)
		}
	}
	want := []fakeDataDisk{
		{h.engine.path("run-a", dataDisk), 32<<30 + 512<<20, 5},
		{filepath.Join(state, stateDiskFile), 1 << 30, 0},
		{h.engine.path("run-b", dataDisk), 32<<30 + 16<<30, 5},
		{h.engine.path("run-c", dataDisk), 32 << 30, 5},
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
	if a, b := use[runtime.ID(idPrefix+"run-a")], use[runtime.ID(idPrefix+"run-b")]; a < 2<<20 || b >= 1<<20 || len(use) != 2 {
		t.Errorf("disk use = %v; want 2 MiB for run-a's root and data disks and nothing for run-b", use)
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
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	restored := make(chan error, 1)
	go func() { restored <- h.engine.restore(ctx, "run-a") }()
	select {
	case err := <-restored:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("restore past its context = %v, want its deadline", err)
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
