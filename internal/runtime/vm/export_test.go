package vm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// onOwnDisks names key's VM as a create on disks of its own names one.
func (h *harness) onOwnDisks(key string) {
	h.t.Helper()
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
}

// locked reports whether key's lock is held now.
func (h *harness) locked(key string) bool {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 20*time.Millisecond)
	defer cancel()
	unlock, err := h.engine.lockCtx(ctx, key)
	if err != nil {
		return true
	}
	unlock()
	return false
}

func TestExportStoppedReadsAStoppedVMUnderItsLockAndChangesNothing(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	asked := 0
	never := func(Exported) error {
		asked++
		return nil
	}

	if err := host.ExportStopped(t.Context(), "run-a", never); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("an export of no VM = %v", err)
	}
	h.createStarted("run-a", sessionSpec("run-a"))
	h.onOwnDisks("run-a")
	if err := host.ExportStopped(t.Context(), "run-a", never); err == nil {
		t.Fatal("a running VM was exported as a stopped one")
	}
	if err := h.engine.destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}

	state := h.stoppedWithState("run-a")
	disk := filepath.Join(state, stateDiskFile)
	want := []byte("the agent's own database")
	if err := os.WriteFile(disk, want, 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	made := rec.Instance
	rec.Instance = ""
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = host.ExportStopped(t.Context(), "run-a", never); err == nil {
		t.Fatal("a VM that was not made on disks of its own was exported")
	}
	rec.Instance, rec.WakeCount, rec.CacheSynced = made, 3, true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if asked != 0 {
		t.Fatalf("visit was asked %d times of VMs no export reads", asked)
	}
	before, err := os.ReadFile(h.engine.recordPath("run-a"))
	if err != nil {
		t.Fatal(err)
	}

	var seen Exported
	var got []byte
	if err = host.ExportStopped(t.Context(), "run-a", func(e Exported) error {
		seen = e
		if !h.locked("run-a") {
			t.Error("the VM's lock was not held while visit read it")
		}
		var readErr error
		got, readErr = io.ReadAll(e.State)
		return readErr
	}); err != nil {
		t.Fatal(err)
	}
	if !seen.Booted || !seen.Stopped || !seen.Clean || seen.Frozen || seen.Wake != 3 || len(seen.Instance) != 64 ||
		seen.State == nil || seen.State.Name() != disk || len(seen.Checkouts) != 0 || !bytes.Equal(got, want) {
		t.Fatalf("visit saw %+v and read %q", seen, got)
	}
	if h.locked("run-a") {
		t.Fatal("the VM's lock was kept after the export")
	}
	after, err := os.ReadFile(h.engine.recordPath("run-a"))
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the export changed the VM's record: %v", err)
	}
	if _, err = os.Stat(h.engine.path("run-a", releaseFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the export began a removal: %v", err)
	}

	kept := errors.New("not stored")
	if err = host.ExportStopped(t.Context(), "run-a", func(Exported) error { return kept }); !errors.Is(err, kept) {
		t.Fatalf("visit's error came back as %v", err)
	}

	// A guest that did not power off cleanly is read as it is.
	rec.CacheSynced = false
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = host.ExportStopped(t.Context(), "run-a", func(e Exported) error {
		seen = e
		return nil
	}); err != nil || seen.Clean {
		t.Fatalf("a VM that did not power off cleanly was read as clean=%v: %v", seen.Clean, err)
	}

	// A release that follows reads the VM the export read, at its wake.
	var held Held
	err = host.Release(t.Context(), "run-a", func(read Held) (string, error) {
		held = read
		return "", kept
	}, func() error { return nil }, func() error { return nil })
	if !errors.Is(err, kept) || held.Instance != seen.Instance || held.Wake != seen.Wake || held.Stopped != seen.Stopped {
		t.Fatalf("a release after the export read %+v, the export %+v: %v", held, seen.Held, err)
	}

	// A VM whose removal has begun is no export's.
	if err = os.WriteFile(h.engine.path("run-a", releaseFile), []byte(testMark), 0o600); err != nil {
		t.Fatal(err)
	}
	asked = 0
	if err = host.ExportStopped(t.Context(), "run-a", never); !errors.Is(err, ErrReleaseBegun) || asked != 0 {
		t.Fatalf("an export of a VM whose removal has begun = %v, visit asked %d times", err, asked)
	}
}

func TestCloneStateIsOfARunningVMAtItsStoredWake(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	dir := t.TempDir()
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{{HostPath: dir, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted("run-a", spec)
	h.onOwnDisks("run-a")
	disk := filepath.Join(dir, stateDiskFile)
	if err := os.WriteFile(disk, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	unsupported := func(err error) bool { return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTTY) }

	// A session no pause froze has no frozen clone, and its guest is not
	// asked.
	flushed := h.guest("run-a").flushes
	if _, err := host.CloneState(t.Context(), "run-a", true); err == nil || unsupported(err) {
		t.Fatalf("a frozen clone of a session that runs = %v", err)
	}
	if got := h.guest("run-a").flushes; got != flushed {
		t.Fatalf("the guest was asked to write out its data %d times for a clone that was refused", got-flushed)
	}

	e, err := host.CloneState(t.Context(), "run-a", false)
	switch {
	case err == nil:
		defer func() { _ = e.State.Close() }()
		if err = os.WriteFile(disk, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		var data [3]byte
		if _, err = e.State.ReadAt(data[:], 0); err != nil || string(data[:]) != "old" {
			t.Fatalf("the clone holds %q: %v", data, err)
		}
		if !e.Booted || e.Stopped || e.Clean || e.Frozen || e.Wake != 1 || len(e.Instance) != 64 || e.State.Name() == disk {
			t.Fatalf("the clone was read as %+v", e)
		}
	case !unsupported(err):
		t.Fatal(err)
	}
	if got := h.guest("run-a").flushes; got != flushed+1 {
		t.Fatalf("the guest was asked to write out its data %d times before the clone, want once", got-flushed)
	}
	if h.locked("run-a") {
		t.Fatal("the VM's lock was kept after the clone")
	}

	// A frozen session is cloned only once its guest wrote out its data.
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.Frozen = true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	h.guest("run-a").unresponsive = true
	if _, err = host.CloneState(t.Context(), "run-a", true); err == nil || unsupported(err) {
		t.Fatalf("a frozen clone with a guest that does not answer = %v", err)
	}
	h.guest("run-a").unresponsive = false
	frozen, err := host.CloneState(t.Context(), "run-a", true)
	switch {
	case err == nil:
		defer func() { _ = frozen.State.Close() }()
		if !frozen.Frozen || frozen.Clean || frozen.Stopped || frozen.Wake != 1 {
			t.Fatalf("the frozen clone was read as %+v", frozen)
		}
	case !unsupported(err):
		t.Fatal(err)
	}

	// A record that stores no wake gives no point a wake to be of.
	rec.WakeCount = 0
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if _, err = host.CloneState(t.Context(), "run-a", false); err == nil || unsupported(err) {
		t.Fatalf("a clone at no stored wake = %v", err)
	}

	if err = h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if _, err = host.CloneState(t.Context(), "run-a", false); err == nil || unsupported(err) {
		t.Fatalf("a clone of a stopped VM = %v", err)
	}
	left, err := filepath.Glob(filepath.Join(dir, ".point-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary disks %v: %v", left, err)
	}
}
