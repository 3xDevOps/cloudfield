package hostvm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// QuarantineMoved is vm.Host's: it goes on only over a folder that a
// quarantine moved under id, with no VM under the key.
func (e *quarantiningEngine) QuarantineMoved(_ context.Context, key, id string, bind func(string) error) error {
	e.mu.Lock()
	v, there := e.vms[key], e.moved[key+"/"+id]
	e.mu.Unlock()
	if v != nil || there == "" {
		return errors.New("no VM is proven moved into the quarantine")
	}
	return bind(there)
}

// A quarantine is gone on with by the machine itself only where its own
// record binds the ID to that session and generation and the engine finds
// the instance that record names moved. One that never began, one cut
// short before its VM moved, and one whose record is missing or edited,
// bind nothing, move nothing and are not written down as moved. Once the
// move is proven it is written down, also when asked again.
func TestAQuarantineGoesOnByItselfOnlyOverTheVMItBoundAndMoved(t *testing.T) {
	f, e, d := newQuarantineFixture(t)
	f.stopped(teamB)
	ctx := t.Context()
	if err := f.teams.QuarantineMoved(ctx, teamB, "run-1", 1, heldA); err == nil || f.bound(teamB, heldA) {
		t.Fatalf("a quarantine that never began went on: %v, recorded %t", err, f.bound(teamB, heldA))
	}
	f.whole(teamB, 1, 3, "after a quarantine that never began was asked to go on")

	cut := errors.New("the machine stopped")
	e.cutAtClaim = cut
	if err := f.teams.Quarantine(ctx, teamB, "run-1", 1, heldA); !errors.Is(err, cut) || !f.bound(teamB, heldA) {
		t.Fatalf("a quarantine cut short = %v, recorded %t", err, f.bound(teamB, heldA))
	}
	e.cutAtClaim = nil
	f.over(e, d)
	if err := f.teams.QuarantineMoved(ctx, teamB, "run-1", 1, heldA); err == nil || len(e.moved) != 0 {
		t.Fatalf("a quarantine whose VM has not moved went on: %v, moved %v", err, e.moved)
	}
	f.whole(teamB, 1, 3, "after a quarantine cut short was asked to go on")
	// A record edited to say the VM moved begins no move at the finish.
	path := filepath.Join(f.hostDir(teamB), "quarantines.json")
	began, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]quarantine
	if err = json.Unmarshal(began, &all); err != nil {
		t.Fatal(err)
	}
	said := all[heldA]
	said.Moved = true
	if raw, marshalErr := json.Marshal(map[string]quarantine{heldA: said}); marshalErr != nil {
		t.Fatal(marshalErr)
	} else if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, finish := range []func() error{
		func() error { return f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA) },
		func() error { return f.teams.QuarantineMoved(ctx, teamB, "run-1", 1, heldA) },
	} {
		if finished := finish(); finished == nil || len(e.moved) != 0 {
			t.Fatalf("a record edited to say the VM moved = %v, moved %v", finished, e.moved)
		}
	}
	if err = os.WriteFile(path, began, 0o600); err != nil {
		t.Fatal(err)
	}
	f.whole(teamB, 1, 3, "after a finish over a record edited to say the VM moved")

	// The engine moved the folder, and the machine stopped before it
	// wrote the move down.
	e.mu.Lock()
	instance := e.ids[e.vms[keyB]]
	delete(e.vms, keyB)
	delete(e.claims, keyB)
	e.moved[keyB+"/"+heldA] = instance
	e.mu.Unlock()
	f.over(e, d)
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(when string, generation int64, id string) {
		t.Helper()
		if went := f.teams.QuarantineMoved(ctx, teamB, "run-1", generation, id); went == nil {
			t.Fatalf("a quarantine %s went on", when)
		}
		if finished := f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA); finished == nil {
			t.Fatalf("a quarantine %s was written down as moved", when)
		}
	}
	refused("under an ID this machine never bound", 1, heldB)
	refused("of another generation", 2, heldA)
	if err = json.Unmarshal(kept, &all); err != nil {
		t.Fatal(err)
	}
	edited := all[heldA]
	edited.Instance = "instance-other"
	for when, record := range map[string]map[string]quarantine{
		"whose record names another instance": {heldA: edited},
		"whose record is of another session":  {heldA: {Run: "run-2", Generation: 1, Instance: instance}},
		"whose record names no instance":      {heldA: {Run: "run-1", Generation: 1}},
		"whose record is gone":                {},
	} {
		raw, marshalErr := json.Marshal(record)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if went := f.teams.QuarantineMoved(ctx, teamB, "run-1", 1, heldA); went == nil {
			t.Fatalf("a quarantine %s went on", when)
		}
		if now, readErr := os.ReadFile(path); readErr != nil || string(now) != string(raw) {
			t.Fatalf("a quarantine %s wrote the machine's record: %v", when, readErr)
		}
	}
	if err = os.WriteFile(path, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.moved[keyB+"/"+heldA] = "instance-other"
	e.mu.Unlock()
	refused("that holds another instance than the one bound", 1, heldA)
	e.mu.Lock()
	e.moved[keyB+"/"+heldA] = instance
	e.mu.Unlock()

	for _, when := range []string{"proven moved", "asked again"} {
		if err = f.teams.QuarantineMoved(ctx, teamB, "run-1", 1, heldA); err != nil {
			t.Fatalf("the quarantine %s = %v", when, err)
		}
	}
	if err = f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA); err != nil {
		t.Fatalf("the finish of a quarantine written down as moved = %v", err)
	}
	if err = f.teams.QuarantineMoved(ctx, teamB, "run-1", 1, heldA); err != nil {
		t.Fatalf("the quarantine asked once more after its finish = %v", err)
	}
}
