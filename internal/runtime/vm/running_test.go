package vm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// Running answers false only for a VM it read whole and found stopped,
// true for one that runs in any way, and an error for everything else. It
// changes nothing and never waits for the VM's lock.
func TestRunningIsFalseOnlyForAVMConfirmedStopped(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key, up := teamA+"-run-a", teamA+"-run-b"
	h.stoppedWithState(key)
	h.createStarted(up, sessionSpec(up))
	had := names(t, h.engine.dir(key))

	if running, err := host.Running(t.Context(), key); err != nil || running {
		t.Fatalf("a stopped VM: running %t, %v", running, err)
	}
	if running, err := host.Running(t.Context(), up); err != nil || !running {
		t.Fatalf("a VM whose unit is up: running %t, %v", running, err)
	}
	if _, err := host.Running(t.Context(), teamA+"-run-c"); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("a key with no VM: %v", err)
	}
	if _, err := host.Running(t.Context(), "../"+key); err == nil {
		t.Fatal("a key that is a path was read")
	}

	unknown := func(when string) {
		t.Helper()
		if running, err := host.Running(t.Context(), key); err == nil {
			t.Fatalf("a VM %s was read as running %t", when, running)
		}
	}
	runs := func(when string) {
		t.Helper()
		if running, err := host.Running(t.Context(), key); err != nil || !running {
			t.Fatalf("a VM %s: running %t, %v", when, running, err)
		}
	}
	with := func(when string, change func(*record)) {
		t.Helper()
		was := mustLoad(t, h.engine, key)
		changed := *was
		change(&changed)
		if err := h.engine.store(&changed); err != nil {
			t.Fatal(err)
		}
		unknown(when)
		if err := h.engine.store(was); err != nil {
			t.Fatal(err)
		}
	}
	with("that has not exited", func(r *record) { r.Exited = false })
	with("that is saved", func(r *record) { r.Saved = true })
	with("that was not made on disks of its own", func(r *record) { r.Instance = "" })

	err := os.MkdirAll(filepath.Dir(h.engine.freezeFile(key)), 0o755)
	if err == nil {
		err = os.WriteFile(h.engine.freezeFile(key), []byte("1\n"), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	runs("whose unit is frozen")
	if err = os.Remove(h.engine.freezeFile(key)); err != nil {
		t.Fatal(err)
	}
	for when, flags := range map[string]map[string]bool{
		"that is booting":          h.engine.booting,
		"that boots for capture":   h.engine.capture,
		"that commits for capture": h.engine.captured,
	} {
		h.engine.setFlag(flags, key, true)
		runs(when)
		h.engine.setFlag(flags, key, false)
	}

	h.units.mu.Lock()
	h.units.stateErr = errors.New("systemd does not answer")
	h.units.mu.Unlock()
	unknown("whose unit cannot be read")
	h.units.mu.Lock()
	h.units.stateErr = nil
	h.units.mu.Unlock()

	unlock := h.engine.lock(key)
	unknown("whose lock is held")
	unlock()

	if running, err := host.Running(t.Context(), key); err != nil || running {
		t.Fatalf("the stopped VM, read again: running %t, %v", running, err)
	}
	if now := names(t, h.engine.dir(key)); !slices.Equal(now, had) || h.lockHeld(key) {
		t.Fatalf("reading the VM changed it: %v, was %v, lock held %t", now, had, h.lockHeld(key))
	}
}
