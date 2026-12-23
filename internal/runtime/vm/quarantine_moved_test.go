package vm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// QuarantineMoved begins nothing: with no quarantine begun, and with one
// that wrote its claim and moved nothing, it is an error and the VM is as
// it was. Once the folder is in the quarantine it goes on only under the
// ID and the instance of the claim there, with the unit's state read, and
// removes the record the quarantine left, also when asked again.
func TestQuarantineMovedGoesOnOnlyOverAVMProvenMoved(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := teamA + "-run-a"
	h.stoppedWithState(key)
	instance := h.instance(key)
	record, err := os.ReadFile(h.engine.recordPath(key))
	if err != nil {
		t.Fatal(err)
	}
	var bound []string
	bind := func(instance string) error {
		bound = append(bound, instance)
		return nil
	}
	moved := h.quarantined(teamA, testHeld)

	if err = host.QuarantineMoved(t.Context(), key, testHeld, bind); err == nil || exists(t, filepath.Dir(filepath.Dir(moved))) {
		t.Fatalf("a quarantine that never began went on: %v", err)
	}
	h.whole(key, "after a quarantine that never began was asked to go on")
	if h.lockHeld(key) {
		t.Fatal("a quarantine that was refused kept the VM's lock")
	}

	// The machine stopped with the quarantine's claim in the VM's folder
	// and the VM still under its key.
	if err = os.WriteFile(h.engine.path(key, quarantineFile), []byte(testHeld+" "+instance), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = host.QuarantineMoved(t.Context(), key, testHeld, bind); err == nil || !exists(t, h.engine.path(key, rootDisk)) || exists(t, moved) {
		t.Fatalf("a quarantine whose claim was written and whose VM has not moved went on: %v", err)
	}
	if len(bound) != 0 {
		t.Fatalf("bind was asked for %q with no VM moved", bound)
	}

	// The quarantine itself moves the VM, and the machine stops with the
	// record still there.
	if err = host.Quarantine(t.Context(), key, testHeld, bind); err != nil || !slices.Equal(bound, []string{instance}) {
		t.Fatalf("the quarantine that began = %v, bind asked for %q", err, bound)
	}
	bound = nil
	if err = os.WriteFile(h.engine.recordPath(key), record, 0o600); err != nil {
		t.Fatal(err)
	}
	refused := func(when, id string, take func(string) error) {
		t.Helper()
		if went := host.QuarantineMoved(t.Context(), key, id, take); went == nil {
			t.Fatalf("a quarantine %s went on", when)
		}
		if !exists(t, h.engine.recordPath(key)) || !exists(t, filepath.Join(moved, rootDisk)) || exists(t, h.engine.dir(key)) {
			t.Fatalf("a quarantine %s changed something", when)
		}
	}
	refused("under another ID", otherHeld, bind)
	h.units.stateErr = errors.New("systemd does not answer")
	refused("of a VM whose unit cannot be read", testHeld, bind)
	h.units.stateErr = nil
	claim := filepath.Join(moved, quarantineFile)
	if err = os.WriteFile(claim, []byte(otherHeld+" "+instance), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("whose folder holds another ID's claim", testHeld, bind)
	if err = os.Remove(claim); err != nil {
		t.Fatal(err)
	}
	refused("whose folder holds no claim", testHeld, bind)
	if len(bound) != 0 {
		t.Fatalf("bind was asked for %q by quarantines that were refused", bound)
	}
	if err = os.WriteFile(claim, []byte(testHeld+" "+instance), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("that bind does not take", testHeld, func(string) error { return errors.New("not the VM this machine bound") })

	for _, when := range []string{"proven moved", "asked again"} {
		if err = host.QuarantineMoved(t.Context(), key, testHeld, bind); err != nil || exists(t, h.engine.recordPath(key)) || !exists(t, filepath.Join(moved, rootDisk)) {
			t.Fatalf("the quarantine %s = %v", when, err)
		}
	}
	if !slices.Equal(bound, []string{instance, instance}) {
		t.Fatalf("bind was asked for %q, want the moved VM's instance each time", bound)
	}
}
