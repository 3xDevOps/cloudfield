package vm

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// woken creates a VM, saves it and wakes it: its fake Cloud Hypervisor maps
// the memory file of the saved state, as a real one does after a wake.
func (h *harness) woken(key string) {
	h.t.Helper()
	h.createStarted(key, sessionSpec(key))
	if err := h.engine.save(h.t.Context(), key); err != nil {
		h.t.Fatal(err)
	}
	if err := h.engine.restore(h.t.Context(), key); err != nil {
		h.t.Fatal(err)
	}
}

// memory reads the memory file of the snapshot directory of key.
func (h *harness) memory(key string) []byte {
	h.t.Helper()
	data, err := os.ReadFile(h.engine.path(key, filepath.Join(snapshotDir, memoryFile)))
	if err != nil {
		h.t.Fatal(err)
	}
	return data
}

func (h *harness) gone(key string, names ...string) {
	h.t.Helper()
	for _, name := range names {
		if _, err := os.Stat(h.engine.path(key, name)); !errors.Is(err, fs.ErrNotExist) {
			h.t.Errorf("%s of VM %s is still there: %v", name, key, err)
		}
	}
}

// logged runs do and returns what it logged.
func logged(do func()) string {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	do()
	return logs.String()
}

// saving starts a save of key and returns once its snapshot has begun and
// holds. The func it returns lets the snapshot finish and returns what the
// save logged and its error.
func (h *harness) saving(key string) func() (string, error) {
	h.t.Helper()
	vmm := h.units.vmm(key)
	vmm.mu.Lock()
	vmm.snapshotHold = make(chan struct{})
	vmm.mu.Unlock()
	var logs string
	done := make(chan error, 1)
	go func() {
		var err error
		logs = logged(func() { err = h.engine.save(context.WithoutCancel(h.t.Context()), key) })
		done <- err
	}()
	<-vmm.snapshotHold
	return func() (string, error) {
		vmm.snapshotHold <- struct{}{}
		err := <-done
		return logs, err
	}
}

// freeFrames lists frames 2 and 3 of the fake guest's 16 as free.
var freeFrames = guest.FreeFrames{Bits: []byte{0b1100, 0}}

func punchedFake() []byte {
	want := bytes.Repeat([]byte{0xa5}, fakeRAM)
	clear(want[2*frameSize : 4*frameSize])
	return want
}

// A save of a woken VM punches the frames the guest lists as free out of
// the file the guest is mapped from, writes the new state beside it and
// swaps the two, so the snapshot directory is a whole saved state at every
// moment.
func TestSaveOfAWokenVMPunchesItsFreeFramesAndSwapsTheNewStateIn(t *testing.T) {
	h := newHarness(t)
	h.woken("run-a")
	h.guest("run-a").free = freeFrames
	finish := h.saving("run-a")
	if got := h.memory("run-a"); !bytes.Equal(got, punchedFake()) {
		t.Errorf("during the snapshot the mapped memory file is not the old one with frames 2 and 3 punched out")
	}
	if rec, _ := h.engine.load("run-a"); rec.Saved {
		t.Error("the record says saved before the new state is in place")
	}
	if _, err := os.Stat(h.engine.path("run-a", nextSnapshotDir)); err != nil {
		t.Errorf("the snapshot is not written beside the old state: %v", err)
	}
	logs, err := finish()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs, "nothing punched") {
		t.Errorf("the save logged %q", logs)
	}
	if asked := h.guest("run-a").asked; asked != len(freeFrames.Bits) {
		t.Errorf("the save allowed for a list of %d bytes, and the guest's frames take %d", asked, len(freeFrames.Bits))
	}
	if got := h.memory("run-a"); !bytes.Equal(got, bytes.Repeat([]byte{0xa5}, fakeRAM)) {
		t.Error("after the save the snapshot directory does not hold the new memory file")
	}
	h.gone("run-a", nextSnapshotDir)
	if rec, _ := h.engine.load("run-a"); !rec.Saved {
		t.Error("the record does not say saved")
	}
}

// Nothing is punched unless the list is exactly as long as the guest's
// memory needs, the guest's helper sent one, and the file the server holds
// is the one the guest is mapped from. The save goes on, and says so.
func TestSaveWithoutAUsableListOfFreeFramesPunchesNothingAndSaves(t *testing.T) {
	for name, free := range map[string]guest.FreeFrames{
		"an older helper": {},
		"a short list":    {Bits: []byte{0xff}},
		"a long list":     {Bits: []byte{0xff, 0xff, 0xff}},
		"a list error":    {Bits: freeFrames.Bits, Error: "open /proc/kpageflags: permission denied"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.woken("run-a")
			h.guest("run-a").free = free
			finish := h.saving("run-a")
			if got := h.memory("run-a"); !bytes.Equal(got, bytes.Repeat([]byte{0xa5}, fakeRAM)) {
				t.Error("the mapped memory file was punched")
			}
			logs, err := finish()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(logs, "nothing punched") {
				t.Errorf("the save logged %q, want the warning that nothing was punched", logs)
			}
		})
	}

	// A VM that never slept maps no file: no list to ask for, nothing to
	// punch, nothing to say.
	h := newHarness(t)
	h.createStarted("run-b", sessionSpec("run-b"))
	h.guest("run-b").free = freeFrames
	var err error
	if logs := logged(func() { err = h.engine.save(t.Context(), "run-b") }); err != nil || strings.Contains(logs, "nothing punched") {
		t.Errorf("the first save of a VM = %v, logged %q", err, logs)
	}
	if asked := h.guest("run-b").asked; asked != 0 {
		t.Errorf("the first save of a VM asked for a list of %d bytes of free frames", asked)
	}
}

// A server that died after the swap and before the record left the new
// state in the snapshot directory and the mapped file beside it. The next
// save finds another file than the one mapped, skips the punch once and
// succeeds.
func TestSaveAfterASwapWithoutItsRecordSkipsThePunchOnce(t *testing.T) {
	h := newHarness(t)
	h.woken("run-s")
	dir, next := h.engine.path("run-s", snapshotDir), h.engine.path("run-s", nextSnapshotDir)
	if err := errors.Join(os.Rename(dir, next), os.CopyFS(dir, os.DirFS(next))); err != nil {
		t.Fatal(err)
	}
	h.guest("run-s").free = freeFrames
	finish := h.saving("run-s")
	if got := h.memory("run-s"); !bytes.Equal(got, bytes.Repeat([]byte{0xa5}, fakeRAM)) {
		t.Error("a memory file the guest is not mapped from was punched")
	}
	logs, err := finish()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs, "nothing punched") {
		t.Errorf("the save logged %q, want the warning that nothing was punched", logs)
	}
	h.gone("run-s", nextSnapshotDir)

	// The wake after it maps the new file, and the next save punches again.
	if err = h.engine.restore(t.Context(), "run-s"); err != nil {
		t.Fatal(err)
	}
	h.guest("run-s").free = freeFrames
	if logs = logged(func() { err = h.engine.save(t.Context(), "run-s") }); err != nil || strings.Contains(logs, "nothing punched") {
		t.Errorf("the save after the next wake = %v, logged %q", err, logs)
	}
}

// What a save or a wake of an older release left beside the saved state is
// removed by the next save and the next wake, and never restored.
func TestSaveAndWakeRemoveTheLeftoversBesideTheSavedState(t *testing.T) {
	h := newHarness(t)
	leave := func(key string) {
		t.Helper()
		for _, name := range []string{nextSnapshotDir, usedSnapshotDir} {
			if err := errors.Join(os.Mkdir(h.engine.path(key, name), 0o700), os.WriteFile(h.engine.path(key, name+"/"+memoryFile), []byte("half"), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A snapshot half written when the server died, with the old record.
	h.createStarted("run-a", sessionSpec("run-a"))
	leave("run-a")
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	h.gone("run-a", nextSnapshotDir, usedSnapshotDir)
	// The record written, and the state the save replaced left behind.
	leave("run-a")
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	h.gone("run-a", nextSnapshotDir, usedSnapshotDir)
	if got := h.memory("run-a"); !bytes.Equal(got, bytes.Repeat([]byte{0xa5}, fakeRAM)) {
		t.Error("the wake did not keep the saved memory file")
	}
}

// A save that fails, with the monitor alive or killed mid-snapshot, leaves
// the old state where the guest is mapped from it and nothing beside it,
// and so does everything else that resumes a guest.
func TestAFailedSaveAndAResumeKeepTheMemoryFileOfAWokenVM(t *testing.T) {
	h := newHarness(t)
	h.woken("run-a")
	whole := func(when string) {
		t.Helper()
		if got := h.memory("run-a"); !bytes.Equal(got, bytes.Repeat([]byte{0xa5}, fakeRAM)) {
			t.Errorf("%s the memory file the guest is mapped from is not whole", when)
		}
		h.gone("run-a", nextSnapshotDir)
		if rec, _ := h.engine.load("run-a"); rec.Saved {
			t.Errorf("%s the record says saved", when)
		}
	}
	h.units.vmm("run-a").snapshotFails = true
	if err := h.engine.save(t.Context(), "run-a"); err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("a save whose snapshot fails = %v", err)
	}
	whole("after a failed save")
	if h.engine.halted(t.Context(), "run-a") {
		t.Error("a failed save left the guest paused")
	}

	if err := h.engine.pause(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.resume(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	whole("after a resume")
	if err := h.engine.pause(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := (&Runtime{vms: h.engine}).BootForCapture(t.Context(), runtime.ID(idPrefix+"run-a")); err != nil {
		t.Fatal(err)
	}
	whole("after a boot for capture")

	h.units.vmm("run-a").snapshotFails = false
	finish := h.saving("run-a")
	if err := h.units.Stop(t.Context(), unitName("run-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := finish(); err == nil {
		t.Fatal("a save whose monitor was killed mid-snapshot succeeded")
	}
	whole("after a monitor killed mid-snapshot")
}

// The memory file of a woken VM whose monitor died is no saved state and
// maps nothing: a stop and a start remove it, whatever the record says.
func TestStopAndStartRemoveTheMemoryFileOfAWokenVMWhoseMonitorDied(t *testing.T) {
	h := newHarness(t)
	for _, key := range []string{"run-a", "run-b"} {
		h.woken(key)
		if err := h.units.Stop(t.Context(), unitName(key)); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(h.engine.path(key, nextSnapshotDir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	h.gone("run-a", snapshotDir, nextSnapshotDir)
	if err := h.engine.start(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	h.gone("run-b", snapshotDir, nextSnapshotDir)

	// A stop of a running woken VM removes it once the VM is down.
	h.woken("run-c")
	if err := h.engine.stop(t.Context(), "run-c", 0); err != nil {
		t.Fatal(err)
	}
	h.gone("run-c", snapshotDir)
}

// A wake whose guest memory is not a private mapping of the saved memory
// file, as when Cloud Hypervisor fell back to copying it, fails and leaves
// the saved state for the next wake.
func TestWakeRefusesAGuestWhoseMemoryIsNotMappedFromTheSavedFile(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	h.units.restoreCopies = true
	err := h.engine.restore(t.Context(), "run-a")
	if err == nil || !strings.Contains(err.Error(), "its memory is not mapped from the saved memory file") {
		t.Fatalf("a wake that copied the memory = %v", err)
	}
	if rec, _ := h.engine.load("run-a"); !rec.Saved || h.units.vmm("run-a") != nil {
		t.Errorf("after it: saved=%v, running=%v; want the saved state kept and the VM stopped", rec.Saved, h.units.vmm("run-a") != nil)
	}
	h.units.restoreCopies = false
	if err = h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatalf("the next wake = %v", err)
	}
	if h.guest("run-a").clock.IsZero() {
		t.Error("the woken guest's clock was not set")
	}
}

// A save that is committed stays a save when the state it replaced cannot
// be removed: the VM is saved and wakes, and the wake removes what stayed.
func TestACommittedSaveSucceedsWhenTheReplacedStateStays(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes files from a directory it may not write")
	}
	h := newHarness(t)
	h.woken("run-a")
	dir, next := h.engine.path("run-a", snapshotDir), h.engine.path("run-a", nextSnapshotDir)
	finish := h.saving("run-a")
	// The old state, which the swap moves aside: its files cannot be removed.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	logs, err := finish()
	if err != nil || !strings.Contains(logs, "the state a save replaced stays on disk") {
		t.Fatalf("the save = %v, logged %q; want a saved VM and a warning", err, logs)
	}
	if rec, _ := h.engine.load("run-a"); !rec.Saved {
		t.Error("the record does not say saved")
	}
	if err = os.Chmod(next, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	h.gone("run-a", nextSnapshotDir)
}
