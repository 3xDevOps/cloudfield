package fleetsession

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// A machine that serves keeps its inventory journal from its first order
// on, and has one sender of it. One whose checks were given no clock keeps
// none and has no sender.
func TestAServingMachineKeepsItsJournalFromTheFirstOrder(t *testing.T) {
	stored := func(b *bench) *workercheck.InventoryJournal {
		t.Helper()
		state, err := workercheck.FileStore{Path: filepath.Join(b.dir, "host", "checks.json")}.Load()
		if err != nil {
			t.Fatal(err)
		}
		return state.Inventory
	}

	b := newBench(t)
	parts := b.parts()
	parts.Statements, parts.InventoryClock = true, func() time.Time { return b.now }
	s, err := Start(t.Context(), b.dir, b.joined, parts)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if stored(b) == nil {
		t.Error("the first order was stored with no inventory journal beside it")
	}
	if sender, sendErr := s.Inventory(nil); sendErr != nil || sender == nil {
		t.Errorf("a machine that keeps a journal has the sender %v, %v", sender, sendErr)
	}

	plain := newBench(t)
	s = plain.start()
	if err = plain.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if stored(plain) != nil {
		t.Error("a machine whose checks have no clock stored an inventory journal")
	}
	if sender, sendErr := s.Inventory(nil); !errors.Is(sendErr, workercheck.ErrNoInventory) || sender != nil {
		t.Errorf("a machine that keeps no journal has the sender %v, %v", sender, sendErr)
	}

	if _, err = StartServing(t.Context(), plain.dir, plain.joined, plain.machine, nil, nil); err == nil {
		t.Error("a machine was started to serve with no clock for its journal")
	}
}

// A machine that stored the cell's settings and could not put them in
// force starts no VM, and after a restart has no session path until it
// can: what it stored is not taken as in force.
func TestStoredSettingsThatAreNotInForceHoldEveryStart(t *testing.T) {
	b := newBench(t)
	s := b.start()
	if err := b.assign(s, teamA, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.limit(s, teamA, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.MayStart(teamA); err != nil {
		t.Fatalf("a team held to its limits: %v", err)
	}
	unsupported := errors.New("the settings set what nothing here puts in force")
	b.machine.refuseSettings(unsupported)
	if err := b.settings(s, 2); !errors.Is(err, unsupported) {
		t.Fatalf("settings the machine cannot put in force were answered %v", err)
	}
	if err := s.MayStart(teamA); err == nil {
		t.Error("a VM may start while the cell's settings are not in force")
	}
	s.Close()

	if again, err := Start(t.Context(), b.dir, b.joined, b.parts()); !errors.Is(err, unsupported) || again != nil {
		t.Errorf("a restart with stored settings it cannot put in force = %v, %v", again, err)
	}
	b.machine.refuseSettings(nil)
	again, err := Start(t.Context(), b.dir, b.joined, b.parts())
	if err != nil {
		t.Fatalf("a restart once the settings can be put in force: %v", err)
	}
	again.LocalReady(true)
	if err = again.MayStart(teamA); err != nil {
		t.Errorf("after that restart a VM of a team held to its limits: %v", err)
	}
}
