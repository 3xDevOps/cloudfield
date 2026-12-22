package fleetsession

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workercheck"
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

	if _, err = StartServing(t.Context(), plain.dir, plain.joined, plain.machine, nil); err == nil {
		t.Error("a machine was started to serve with no clock for its journal")
	}
}
