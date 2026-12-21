package hostvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// exportingEngine is the releasing engine with vm.Host's reads for an
// export: states holds the state disk it gives each key.
type exportingEngine struct {
	*releasingEngine
	states map[string]string
	// stopped and cloned are the keys each read was asked of, in order.
	stopped, cloned []string
	// during, when set, runs after a clone was taken and before it is
	// answered.
	during func()
}

func (e *exportingEngine) read(key string) (*vm.VM, vm.Exported, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := e.vms[key]
	switch {
	case e.remains[key] != "":
		return nil, vm.Exported{}, vm.ErrReleaseBegun
	case v == nil:
		return nil, vm.Exported{}, fmt.Errorf("no VM: %w", runtime.ErrNotFound)
	}
	if e.ids[v] == "" {
		e.ids[v] = fmt.Sprintf("instance-%d", len(e.ids)+1)
	}
	return v, vm.Exported{Held: vm.Held{Instance: e.ids[v], Booted: v.Booted, Stopped: v.Exited, Wake: v.WakeCount, Checkouts: []string{key, "another-key"}}}, nil
}

func (e *exportingEngine) ExportStopped(_ context.Context, key string, visit func(vm.Exported) error) error {
	e.stopped = append(e.stopped, key)
	v, out, err := e.read(key)
	if err != nil {
		return err
	}
	if v.UnitActive && !v.Exited {
		return errors.New("the VM is running")
	}
	if out.State, err = os.Open(e.states[key]); err != nil {
		return err
	}
	defer func() { _ = out.State.Close() }()
	out.Clean = true
	return visit(out)
}

func (e *exportingEngine) CloneState(_ context.Context, key string, frozen bool) (vm.Exported, error) {
	e.cloned = append(e.cloned, key)
	v, out, err := e.read(key)
	if err != nil {
		return vm.Exported{}, err
	}
	if !v.UnitActive || v.Exited {
		return vm.Exported{}, errors.New("the VM is not running")
	}
	if out.State, err = os.Open(e.states[key]); err != nil {
		return vm.Exported{}, err
	}
	out.Frozen = frozen
	if e.during != nil {
		e.during()
	}
	return out, nil
}

func newExportFixture(t *testing.T) (*teamsFixture, *exportingEngine) {
	f, r, d := newReleaseFixture(t)
	e := &exportingEngine{releasingEngine: r, states: map[string]string{}}
	for _, key := range []string{keyA, keyB} {
		e.states[key] = filepath.Join(t.TempDir(), "disk.img")
		if err := os.WriteFile(e.states[key], []byte("state of "+key), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.over(e, d)
	return f, e
}

func TestExportStoppedReadsOneGenerationOfOneTeamAndChangesNothing(t *testing.T) {
	f, e := newExportFixture(t)
	f.stopped(teamA)
	f.start(teamB, "image/b:1")
	asked := 0
	never := func(Exported) error {
		asked++
		return nil
	}

	if err := f.teams.ExportStopped(t.Context(), "run-1", 1, never); err == nil {
		t.Fatal("an export on no team's link was read")
	}
	if err := f.teams.ExportStopped(onLink(t, teamA), "run-1", 2, never); err == nil || len(e.stopped) != 0 {
		t.Fatalf("an export of generation 2 = %v, engine asked of %v", err, e.stopped)
	}
	if err := f.teams.ExportStopped(onLink(t, teamA), "run-9", 1, never); err == nil || len(e.stopped) != 0 {
		t.Fatalf("an export of a session the team has no VM of = %v, engine asked of %v", err, e.stopped)
	}
	if err := f.teams.ExportStopped(onLink(t, teamB), "run-1", 1, never); err == nil || asked != 0 {
		t.Fatalf("an export of a running VM as a stopped one = %v, visit asked %d times", err, asked)
	}

	before := f.engine.called()
	var seen Exported
	var got []byte
	kept := errors.New("not stored")
	err := f.teams.ExportStopped(onLink(t, teamA), "run-1", 1, func(x Exported) error {
		seen = x
		got = make([]byte, len("state of "+keyA))
		if _, readErr := x.State.ReadAt(got, 0); readErr != nil {
			return readErr
		}
		return kept
	})
	if !errors.Is(err, kept) {
		t.Fatalf("visit's error came back as %v", err)
	}
	if seen.Instance == "" || !seen.Booted || !seen.Stopped || !seen.Clean || seen.Frozen || seen.Wake != 4 ||
		!slices.Equal(seen.Checkouts, []string{"run-1", "another-key"}) || string(got) != "state of "+keyA {
		t.Fatalf("visit saw %+v and read %q", seen, got)
	}
	if !slices.Equal(e.stopped[len(e.stopped)-1:], []string{keyA}) {
		t.Fatalf("the engine was asked of %v, want team A's own key last", e.stopped)
	}
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("the export started, stopped or destroyed something: %v", after[len(before):])
	}
	f.whole(teamA, 1, 3, "after the export")
	f.whole(teamB, 1, 3, "after the other team's export")

	// The release that follows reads the VM the export read.
	var held Held
	if err = f.teams.Release(onLink(t, teamA), "run-1", 1, func(h Held) (string, error) {
		held = h
		return markA, kept
	}); !errors.Is(err, kept) || held.Instance != seen.Instance || held.Wake != seen.Wake || !slices.Equal(held.Checkouts, seen.Checkouts) {
		t.Fatalf("a release after the export read %+v, the export %+v: %v", held, seen.Held, err)
	}

	// A VM whose removal has begun is no export's.
	e.cutAtMark = errors.New("power cut")
	if err = f.teams.Release(onLink(t, teamA), "run-1", 1, func(Held) (string, error) { return markA, nil }); !errors.Is(err, ErrBegun) {
		t.Fatalf("a release cut at its mark = %v", err)
	}
	asked = 0
	if err = f.teams.ExportStopped(onLink(t, teamA), "run-1", 1, never); err == nil || asked != 0 {
		t.Fatalf("an export of a VM whose removal has begun = %v, visit asked %d times", err, asked)
	}
}

func TestCloneStateIsOfTheGenerationTheMachineMadeWhole(t *testing.T) {
	f, e := newExportFixture(t)
	f.stopped(teamA)
	f.start(teamB, "image/b:1")

	if _, err := f.teams.CloneState(onLink(t, teamA), "run-1", 1, false); err == nil {
		t.Fatal("a stopped VM's state was cloned as a running one's")
	}
	if _, err := f.teams.CloneState(onLink(t, teamB), "run-1", 2, false); err == nil || slices.Contains(e.cloned, keyB) {
		t.Fatalf("a clone of generation 2 = %v, engine asked of %v", err, e.cloned)
	}
	for _, frozen := range []bool{false, true} {
		x, err := f.teams.CloneState(onLink(t, teamB), "run-1", 1, frozen)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len("state of "+keyB))
		_, err = x.State.ReadAt(got, 0)
		if closeErr := x.State.Close(); err != nil || closeErr != nil || string(got) != "state of "+keyB {
			t.Fatalf("the clone holds %q: %v, %v", got, err, closeErr)
		}
		if x.Instance == "" || !x.Booted || x.Stopped || x.Clean || x.Frozen != frozen || !slices.Equal(x.Checkouts, []string{"run-1", "another-key"}) {
			t.Fatalf("the clone asked frozen=%v was read as %+v", frozen, x)
		}
	}
	f.whole(teamB, 1, 3, "after the clones")

	// A clone taken while the session's VM was being made again is of no
	// generation the machine made whole: it is closed and not answered.
	e.during = func() {
		s, _, err := f.teams.team(onLink(t, teamB))
		if err != nil {
			t.Error(err)
			return
		}
		s.mu.Lock()
		s.making["run-1"] = true
		s.mu.Unlock()
	}
	if x, err := f.teams.CloneState(onLink(t, teamB), "run-1", 1, false); err == nil {
		t.Fatalf("a clone was answered for a session whose VM was being made: %+v", x)
	}
}
