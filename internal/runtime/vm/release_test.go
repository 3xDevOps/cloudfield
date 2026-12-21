package vm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// stoppedWithState makes key's VM with a state disk in a directory of its
// own, starts it and stops it, and returns that directory.
func (h *harness) stoppedWithState(key string) string {
	h.t.Helper()
	spec := sessionSpec(key)
	state := h.t.TempDir()
	spec.Mounts = []runtime.Mount{{HostPath: state, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted(key, spec)
	if err := h.engine.stop(h.t.Context(), key, 0); err != nil {
		h.t.Fatal(err)
	}
	return state
}

func TestReleaseRemovesAStoppedVMOnlyOnceDecideLetsIt(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	asked, ended := 0, 0
	var seen Held
	let := func(held Held) error {
		asked++
		seen = held
		return nil
	}
	gone := func() error {
		ended++
		if _, err := os.Stat(h.engine.dir("run-a")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("gone was asked with the VM's directory still there: %v", err)
		}
		return nil
	}

	if err := host.Release(t.Context(), "run-a", let, gone); err == nil || errors.Is(err, ErrReleaseBegun) {
		t.Fatalf("a release of no VM = %v", err)
	}
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := host.Release(t.Context(), "run-a", let, gone); err == nil || errors.Is(err, ErrReleaseBegun) {
		t.Fatalf("a release of a running VM = %v", err)
	}
	if err := h.engine.destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if asked != 0 || ended != 0 {
		t.Fatalf("decide was asked %d times and gone %d", asked, ended)
	}

	state := h.stoppedWithState("run-a")
	// A record written before wake counts were stored holds none.
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.WakeCount = 0
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	kept := errors.New("not covered")
	err = host.Release(t.Context(), "run-a", func(held Held) error {
		if !held.Booted || !held.Stopped || held.Wake != 0 {
			t.Errorf("a record that stores no wake count was read as %+v", held)
		}
		return kept
	}, gone)
	if !errors.Is(err, kept) || errors.Is(err, ErrReleaseBegun) || ended != 0 {
		t.Fatalf("a release decide refused = %v, gone asked %d times", err, ended)
	}
	if _, err = os.Stat(h.engine.path("run-a", releaseFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused release began a removal: %v", err)
	}
	if rec, err = h.engine.load("run-a"); err != nil {
		t.Fatalf("a refused release lost the record: %v", err)
	}
	rec.WakeCount = 3
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}

	if err = host.Release(t.Context(), "run-a", let, gone); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(state, stateDiskFile)
	if asked != 1 || ended != 1 || len(seen.Instance) != 32 || !seen.Booted || !seen.Stopped || seen.Wake != 3 || seen.State == nil || seen.State.Name() != disk || len(seen.Checkouts) != 0 {
		t.Fatalf("decide was asked %d times, gone %d, and decide saw %+v", asked, ended, seen)
	}
	if _, err = h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the record after the release: %v", err)
	}
	// The state disk is not the VM's own: whoever bound it removes it.
	if _, err = os.Stat(disk); err != nil {
		t.Fatalf("the release removed a disk outside the VM's directory: %v", err)
	}
	if err = host.FinishRelease(t.Context(), "run-a", seen.Instance, gone); err != nil || ended != 2 {
		t.Fatalf("a finish with nothing left = %v, gone asked %d times", err, ended)
	}
}

func TestAReleaseCutShortIsFinishedByItsInstanceAlone(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.stoppedWithState("run-a")
	h.stoppedWithState("run-b")
	asked, ended := 0, 0
	var instance string
	let := func(held Held) error {
		asked++
		instance = held.Instance
		return nil
	}
	gone := func() error {
		ended++
		return nil
	}
	cut := errors.New("the machine stopped")
	removeAll = func(string) error { return cut }
	t.Cleanup(func() { removeAll = os.RemoveAll })

	if err := host.Release(t.Context(), "run-a", let, gone); !errors.Is(err, ErrReleaseBegun) || !errors.Is(err, cut) || ended != 0 {
		t.Fatalf("a release cut short = %v, gone asked %d times", err, ended)
	}
	// What is left never starts: its record went first.
	if _, err := os.Stat(h.engine.recordPath("run-a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a release cut short left the record: %v", err)
	}
	began, err := os.ReadFile(h.engine.path("run-a", releaseFile))
	if err != nil || string(began) != instance {
		t.Fatalf("the removal that began is recorded as %q, %v, not %q", began, err, instance)
	}
	removeAll = os.RemoveAll
	if err = host.Release(t.Context(), "run-a", let, gone); !errors.Is(err, ErrReleaseBegun) || asked != 1 {
		t.Fatalf("a release over a removal that has begun = %v, decide asked %d times", err, asked)
	}
	for _, other := range []string{"", instance + "0"} {
		if err = host.FinishRelease(t.Context(), "run-a", other, gone); err == nil || ended != 0 {
			t.Fatalf("a finish as %q = %v, gone asked %d times", other, err, ended)
		}
	}
	// Another VM, whole, is not what this removal began on.
	if err = host.FinishRelease(t.Context(), "run-b", instance, gone); err == nil || ended != 0 {
		t.Fatalf("a finish on a VM whose removal never began = %v, gone asked %d times", err, ended)
	}
	if _, err = h.engine.load("run-b"); err != nil {
		t.Fatal(err)
	}
	if err = host.FinishRelease(t.Context(), "run-a", instance, gone); err != nil || ended != 1 {
		t.Fatalf("the finish = %v, gone asked %d times", err, ended)
	}
	if _, err = os.Stat(h.engine.dir("run-a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the VM's directory after the finish: %v", err)
	}

	// An error from gone is the removal's, and the same finish ends it.
	lost := errors.New("the record cannot be written")
	err = host.Release(t.Context(), "run-b", let, func() error { return lost })
	if !errors.Is(err, ErrReleaseBegun) || !errors.Is(err, lost) {
		t.Fatalf("a release whose gone failed = %v", err)
	}
	if err = host.FinishRelease(t.Context(), "run-b", instance, gone); err != nil || ended != 2 {
		t.Fatalf("the finish after gone failed = %v, gone asked %d times", err, ended)
	}
}
