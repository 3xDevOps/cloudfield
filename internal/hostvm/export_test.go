package hostvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// exportingEngine is the releasing engine with vm.Host's reads for an
// export: states holds the state disk it gives each key.
type exportingEngine struct {
	*releasingEngine
	states map[string]string
	// stopped and cloned are the keys each read was asked of, in order,
	// and poweredOff the keys of the VMs a finished export powered off.
	stopped, cloned, poweredOff []string
	// during, when set, runs after a clone was taken and before it is
	// answered, and before with the lock of a VM held, ahead of the
	// question whether a finished export may go on.
	during, before func()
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

func (e *exportingEngine) ExportStopped(ctx context.Context, key string, visit func(vm.Exported) error) error {
	return e.export(ctx, key, nil, visit)
}

// ExportFinished powers off a VM that exited with its unit up, once
// allow let it, and counts it.
func (e *exportingEngine) ExportFinished(ctx context.Context, key string, wake uint64, allow func(vm.Held) error, visit func(vm.Exported) error) error {
	return e.export(ctx, key, func(h vm.Held) error {
		if h.Wake != wake {
			return errors.New("the VM is at another wake")
		}
		return allow(h)
	}, visit)
}

func (e *exportingEngine) export(_ context.Context, key string, finish func(vm.Held) error, visit func(vm.Exported) error) error {
	e.stopped = append(e.stopped, key)
	v, out, err := e.read(key)
	if err != nil {
		return err
	}
	if finish != nil {
		if e.before != nil {
			e.before()
		}
		if err = finish(out.Held); err != nil {
			return err
		}
	}
	if v.UnitActive && !v.Exited {
		return errors.New("the VM is running")
	}
	if v.UnitActive {
		if finish == nil {
			return errors.New("the VM's unit is up")
		}
		e.mu.Lock()
		v.UnitActive = false
		e.poweredOff = append(e.poweredOff, key)
		e.mu.Unlock()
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

// down stops run-1 for team, as stopped does, with its unit down.
func (f *teamsFixture) down(team teamkey.Key) {
	f.t.Helper()
	f.stopped(team)
	f.engine.mu.Lock()
	defer f.engine.mu.Unlock()
	f.engine.vms[team.String()+"-run-1"].UnitActive = false
}

func TestExportStoppedReadsOneGenerationOfOneTeamAndChangesNothing(t *testing.T) {
	f, e := newExportFixture(t)
	f.down(teamA)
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
	f.down(teamA)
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

func TestExportFinishedPowersOffOnlyTheExitedVMOfItsOwnGenerationAndWake(t *testing.T) {
	f, e := newExportFixture(t)
	// Team A's VM exited at wake 4 and its unit stays up.
	f.stopped(teamA)
	f.start(teamB, "image/b:1")
	asked, allows := 0, 0
	never := func(Exported) error {
		asked++
		return errors.New("visit was asked")
	}
	// allowing counts each question and answers it with answer.
	allowing := func(answer error) func(Exported) error {
		return func(Exported) error {
			allows++
			return answer
		}
	}
	allowed := allowing(nil)

	if err := f.teams.ExportStopped(onLink(t, teamA), "run-1", 1, never); err == nil || asked != 0 {
		t.Fatalf("a read-only export of a VM whose unit is up = %v, visit asked %d times", err, asked)
	}
	kept := errors.New("the checks record another create")
	for name, ask := range map[string]func() error{
		"another generation":                func() error { return f.teams.ExportFinished(onLink(t, teamA), "run-1", 2, 4, allowed, never) },
		"another wake":                      func() error { return f.teams.ExportFinished(onLink(t, teamA), "run-1", 1, 3, allowed, never) },
		"no wake":                           func() error { return f.teams.ExportFinished(onLink(t, teamA), "run-1", 1, 0, allowed, never) },
		"no wake, of a VM that stores none": func() error { return f.teams.ExportFinished(onLink(t, teamB), "run-1", 1, 0, allowed, never) },
		"no team's link":                    func() error { return f.teams.ExportFinished(t.Context(), "run-1", 1, 4, allowed, never) },
		"a session with no VM":              func() error { return f.teams.ExportFinished(onLink(t, teamA), "run-9", 1, 4, allowed, never) },
		"no caller to allow it":             func() error { return f.teams.ExportFinished(onLink(t, teamA), "run-1", 1, 4, nil, never) },
	} {
		if err := ask(); err == nil || asked != 0 || len(e.poweredOff) != 0 {
			t.Fatalf("a finished export of %s = %v, visit asked %d times, powered off %v", name, err, asked, e.poweredOff)
		}
	}
	if allows != 0 {
		t.Fatalf("the caller was asked %d times about VMs that are no finished export's", allows)
	}
	// A caller that does not allow it is asked once, and nothing is done.
	if err := f.teams.ExportFinished(onLink(t, teamA), "run-1", 1, 4, allowing(kept), never); !errors.Is(err, kept) || allows != 1 || asked != 0 || len(e.poweredOff) != 0 {
		t.Fatalf("a finished export that was not allowed = %v, allow asked %d times, visit %d, powered off %v", err, allows, asked, e.poweredOff)
	}
	allows = 0
	// A VM whose main process runs is left running, whatever its caller
	// allows.
	f.engine.mu.Lock()
	f.engine.vms[keyB].WakeCount = 6
	f.engine.mu.Unlock()
	if err := f.teams.ExportFinished(onLink(t, teamB), "run-1", 1, 6, func(Exported) error { return nil }, never); err == nil || asked != 0 || len(e.poweredOff) != 0 {
		t.Fatalf("a finished export of a VM that runs = %v, visit asked %d times, powered off %v", err, asked, e.poweredOff)
	}
	// A create that begins once the VM's lock is held is seen before
	// anything is done, and the caller is not asked.
	s, _, err := f.teams.team(onLink(t, teamA))
	if err != nil {
		t.Fatal(err)
	}
	making := func(set bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if set {
			s.making["run-1"] = true
			return
		}
		delete(s.making, "run-1")
	}
	e.before = func() { making(true) }
	if err = f.teams.ExportFinished(onLink(t, teamA), "run-1", 1, 4, allowed, never); err == nil || asked != 0 || allows != 0 || len(e.poweredOff) != 0 {
		t.Fatalf("a finished export beside a create = %v, allow asked %d times, visit %d, powered off %v", err, allows, asked, e.poweredOff)
	}
	e.before = nil
	making(false)

	before := f.engine.called()
	var seen, shown Exported
	if err = f.teams.ExportFinished(onLink(t, teamA), "run-1", 1, 4, func(x Exported) error {
		shown = x
		if len(e.poweredOff) != 0 {
			t.Error("the VM was powered off before its caller allowed it")
		}
		return nil
	}, func(x Exported) error {
		seen = x
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.poweredOff, []string{keyA}) || !seen.Stopped || seen.Wake != 4 || !slices.Equal(seen.Checkouts, []string{"run-1", "another-key"}) ||
		shown.Instance != seen.Instance || shown.Wake != 4 || shown.State != nil || !slices.Equal(shown.Checkouts, seen.Checkouts) {
		t.Fatalf("powered off %v, allow saw %+v and visit %+v", e.poweredOff, shown, seen)
	}
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("the export made a call of its own on the engine: %v", after[len(before):])
	}
	// Team B's VM of the same session ID runs on.
	if vms := f.list(teamB); len(vms) != 1 {
		t.Fatalf("team B's VMs after team A's export: %v", vms)
	}
	// The release that follows takes the VM that is down.
	if err = f.teams.Release(onLink(t, teamA), "run-1", 1, func(h Held) (string, error) {
		if h.Instance != seen.Instance || h.Wake != seen.Wake {
			t.Errorf("the release read %+v, the export %+v", h, seen.Held)
		}
		return markA, nil
	}); err != nil {
		t.Fatal(err)
	}
}

type quiescingEngine struct{ *exportingEngine }

func (e quiescingEngine) ExportQuiesced(_ context.Context, key string, wake uint64, allow func(vm.Held) error, visit func(vm.Exported) error) error {
	_, out, err := e.read(key)
	if err != nil {
		return err
	}
	if out.Wake != wake {
		return errors.New("different wake")
	}
	if e.before != nil {
		e.before()
	}
	if err := allow(out.Held); err != nil {
		return err
	}
	out.Stopped, out.Clean = true, true
	e.poweredOff = append(e.poweredOff, key)
	return visit(out)
}

func TestExportQuiescedByTeam(t *testing.T) {
	f, e := newExportFixture(t)
	f.start(teamA, "image/a:1")
	f.start(teamB, "image/b:1")
	e.mu.Lock()
	e.vms[keyA].WakeCount = 4
	e.mu.Unlock()
	ctx := onLink(t, teamA)
	allows, visits := 0, 0
	allow := func(out Exported) error {
		allows++
		if out.Stopped || out.Wake != 4 || out.State != nil || out.Checkouts[0] != "run-1" {
			t.Fatal(out)
		}
		return nil
	}
	visit := func(out Exported) error {
		visits++
		if !out.Stopped || !out.Clean || out.Wake != 4 || out.Checkouts[0] != "run-1" {
			t.Fatal(out)
		}
		return nil
	}
	if err := f.teams.ExportQuiesced(ctx, "run-1", 1, 4, allow, visit); err == nil {
		t.Fatal("unexpected engine")
	}
	f.over(quiescingEngine{e}, nil)
	for _, gen := range []int64{0, 2} {
		if err := f.teams.ExportQuiesced(ctx, "run-1", gen, 4, allow, visit); err == nil {
			t.Fatal(gen)
		}
	}
	if err := f.teams.ExportQuiesced(onLink(t, teamB), "run-1", 1, 4, allow, visit); err == nil {
		t.Fatal("unexpected wake")
	}
	s, _, err := f.teams.team(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.before = func() { s.mu.Lock(); defer s.mu.Unlock(); s.making["run-1"] = true }
	if err := f.teams.ExportQuiesced(ctx, "run-1", 1, 4, allow, visit); err == nil || allows != 0 || visits != 0 {
		t.Fatal(err, allows, visits)
	}
	s.mu.Lock()
	delete(s.making, "run-1")
	s.mu.Unlock()
	e.before = nil
	if err := f.teams.ExportQuiesced(ctx, "run-1", 1, 4, allow, visit); err != nil || allows != 1 || visits != 1 || !slices.Equal(e.poweredOff, []string{keyA}) {
		t.Fatal(err, allows, visits)
	}
}
