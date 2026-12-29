package hostvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	keyA = "taaaaaaaaaaaa-run-1"
	keyB = "tbbbbbbbbbbbb-run-1"
)

// The mark of each removal the tests make: what a caller derives from the
// one operation it carries out.
var (
	markA = strings.Repeat("a", 64)
	markB = strings.Repeat("b", 64)
)

// releasingEngine is the fake engine with vm.Host's removal of a stopped
// VM: remains is the mark of each removal it began and did not end.
type releasingEngine struct {
	*fakeEngine
	remains map[string]string
	// ids names each VM this engine has read, by the VM itself: a later
	// VM under the same key is another.
	ids map[*vm.VM]string
	// cutAtMark, when set, ends a removal once its mark is in the VM's
	// folder, with the VM whole. cut ends it once the VM is gone and
	// before anything else is.
	cutAtMark, cut error
}

func (e *releasingEngine) Release(_ context.Context, key string, decide func(vm.Held) (string, error), marked, gone func() error) error {
	e.mu.Lock()
	v, begun := e.vms[key], e.remains[key] != ""
	if v != nil && e.ids[v] == "" {
		e.ids[v] = fmt.Sprintf("instance-%d", len(e.ids)+1)
	}
	instance := e.ids[v]
	e.mu.Unlock()
	switch {
	case begun:
		return vm.ErrReleaseBegun
	case v == nil:
		return fmt.Errorf("no VM: %w", runtime.ErrNotFound)
	case v.UnitActive && !v.Exited:
		return errors.New("the VM is running")
	}
	held := vm.Held{Instance: instance, Booted: v.Booted, Stopped: v.Exited, Wake: v.WakeCount, Checkouts: []string{key, "another-key"}}
	mark, err := decide(held)
	if err == nil && mark == "" {
		err = errors.New("no mark")
	}
	if err != nil {
		return err
	}
	// The mark is in the VM's folder first, and the VM is still whole.
	e.mu.Lock()
	e.remains[key] = mark
	e.mu.Unlock()
	if e.cutAtMark != nil {
		return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, e.cutAtMark)
	}
	if err = marked(); err != nil {
		return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, err)
	}
	e.mu.Lock()
	delete(e.vms, key)
	e.mu.Unlock()
	if e.cut != nil {
		return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, e.cut)
	}
	return e.end(key, gone)
}

func (e *releasingEngine) FinishRelease(_ context.Context, key, mark string, marked, gone func() error) error {
	e.mu.Lock()
	began, whole := e.remains[key], e.vms[key] != nil
	e.mu.Unlock()
	switch {
	case mark == "", began != "" && began != mark, began == "" && whole:
		return errors.New("not the VM whose removal began")
	case began == mark:
		if err := marked(); err != nil {
			return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, err)
		}
		e.mu.Lock()
		delete(e.vms, key)
		e.mu.Unlock()
	}
	return e.end(key, gone)
}

func (e *releasingEngine) end(key string, gone func() error) error {
	if err := gone(); err != nil {
		return fmt.Errorf("%w: %w", vm.ErrReleaseBegun, err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.remains, key)
	return nil
}

// droppingDisks holds disks for whatever was marked, and binds none.
// markErr and dropErr, when set, fail every Mark and Drop.
type droppingDisks struct {
	mu      sync.Mutex
	marked  map[string]string
	dropped []string
	markErr error
	dropErr error
}

func (d *droppingDisks) Bound(context.Context, Binding) (Bound, error) {
	return Bound{}, errors.New("no disks are bound")
}

func diskName(team teamkey.Key, run string, generation int64) string {
	return fmt.Sprintf("%s/%s/%d", team, run, generation)
}

func (d *droppingDisks) Mark(_ context.Context, team teamkey.Key, run string, generation int64, mark string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	// A mark that failed may have been written all the same.
	d.marked[diskName(team, run, generation)] = mark
	return d.markErr
}

func (d *droppingDisks) Drop(_ context.Context, team teamkey.Key, run string, generation int64, mark string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	name := diskName(team, run, generation)
	marked, held := d.marked[name]
	switch {
	case d.dropErr != nil:
		return d.dropErr
	case !held:
		return nil
	case marked != mark:
		return errors.New("the disks are tied to another removal")
	}
	delete(d.marked, name)
	d.dropped = append(d.dropped, name)
	return nil
}

// bindingOnly is a Disks that removes none.
type bindingOnly struct{}

func (bindingOnly) Bound(context.Context, Binding) (Bound, error) {
	return Bound{}, errors.New("no disks are bound")
}

// over opens the machine again, as a restart does, with engine and disks.
func (f *teamsFixture) over(engine Engine, disks Disks) {
	_ = f.teams.Close()
	f.teams = NewTeams(engine, f.egress, f.holds, func() scheduler.MachineStatus { return roomy }, f.dir, linkIdentity, f.enter)
	if disks != nil {
		f.teams.BindDisks(disks)
	}
	f.t.Cleanup(func() { _ = f.teams.Close() })
}

func newReleaseFixture(t *testing.T) (*teamsFixture, *releasingEngine, *droppingDisks) {
	f := newTeamsFixture(t)
	e := &releasingEngine{fakeEngine: f.engine, remains: map[string]string{}, ids: map[*vm.VM]string{}}
	d := &droppingDisks{marked: map[string]string{}}
	f.over(e, d)
	return f, e, d
}

func (f *teamsFixture) hostDir(team teamkey.Key) string {
	return filepath.Join(f.dir, "teams", team.String(), "host")
}

// recorded is team's generations as the file holds them.
func (f *teamsFixture) recorded(team teamkey.Key) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.hostDir(team), "generations.json"))
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// stopped starts run-1 for team and stops its guest, at wake 4.
func (f *teamsFixture) stopped(team teamkey.Key) {
	f.t.Helper()
	f.start(team, "image:1")
	if stopped := f.call(team, &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Op: "stop", Generation: 1, Seq: 4}); stopped.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("stop = %v", stopped)
	}
	f.engine.mu.Lock()
	defer f.engine.mu.Unlock()
	f.engine.vms[team.String()+"-run-1"].WakeCount = 4
}

// again starts run-1 for team at generation, with an egress list of that
// generation.
func (f *teamsFixture) again(team teamkey.Key, generation int64) {
	f.t.Helper()
	admitted := f.call(team, &hostpb.CallRequest{OpId: "op-again-admit", RunId: "run-1", Op: "admit", Generation: generation, Seq: 1})
	if admitted.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("admit of generation %d = %v", generation, admitted)
	}
	spec := hostSpec("run-1")
	spec.EgressList.Generation, spec.EgressList.Version = generation, 7
	if created := f.call(team, &hostpb.CallRequest{OpId: "op-again-create", RunId: "run-1", Op: "create", Generation: generation, Seq: 2, Spec: spec, Reservation: admitted.GetReservation()}); created.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("create of generation %d = %v", generation, created)
	}
	if booted := f.call(team, &hostpb.CallRequest{OpId: "op-again-boot", RunId: "run-1", Op: "boot", Generation: generation, Seq: 3}); booted.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("boot of generation %d = %v", generation, booted)
	}
}

// whole fails the test unless team's run-1 is as it was made at
// generation, with its list at version and its record.
func (f *teamsFixture) whole(team teamkey.Key, generation, version int64, when string) {
	f.t.Helper()
	key := team.String() + "-run-1"
	vms := f.list(team)
	if len(vms) != 1 || vms[0].GetGeneration() != generation || f.egress.lists[key].GetVersion() != version || f.recorded(team) != fmt.Sprintf(`{"run-1":%d}`, generation) {
		f.t.Fatalf("%s: team %s has %v, list %v, recorded %s", when, team, vms, f.egress.lists[key], f.recorded(team))
	}
}

func TestReleaseRemovesOneGenerationOfOneTeamAndLeavesItsSuccessor(t *testing.T) {
	f, _, d := newReleaseFixture(t)
	f.stopped(teamA)
	f.start(teamB, "image/b:1")
	asked := 0
	var seen Held
	let := func(h Held) (string, error) {
		asked++
		seen = h
		return markA, nil
	}

	if err := f.teams.Release(onLink(t, teamA), "run-1", 2, let); err == nil || errors.Is(err, ErrBegun) || asked != 0 {
		t.Fatalf("a release of generation 2 = %v, decide asked %d times", err, asked)
	}
	if err := f.teams.Release(onLink(t, teamB), "run-1", 1, let); err == nil || errors.Is(err, ErrBegun) || asked != 0 {
		t.Fatalf("a release of a running VM = %v, decide asked %d times", err, asked)
	}
	kept := errors.New("the receipts do not cover it")
	var first string
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, func(h Held) (string, error) {
		first = h.Instance
		return markA, kept
	}); !errors.Is(err, kept) || errors.Is(err, ErrBegun) {
		t.Fatalf("a release decide refused = %v", err)
	}
	for _, none := range []string{"", "not a mark"} {
		if err := f.teams.Release(onLink(t, teamA), "run-1", 1, func(Held) (string, error) { return none, nil }); err == nil || errors.Is(err, ErrBegun) {
			t.Fatalf("a release with the mark %q = %v", none, err)
		}
	}
	// Nothing was let go on: no removal is recorded, and no disk marked.
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err == nil || len(d.marked) != 0 {
		t.Fatalf("a finish of a removal that never began = %v, disks marked %v", err, d.marked)
	}
	f.whole(teamA, 1, 3, "after every refused release")

	before := f.engine.called()
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || seen.Instance == "" || seen.Instance != first || !seen.Booted || !seen.Stopped || seen.Wake != 4 || !slices.Equal(seen.Checkouts, []string{"run-1", "another-key"}) {
		t.Fatalf("decide was asked %d times and saw %+v, after instance %q", asked, seen, first)
	}
	gone := func(when string) {
		t.Helper()
		if _, err := f.engine.State(t.Context(), keyA); err == nil || f.egress.has(keyA) || f.recorded(teamA) != `{}` || !slices.Equal(d.dropped, []string{"taaaaaaaaaaaa/run-1/1"}) {
			t.Fatalf("%s: VM read %v, list kept %v, recorded %s, disks dropped %v", when, err, f.egress.has(keyA), f.recorded(teamA), d.dropped)
		}
	}
	gone("after the release")
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("the release started, stopped or destroyed something: %v", after[len(before):])
	}
	if _, err := f.teams.Egress(onLink(t, teamA), &hostpb.EgressRequest{RunId: "run-1", Generation: 1, Version: 9}); err == nil {
		t.Fatal("an egress list was taken for the released generation")
	}
	if made, err := f.teams.Made(onLink(t, teamA), "run-1"); err != nil || made != 0 {
		t.Fatalf("Made = %d, %v", made, err)
	}
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	gone("after a repeated finish")

	// The same machine takes the session again at a later generation. The
	// removal of generation 1 is recorded as ended and names nothing of
	// it, and the VM under the same names is another instance.
	f.again(teamA, 2)
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
		t.Fatalf("a finish of the ended removal of generation 1 with generation 2 here = %v", err)
	}
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 2, markA); err == nil {
		t.Fatal("the mark of generation 1's removal finished a VM of generation 2 that no release began on")
	}
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); err == nil || asked != 1 {
		t.Fatalf("a release of generation 1 with generation 2 here = %v, decide asked %d times", err, asked)
	}
	f.whole(teamA, 2, 7, "after calls for generation 1")
	if stopped := f.call(teamA, &hostpb.CallRequest{OpId: "op-again-stop", RunId: "run-1", Op: "stop", Generation: 2, Seq: 4}); stopped.GetStatus() != hostcall.StatusDone {
		t.Fatalf("stop = %v", stopped)
	}
	if err := f.teams.Release(onLink(t, teamA), "run-1", 2, func(h Held) (string, error) {
		if h.Instance == "" || h.Instance == first {
			t.Errorf("the VM of generation 2 has the instance %q of generation 1's, %q", h.Instance, first)
		}
		return markB, kept
	}); !errors.Is(err, kept) {
		t.Fatalf("a refused release of generation 2 = %v", err)
	}
	f.whole(teamA, 2, 7, "after a refused release of generation 2")
	f.whole(teamB, 1, 3, "after team A's release")
}

func TestAReleaseCutShortIsFinishedByItsMarkAlone(t *testing.T) {
	f, e, d := newReleaseFixture(t)
	f.stopped(teamA)
	f.stopped(teamB)
	var instances []string
	let := func(h Held) (string, error) {
		instances = append(instances, h.Instance)
		return markA, nil
	}

	// Cut after the caller kept its decision and before anything was
	// marked: the VM is whole, no finish acts on it, and the release asks
	// again, of the same instance.
	d.markErr = errors.New("the machine stopped")
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); !errors.Is(err, d.markErr) || errors.Is(err, ErrBegun) {
		t.Fatalf("a release cut before its mark = %v", err)
	}
	d.markErr = nil
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err == nil {
		t.Fatal("a finish was taken for a whole VM that holds no mark")
	}
	f.whole(teamA, 1, 3, "after a release cut before its mark")
	if d.marked["taaaaaaaaaaaa/run-1/1"] != markA {
		t.Fatalf("the mark that failed was not written: %v", d.marked)
	}

	e.cut = errors.New("the machine stopped")
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); !errors.Is(err, ErrBegun) {
		t.Fatalf("a release cut short = %v", err)
	}
	e.cut = nil
	if len(instances) != 2 || instances[0] == "" || instances[0] != instances[1] {
		t.Fatalf("decide saw the instances %q of one VM", instances)
	}
	if !f.egress.has(keyA) || f.recorded(teamA) != `{"run-1":1}` || len(d.dropped) != 0 {
		t.Fatalf("a release cut short forgot the generation: list kept %v, recorded %s, dropped %v", f.egress.has(keyA), f.recorded(teamA), d.dropped)
	}
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); !errors.Is(err, ErrBegun) || len(instances) != 2 {
		t.Fatalf("a release over a removal that has begun = %v, decide asked %d times", err, len(instances))
	}
	for _, other := range []string{"", markB} {
		if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, other); err == nil || f.recorded(teamA) != `{"run-1":1}` || len(d.dropped) != 0 {
			t.Fatalf("a finish as %q = %v, recorded %s, dropped %v", other, err, f.recorded(teamA), d.dropped)
		}
	}

	// The VM is gone and its removal has not ended: the session still has
	// that generation here, so nothing makes it another VM, and there is
	// no VM to reach.
	unended := func(when string) {
		t.Helper()
		if made, err := f.teams.Made(onLink(t, teamA), "run-1"); err != nil || made != 1 {
			t.Fatalf("%s: Made = %d, %v; want 1", when, made, err)
		}
		if key, err := f.teams.VMKey(onLink(t, teamA), "run-1", 1); err == nil {
			t.Fatalf("%s: VMKey = %q for a VM that is gone", when, key)
		}
	}
	unended("after a release cut short")

	// The machine restarts: its lists are gone, its records are not.
	f.egress.Remove(keyA)
	f.over(e, d)
	unended("after a restart")
	if err := f.teams.Finish(onLink(t, teamB), "run-1", 1, markA); err == nil {
		t.Fatal("team B finished team A's removal on its own VM")
	}
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	if f.recorded(teamA) != `{}` || !slices.Equal(d.dropped, []string{"taaaaaaaaaaaa/run-1/1"}) {
		t.Fatalf("after the finish: recorded %s, dropped %v", f.recorded(teamA), d.dropped)
	}
	if made, err := f.teams.Made(onLink(t, teamA), "run-1"); err != nil || made != 0 {
		t.Fatalf("after the finish: Made = %d, %v; want 0", made, err)
	}
	f.again(teamA, 2)
	f.whole(teamB, 1, 3, "after team A's removal")

	// After another restart the ended removal is still the one recorded,
	// and finishing it again touches nothing of its successor.
	f.over(e, d)
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	f.whole(teamA, 2, 7, "after the session came back")

	// Team B's caller decided, and the machine stopped before the mark was
	// in place. The VM then went by another hand: that is no removal of
	// this mark, and absence alone finishes nothing.
	d.markErr = errors.New("the machine stopped")
	letB := func(Held) (string, error) { return markB, nil }
	if err := f.teams.Release(onLink(t, teamB), "run-1", 1, letB); !errors.Is(err, d.markErr) || errors.Is(err, ErrBegun) {
		t.Fatalf("team B's release cut before its mark = %v", err)
	}
	d.markErr = nil
	e.mu.Lock()
	delete(e.vms, keyB)
	e.mu.Unlock()
	if err := f.teams.Release(onLink(t, teamB), "run-1", 1, letB); err == nil || errors.Is(err, ErrBegun) {
		t.Fatalf("a release of a VM that went before its mark = %v", err)
	}
	if err := f.teams.Finish(onLink(t, teamB), "run-1", 1, markB); err == nil {
		t.Fatal("a removal whose mark was never in place was finished from absence")
	}
	if !f.egress.has(keyB) || f.recorded(teamB) != `{"run-1":1}` || d.marked["tbbbbbbbbbbbb/run-1/1"] != markB {
		t.Fatalf("a removal with no mark was finished: list kept %v, recorded %s, disks marked %v", f.egress.has(keyB), f.recorded(teamB), d.marked)
	}
}

// The machine stops with the mark in the VM's folder and before its own
// record says so: the folder's mark is the proof, and the finish goes on.
func TestAMarkedVMIsFinishedThoughTheMachinesRecordWasCutShort(t *testing.T) {
	f, e, d := newReleaseFixture(t)
	f.stopped(teamA)
	asked := 0
	let := func(Held) (string, error) {
		asked++
		return markA, nil
	}
	e.cutAtMark = errors.New("the machine stopped")
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); !errors.Is(err, ErrBegun) {
		t.Fatalf("a release cut at its mark = %v", err)
	}
	e.cutAtMark = nil
	f.whole(teamA, 1, 3, "after a release cut at its mark")
	f.over(e, d)
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); !errors.Is(err, ErrBegun) || asked != 1 {
		t.Fatalf("a release of a marked VM = %v, decide asked %d times", err, asked)
	}
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markB); err == nil {
		t.Fatal("a finish with another mark was taken")
	}
	f.whole(teamA, 1, 3, "after a finish with another mark")
	for range 2 {
		if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.engine.State(t.Context(), keyA); err == nil || f.egress.has(keyA) || f.recorded(teamA) != `{}` || !slices.Equal(d.dropped, []string{"taaaaaaaaaaaa/run-1/1"}) {
		t.Fatalf("after the finish: VM read %v, list kept %v, recorded %s, dropped %v", err, f.egress.has(keyA), f.recorded(teamA), d.dropped)
	}
}

func TestAReleaseKeepsWhatItCannotForgetOrDrop(t *testing.T) {
	f, _, d := newReleaseFixture(t)
	f.stopped(teamA)
	let := func(Held) (string, error) { return markA, nil }
	d.dropErr = errors.New("the disk is busy")
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); !errors.Is(err, ErrBegun) || !errors.Is(err, d.dropErr) {
		t.Fatalf("a release whose disks stay = %v", err)
	}
	if !f.egress.has(keyA) || f.recorded(teamA) != `{"run-1":1}` {
		t.Fatalf("the generation was forgotten with its disks still here: list kept %v, recorded %s", f.egress.has(keyA), f.recorded(teamA))
	}
	d.dropErr = nil
	// Another mark is not this removal's.
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markB); err == nil || len(d.dropped) != 0 || f.recorded(teamA) != `{"run-1":1}` {
		t.Fatalf("a finish with another mark = %v, dropped %v, recorded %s", err, d.dropped, f.recorded(teamA))
	}

	// A directory where the record's file goes: it cannot be replaced.
	file := filepath.Join(f.hostDir(teamA), "generations.json")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(file, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); !errors.Is(err, ErrBegun) {
		t.Fatalf("a finish that cannot record what it forgot = %v", err)
	}
	// The generation is still the one an egress list is taken for.
	if _, err := f.teams.Egress(onLink(t, teamA), &hostpb.EgressRequest{RunId: "run-1", Generation: 1, Version: 4}); err != nil || !f.egress.has(keyA) {
		t.Fatalf("the generation went though its record could not be written: %v", err)
	}
	if err := os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
			t.Fatal(err)
		}
	}
	if f.egress.has(keyA) || f.recorded(teamA) != `{}` || len(d.dropped) != 1 {
		t.Fatalf("after the second finish: list kept %v, recorded %s, dropped %v", f.egress.has(keyA), f.recorded(teamA), d.dropped)
	}
}

func TestReleaseRefusesWhatItCannotNameOrRemoveWhole(t *testing.T) {
	f, e, _ := newReleaseFixture(t)
	asked := 0
	let := func(Held) (string, error) {
		asked++
		return markA, nil
	}
	for _, c := range []struct {
		run        string
		generation int64
	}{{"run-1", 0}, {"run-1", -1}, {"not-a-run", 1}, {"run-" + strings.Repeat("a", 58), 1}} {
		if f.teams.Release(onLink(t, teamA), c.run, c.generation, let) == nil || f.teams.Finish(onLink(t, teamA), c.run, c.generation, markA) == nil {
			t.Fatalf("a removal of %q generation %d was taken", c.run, c.generation)
		}
	}
	if f.teams.Release(t.Context(), "run-1", 1, let) == nil || f.teams.Finish(t.Context(), "run-1", 1, markA) == nil {
		t.Fatal("a removal on no checked link was taken")
	}

	// Neither is a removal on a machine that cannot remove the disks, or
	// the VM, whole.
	f.over(e, bindingOnly{})
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); err == nil || errors.Is(err, ErrBegun) {
		t.Fatalf("a release on a machine that drops no disks = %v", err)
	}
	f.over(f.engine, nil)
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); err == nil || errors.Is(err, ErrBegun) {
		t.Fatalf("a release on an engine that removes no VM whole = %v", err)
	}
	f.over(e, nil)

	// A VM that is being made is not one to remove.
	admitted := f.call(teamA, &hostpb.CallRequest{OpId: "op-admit", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1})
	f.engine.creating = make(chan struct{})
	created := make(chan *hostpb.CallReply, 1)
	go func() {
		reply, _ := f.teams.Call(onLink(t, teamA), &hostpb.CallRequest{OpId: "op-create", RunId: "run-1", Op: "create", Generation: 1, Seq: 2, Spec: hostSpec("run-1"), Reservation: admitted.GetReservation()})
		created <- reply
	}()
	<-f.engine.creating
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, let); err == nil || errors.Is(err, ErrBegun) {
		t.Fatalf("a release of a VM that is being made = %v", err)
	}
	f.engine.creating <- struct{}{}
	if reply := <-created; reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", reply)
	}
	f.engine.creating = nil
	if asked != 0 {
		t.Fatalf("decide was asked %d times", asked)
	}
	f.whole(teamA, 1, 3, "after every refused removal")

	// A VM that never started gives back the room its create held.
	const start = keyA + "/1"
	if f.teams.budget.byRun[start] == nil {
		t.Fatal("the create holds no room to give back")
	}
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, func(h Held) (string, error) {
		if h.Booted || h.Stopped {
			t.Errorf("a VM that never started was read as %+v", h)
		}
		return markA, nil
	}); err != nil {
		t.Fatal(err)
	}
	if f.teams.budget.byRun[start] != nil || f.recorded(teamA) != `{}` {
		t.Fatalf("the room of the removed start is still held, recorded %s", f.recorded(teamA))
	}
}

// A later create that recorded its generation and made no VM keeps its
// record when the removal before it is finished.
func TestFinishLeavesALaterGenerationsRecord(t *testing.T) {
	f, e, d := newReleaseFixture(t)
	f.stopped(teamA)
	e.cut = errors.New("the machine stopped")
	if err := f.teams.Release(onLink(t, teamA), "run-1", 1, func(Held) (string, error) { return markA, nil }); !errors.Is(err, ErrBegun) {
		t.Fatalf("a release cut short = %v", err)
	}
	e.cut = nil
	admitted := f.call(teamA, &hostpb.CallRequest{OpId: "op-2-admit", RunId: "run-1", Op: "admit", Generation: 2, Seq: 1})
	spec := hostSpec("run-1")
	spec.EgressList.Generation = 2
	f.engine.mu.Lock()
	f.engine.createErr = errors.New("the image is not here")
	f.engine.mu.Unlock()
	if created := f.call(teamA, &hostpb.CallRequest{OpId: "op-2-create", RunId: "run-1", Op: "create", Generation: 2, Seq: 2, Spec: spec, Reservation: admitted.GetReservation()}); created.GetStatus() == hostcall.StatusDone {
		t.Fatalf("create = %v", created)
	}
	if f.recorded(teamA) != `{"run-1":2}` {
		t.Fatalf("a create that made no VM recorded %s", f.recorded(teamA))
	}
	if err := f.teams.Finish(onLink(t, teamA), "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	if f.recorded(teamA) != `{"run-1":2}` || !slices.Equal(d.dropped, []string{"taaaaaaaaaaaa/run-1/1"}) {
		t.Fatalf("after the finish of generation 1: recorded %s, dropped %v", f.recorded(teamA), d.dropped)
	}
}
