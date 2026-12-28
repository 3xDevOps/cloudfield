package hostvm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// The ID of each quarantine the tests make: what a caller's order names.
var (
	heldA = "held-" + strings.Repeat("a", 32)
	heldB = "held-" + strings.Repeat("b", 32)
)

// quarantiningEngine is the releasing engine with vm.Host's quarantine of
// a stopped VM: claims is the claim in the folder of each VM still under
// its key, and moved the instance of each folder a quarantine moved, by
// key and ID.
type quarantiningEngine struct {
	*releasingEngine
	claims map[string]string
	moved  map[string]string
	// cutAtClaim, when set, ends a quarantine once its claim is in the
	// VM's folder, with the VM still under its key.
	cutAtClaim error
}

func (e *quarantiningEngine) Quarantine(_ context.Context, key, id string, bind func(string) error) error {
	e.mu.Lock()
	v, began, there := e.vms[key], e.claims[key], e.moved[key+"/"+id]
	if v != nil && e.ids[v] == "" {
		e.ids[v] = fmt.Sprintf("instance-%d", len(e.ids)+1)
	}
	instance, removing := e.ids[v], e.remains[key] != ""
	e.mu.Unlock()
	switch {
	case v != nil && there != "":
		return errors.New("a VM is under the key and another in the quarantine")
	case there != "":
		return bind(there)
	case began != "" && began != id+" "+instance:
		return errors.New("not the VM this quarantine began on")
	case removing:
		return fmt.Errorf("%w: %w", vm.ErrQuarantineRefused, vm.ErrReleaseBegun)
	case v == nil:
		return fmt.Errorf("%w: no VM: %w", vm.ErrQuarantineRefused, runtime.ErrNotFound)
	case v.UnitActive && !v.Exited:
		return fmt.Errorf("%w: the VM is running", vm.ErrQuarantineRefused)
	}
	if err := bind(instance); err != nil {
		if began == "" {
			return fmt.Errorf("%w: %w", vm.ErrQuarantineRefused, err)
		}
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.claims[key] = id + " " + instance
	if e.cutAtClaim != nil {
		return e.cutAtClaim
	}
	delete(e.vms, key)
	delete(e.claims, key)
	e.moved[key+"/"+id] = instance
	return nil
}

func newQuarantineFixture(t *testing.T) (*teamsFixture, *quarantiningEngine, *droppingDisks) {
	f := newTeamsFixture(t)
	e := &quarantiningEngine{
		releasingEngine: &releasingEngine{fakeEngine: f.engine, remains: map[string]string{}, ids: map[*vm.VM]string{}},
		claims:          map[string]string{},
		moved:           map[string]string{},
	}
	d := &droppingDisks{marked: map[string]string{}}
	f.over(e, d)
	return f, e, d
}

// bound reports whether team's record of its quarantines names id.
func (f *teamsFixture) bound(team teamkey.Key, id string) bool {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.hostDir(team), "quarantines.json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
	return strings.Contains(string(data), `"`+id+`"`)
}

func TestQuarantineMovesOneGenerationOfOneTeamAndFinishForgetsOnlyThat(t *testing.T) {
	f, e, d := newQuarantineFixture(t)
	f.stopped(teamA)
	f.start(teamB, "image/b:1")
	// The team's link is withdrawn by now: no call here comes on one.
	ctx := t.Context()

	for _, call := range []struct {
		why        string
		team       teamkey.Key
		run        string
		generation int64
		id         string
	}{
		{"another generation", teamA, "run-1", 2, heldA},
		{"no generation", teamA, "run-1", 0, heldA},
		{"a session with no VM", teamA, "run-2", 1, heldA},
		{"a session that is a path", teamA, "../run-1", 1, heldA},
		{"a team that is none", "No/Team", "run-1", 1, heldA},
		{"no ID", teamA, "run-1", 1, ""},
		{"an ID that is a path", teamA, "run-1", 1, "held-" + strings.Repeat("a", 28) + "/../"},
		{"a removal's mark for an ID", teamA, "run-1", 1, markA},
	} {
		if err := f.teams.Quarantine(ctx, call.team, call.run, call.generation, call.id); err == nil {
			t.Fatalf("a quarantine of %s was done", call.why)
		}
		if err := f.teams.FinishQuarantine(ctx, call.team, call.run, call.generation, call.id); err == nil {
			t.Fatalf("a quarantine of %s was finished", call.why)
		}
	}
	// A refusal that changed nothing, with nothing bound, says so.
	for _, call := range []struct {
		why        string
		team       teamkey.Key
		generation int64
	}{
		{"a running VM", teamB, 1},
		{"another generation", teamA, 2},
	} {
		if err := f.teams.Quarantine(ctx, call.team, "run-1", call.generation, heldA); !errors.Is(err, ErrQuarantineRefused) {
			t.Fatalf("a quarantine of %s = %v", call.why, err)
		}
	}
	if f.bound(teamA, heldA) || f.bound(teamB, heldA) || len(e.moved) != 0 {
		t.Fatalf("a refused quarantine was recorded, or moved %v", e.moved)
	}
	f.whole(teamA, 1, 3, "after every refused quarantine")

	before := f.engine.called()
	if err := f.teams.Quarantine(ctx, teamA, "run-1", 1, heldA); err != nil {
		t.Fatal(err)
	}
	instance := e.moved[keyA+"/"+heldA]
	held := func(when string) {
		t.Helper()
		if _, err := f.engine.State(t.Context(), keyA); err == nil || instance == "" || !f.bound(teamA, heldA) {
			t.Fatalf("%s: VM read %v, moved as %q, recorded %t", when, err, instance, f.bound(teamA, heldA))
		}
		// Nothing this machine keeps of the generation is given up yet.
		if !f.egress.has(keyA) || f.recorded(teamA) != `{"run-1":1}` || len(d.marked) != 0 || len(d.dropped) != 0 {
			t.Fatalf("%s: list kept %t, recorded %s, disks marked %v and dropped %v", when, f.egress.has(keyA), f.recorded(teamA), d.marked, d.dropped)
		}
		if made, err := f.teams.Made(onLink(t, teamA), "run-1"); err != nil || made != 1 {
			t.Fatalf("%s: Made = %d, %v", when, made, err)
		}
	}
	held("after the quarantine")
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("the quarantine started, stopped or destroyed something: %v", after[len(before):])
	}
	if err := f.teams.Quarantine(ctx, teamA, "run-1", 1, heldA); err != nil {
		t.Fatalf("the same quarantine again = %v", err)
	}
	for _, call := range []struct {
		why        string
		generation int64
		id         string
	}{
		{"its ID at another generation", 2, heldA},
		{"another ID for the same generation", 1, heldB},
	} {
		if err := f.teams.Quarantine(ctx, teamA, "run-1", call.generation, call.id); err == nil {
			t.Fatalf("a quarantine under %s was done", call.why)
		}
		if err := f.teams.FinishQuarantine(ctx, teamA, "run-1", call.generation, call.id); err == nil {
			t.Fatalf("a quarantine under %s was finished", call.why)
		}
	}
	if f.bound(teamA, heldB) {
		t.Fatal("a refused quarantine was recorded")
	}
	held("after quarantines under other names")
	f.whole(teamB, 1, 3, "after team A's quarantine")

	if err := f.teams.FinishQuarantine(ctx, teamA, "run-1", 1, heldA); err != nil {
		t.Fatal(err)
	}
	ended := func(when string) {
		t.Helper()
		if f.egress.has(keyA) || f.recorded(teamA) != `{}` || len(d.marked) != 0 || len(d.dropped) != 0 || e.moved[keyA+"/"+heldA] != instance {
			t.Fatalf("%s: list kept %t, recorded %s, disks marked %v and dropped %v, moved %v", when, f.egress.has(keyA), f.recorded(teamA), d.marked, d.dropped, e.moved)
		}
		if made, err := f.teams.Made(onLink(t, teamA), "run-1"); err != nil || made != 0 {
			t.Fatalf("%s: Made = %d, %v", when, made, err)
		}
	}
	ended("after the finish")
	if err := f.teams.FinishQuarantine(ctx, teamA, "run-1", 1, heldA); err != nil {
		t.Fatalf("the same finish again = %v", err)
	}
	ended("after a repeated finish")
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("the finish started, stopped or destroyed something: %v", after[len(before):])
	}
	f.whole(teamB, 1, 3, "after team A's finish")

	// The same machine takes the session again at a later generation, and
	// nothing asked of generation 1 reaches it.
	f.again(teamA, 2)
	if err := f.teams.FinishQuarantine(ctx, teamA, "run-1", 1, heldA); err != nil {
		t.Fatalf("a finish of the ended quarantine with generation 2 here = %v", err)
	}
	if err := f.teams.Quarantine(ctx, teamA, "run-1", 1, heldA); err == nil {
		t.Fatal("the quarantine of generation 1 was done again with a VM of generation 2 under the key")
	}
	if err := f.teams.Quarantine(ctx, teamA, "run-1", 2, heldA); err == nil {
		t.Fatal("the ID of generation 1's quarantine took a VM of generation 2")
	}
	f.whole(teamA, 2, 7, "after calls for generation 1")
}

func TestAQuarantineCutShortGoesOnOnlyOverTheVMItBound(t *testing.T) {
	f, e, _ := newQuarantineFixture(t)
	f.stopped(teamB)
	ctx := t.Context()
	cut := errors.New("the machine stopped")
	e.cutAtClaim = cut
	if err := f.teams.Quarantine(ctx, teamB, "run-1", 1, heldA); !errors.Is(err, cut) || !f.bound(teamB, heldA) {
		t.Fatalf("a quarantine cut short = %v, recorded %t", err, f.bound(teamB, heldA))
	}
	e.cutAtClaim = nil
	// Its folder has not moved: nothing is forgotten for it.
	if err := f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA); err == nil {
		t.Fatal("a quarantine whose VM has not moved was finished")
	}
	f.whole(teamB, 1, 3, "after a quarantine cut short")

	// The machine restarts. A VM that is another instance is not the one
	// the ID was bound to, whatever the engine finds.
	f.over(e, nil)
	e.mu.Lock()
	v := e.vms[keyB]
	bound := e.ids[v]
	e.ids[v] = "instance-other"
	delete(e.claims, keyB)
	e.mu.Unlock()
	if err := f.teams.Quarantine(ctx, teamB, "run-1", 1, heldA); err == nil || errors.Is(err, ErrQuarantineRefused) || len(e.moved) != 0 {
		t.Fatalf("a quarantine went on over another instance: %v, moved %v", err, e.moved)
	}
	e.mu.Lock()
	e.ids[v] = bound
	e.mu.Unlock()
	if err := f.teams.Quarantine(ctx, teamB, "run-1", 1, heldA); err != nil || e.moved[keyB+"/"+heldA] != bound {
		t.Fatalf("the quarantine that began = %v, moved %v", err, e.moved)
	}

	// A create of the session is at the engine: the finish forgets
	// nothing, and neither does it once a later generation is recorded.
	s := f.teams.of[teamB]
	s.mu.Lock()
	s.making["run-1"] = true
	s.mu.Unlock()
	if err := f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA); err == nil || f.recorded(teamB) != `{"run-1":1}` || !f.egress.has(keyB) {
		t.Fatalf("a finish with a create at the engine = %v, recorded %s", err, f.recorded(teamB))
	}
	s.mu.Lock()
	delete(s.making, "run-1")
	s.mu.Unlock()
	f.again(teamB, 3)
	if err := f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA); err != nil {
		t.Fatalf("the finish with generation 3 here = %v", err)
	}
	f.whole(teamB, 3, 7, "after the finish of generation 1's quarantine")
	if err := f.teams.FinishQuarantine(ctx, teamB, "run-1", 1, heldA); err != nil {
		t.Fatalf("the same finish again = %v", err)
	}
	f.whole(teamB, 3, 7, "after a repeated finish")
}

func TestQuarantineRefusesAVMWhoseRemovalHasBegun(t *testing.T) {
	f, e, _ := newQuarantineFixture(t)
	f.stopped(teamA)
	cut := errors.New("the machine stopped")
	e.cutAtMark = cut
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, func(Held) (string, error) { return markA, nil }); !errors.Is(err, ErrBegun) {
		t.Fatalf("a release cut at its mark = %v", err)
	}
	// The engine no longer says so: this machine's own record does.
	e.mu.Lock()
	delete(e.remains, keyA)
	e.mu.Unlock()
	if err := f.teams.Quarantine(t.Context(), teamA, "run-1", 1, heldA); !errors.Is(err, ErrQuarantineRefused) || f.bound(teamA, heldA) || len(e.moved) != 0 {
		t.Fatalf("a quarantine of a VM whose removal has begun = %v, recorded %t, moved %v", err, f.bound(teamA, heldA), e.moved)
	}
}
