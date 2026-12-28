package vm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// testMark is the mark of every removal these tests make.
const testMark = "0123456789abcdef0123456789abcdef"

// stoppedWithState makes key's VM with a state disk in a directory of its
// own, starts it and stops it, and returns that directory. The VM is named
// as a create on disks of its own names one.
func (h *harness) stoppedWithState(key string) string {
	h.t.Helper()
	spec := sessionSpec(key)
	state := h.t.TempDir()
	spec.Mounts = []runtime.Mount{{HostPath: state, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted(key, spec)
	if err := h.engine.stop(h.t.Context(), key, 0); err != nil {
		h.t.Fatal(err)
	}
	rec, err := h.engine.load(key)
	if err == nil {
		rec.Instance, err = newInstance()
	}
	if err == nil {
		err = h.engine.store(rec)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return state
}

func TestReleaseRemovesAStoppedVMOnlyOnceDecideLetsIt(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	asked, ended, marks := 0, 0, 0
	marked := func() error {
		marks++
		return nil
	}
	var seen Held
	let := func(held Held) (string, error) {
		asked++
		seen = held
		return testMark, nil
	}
	gone := func() error {
		ended++
		if _, err := os.Stat(h.engine.dir("run-a")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("gone was asked with the VM's directory still there: %v", err)
		}
		return nil
	}

	if err := host.Release(t.Context(), "run-a", let, marked, gone); err == nil || errors.Is(err, ErrReleaseBegun) {
		t.Fatalf("a release of no VM = %v", err)
	}
	h.createStarted("run-a", sessionSpec("run-a"))
	running, err := h.engine.load("run-a")
	if err == nil {
		running.Instance, err = newInstance()
	}
	if err == nil {
		err = h.engine.store(running)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = host.Release(t.Context(), "run-a", let, marked, gone); err == nil || errors.Is(err, ErrReleaseBegun) {
		t.Fatalf("a release of a running VM = %v", err)
	}
	if err = h.engine.destroy(t.Context(), "run-a"); err != nil {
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
	made := rec.Instance
	rec.WakeCount, rec.Instance = 0, ""
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = host.Release(t.Context(), "run-a", let, marked, gone); err == nil || errors.Is(err, ErrReleaseBegun) || asked != 0 {
		t.Fatalf("a release of a VM that was not made on disks of its own = %v, decide asked %d times", err, asked)
	}
	rec.Instance = made
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	kept := errors.New("not covered")
	var instances []string
	refuse := func(held Held) (string, error) {
		if !held.Booted || !held.Stopped || held.Wake != 0 {
			t.Errorf("a record that stores no wake count was read as %+v", held)
		}
		instances = append(instances, held.Instance)
		return testMark, kept
	}
	disk := filepath.Join(state, stateDiskFile)
	// The same VM is the same instance until a disk it has is another file.
	for _, step := range []func() error{
		func() error { return nil },
		func() error { return os.Rename(disk, disk+".was") },
		func() error { return os.WriteFile(disk, nil, 0o600) },
		func() error { return os.Rename(disk+".was", disk) },
	} {
		if err = step(); err != nil {
			t.Fatal(err)
		}
		err = host.Release(t.Context(), "run-a", refuse, marked, gone)
		if err == nil || errors.Is(err, ErrReleaseBegun) || ended != 0 {
			t.Fatalf("a release that is refused = %v, gone asked %d times", err, ended)
		}
	}
	// The second step left no disk to read, so decide was not asked.
	if len(instances) != 3 || len(instances[0]) != 64 || instances[1] == instances[0] || instances[2] != instances[0] {
		t.Fatalf("the instances decide saw: %q", instances)
	}
	if err = host.Release(t.Context(), "run-a", func(Held) (string, error) { return "not a mark", nil }, marked, gone); err == nil || errors.Is(err, ErrReleaseBegun) {
		t.Fatalf("a release with no mark = %v", err)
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

	if err = host.Release(t.Context(), "run-a", let, marked, gone); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || ended != 1 || marks != 1 || seen.Instance != instances[0] || !seen.Booted || !seen.Stopped || seen.Wake != 3 || seen.State == nil || seen.State.Name() != disk || len(seen.Checkouts) != 0 {
		t.Fatalf("decide was asked %d times, gone %d, and decide saw %+v", asked, ended, seen)
	}
	if _, err = h.engine.load("run-a"); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the record after the release: %v", err)
	}
	// The state disk is not the VM's own: whoever bound it removes it.
	if _, err = os.Stat(disk); err != nil {
		t.Fatalf("the release removed a disk outside the VM's directory: %v", err)
	}
	if err = host.FinishRelease(t.Context(), "run-a", testMark, marked, gone); err != nil || ended != 2 {
		t.Fatalf("a finish with nothing left = %v, gone asked %d times", err, ended)
	}
}

func TestAReleaseCutShortIsFinishedByItsMarkAlone(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.stoppedWithState("run-a")
	h.stoppedWithState("run-b")
	asked, ended := 0, 0
	marked := func() error { return nil }
	let := func(Held) (string, error) {
		asked++
		return testMark, nil
	}
	gone := func() error {
		ended++
		return nil
	}
	cut := errors.New("the machine stopped")
	removeAll = func(string) error { return cut }
	t.Cleanup(func() { removeAll = os.RemoveAll })

	if err := host.Release(t.Context(), "run-a", let, marked, gone); !errors.Is(err, ErrReleaseBegun) || !errors.Is(err, cut) || ended != 0 {
		t.Fatalf("a release cut short = %v, gone asked %d times", err, ended)
	}
	// What is left never starts: its record went first.
	if _, err := os.Stat(h.engine.recordPath("run-a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a release cut short left the record: %v", err)
	}
	removeAll = os.RemoveAll
	err := host.Release(t.Context(), "run-a", let, marked, gone)
	if !errors.Is(err, ErrReleaseBegun) || asked != 1 {
		t.Fatalf("a release over a removal that has begun = %v, decide asked %d times", err, asked)
	}
	for _, other := range []string{"", testMark + "0"} {
		if err = host.FinishRelease(t.Context(), "run-a", other, marked, gone); err == nil || ended != 0 {
			t.Fatalf("a finish as %q = %v, gone asked %d times", other, err, ended)
		}
	}
	// Another VM, whole, is not what this removal began on.
	if err = host.FinishRelease(t.Context(), "run-b", testMark, marked, gone); err == nil || ended != 0 {
		t.Fatalf("a finish on a VM whose removal never began = %v, gone asked %d times", err, ended)
	}
	if _, err = h.engine.load("run-b"); err != nil {
		t.Fatal(err)
	}
	if err = host.FinishRelease(t.Context(), "run-a", testMark, marked, gone); err != nil || ended != 1 {
		t.Fatalf("the finish = %v, gone asked %d times", err, ended)
	}
	if _, err = os.Stat(h.engine.dir("run-a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the VM's directory after the finish: %v", err)
	}

	// An error from gone is the removal's, and the same finish ends it.
	lost := errors.New("the record cannot be written")
	err = host.Release(t.Context(), "run-b", let, marked, func() error { return lost })
	if !errors.Is(err, ErrReleaseBegun) || !errors.Is(err, lost) {
		t.Fatalf("a release whose gone failed = %v", err)
	}
	if err = host.FinishRelease(t.Context(), "run-b", testMark, marked, gone); err != nil || ended != 2 {
		t.Fatalf("the finish after gone failed = %v, gone asked %d times", err, ended)
	}
}

func TestAReleaseCutInsideTheDirectoryIsFinishedOnceByItsMark(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.stoppedWithState("run-a")
	asked, ended := 0, 0
	marked := func() error { return nil }
	let := func(Held) (string, error) {
		asked++
		return testMark, nil
	}
	gone := func() error {
		ended++
		return nil
	}
	// The machine stops with the mark's file unlinked and the directory it
	// was in still there.
	cut := errors.New("the machine stopped")
	removeAll = func(dir string) error {
		if err := os.Remove(filepath.Join(dir, releaseFile)); err != nil {
			return err
		}
		return cut
	}
	t.Cleanup(func() { removeAll = os.RemoveAll })
	if err := host.Release(t.Context(), "run-a", let, marked, gone); !errors.Is(err, ErrReleaseBegun) || !errors.Is(err, cut) || ended != 0 {
		t.Fatalf("a release cut inside the directory = %v, gone asked %d times", err, ended)
	}
	removeAll = os.RemoveAll
	h.engine = h.newEngine(filepath.Dir(h.engine.root))
	host = &Host{e: h.engine}

	err := host.Release(t.Context(), "run-a", let, marked, gone)
	if !errors.Is(err, ErrReleaseBegun) || asked != 1 {
		t.Fatalf("a release over a removal cut inside the directory = %v, decide asked %d times", err, asked)
	}
	if err = host.FinishRelease(t.Context(), "run-a", testMark+"0", marked, gone); err == nil || ended != 0 {
		t.Fatalf("a finish under another mark = %v, gone asked %d times", err, ended)
	}
	// A VM made since under the same key is not what the removal began on.
	h.createStarted("run-a", sessionSpec("run-a"))
	if err = host.FinishRelease(t.Context(), "run-a", testMark, marked, gone); err != nil || ended != 1 {
		t.Fatalf("the finish = %v, gone asked %d times", err, ended)
	}
	if _, err = h.engine.load("run-a"); err != nil || h.units.vmm("run-a") == nil {
		t.Fatalf("the finish touched the VM made since: %v", err)
	}
	if err = host.FinishRelease(t.Context(), "run-a", testMark, marked, gone); err == nil || ended != 1 {
		t.Fatalf("a second finish = %v, gone asked %d times", err, ended)
	}
	entries, err := os.ReadDir(h.engine.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "run-a" && strings.Contains(entry.Name(), "run-a") {
			t.Fatalf("the finish left %s", entry.Name())
		}
	}
}

func TestAVMWhoseRemovalHasBegunNeverRunsAgain(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.stoppedWithState("run-a")
	marks, ended := 0, 0
	gone := func() error {
		ended++
		return nil
	}
	let := func(Held) (string, error) { return testMark, nil }
	// The machine stops with the mark in the VM's directory and all else
	// of the VM still there.
	stopped := errors.New("the machine stopped")
	err := host.Release(t.Context(), "run-a", let, func() error { return stopped }, gone)
	if !errors.Is(err, ErrReleaseBegun) || !errors.Is(err, stopped) || ended != 0 {
		t.Fatalf("a release cut at its mark = %v, gone asked %d times", err, ended)
	}
	if _, err = h.engine.load("run-a"); err != nil {
		t.Fatalf("the record of a VM that was only marked: %v", err)
	}
	if err = h.engine.start(t.Context(), "run-a"); err == nil {
		t.Fatal("a VM whose removal has begun was started")
	}
	if up, upErr := h.engine.running(t.Context(), "run-a"); upErr != nil || up {
		t.Fatalf("a VM whose removal has begun is running: %v, %v", up, upErr)
	}
	err = host.FinishRelease(t.Context(), "run-a", testMark, func() error {
		marks++
		return nil
	}, gone)
	if err != nil || marks != 1 || ended != 1 {
		t.Fatalf("the finish of a marked VM = %v, marked asked %d times, gone %d", err, marks, ended)
	}
	if _, err = os.Stat(h.engine.dir("run-a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the VM's directory after the finish: %v", err)
	}
}
