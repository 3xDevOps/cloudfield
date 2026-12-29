package teamlimit

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// fakeTeam is a slice and the VMs in it. Stopping a VM frees its memory.
type fakeTeam struct {
	absent           bool
	stateErr, useErr error
	listErr, actErr  error
	vms              []teamslice.VM
	// extra is memory of the slice no listed VM accounts for.
	extra uint64
	acts  []string
	// inAct and inList, when set, run inside every Stop and Freeze and
	// every List.
	inAct, inList func()
	// freezeErr is what Freeze returns for a VM, by its ID.
	freezeErr map[string]error
	// lists is the team key of every List.
	lists []teamkey.Key
}

func (f *fakeTeam) State(teamkey.Key) (teamslice.State, error) {
	return teamslice.State{Exists: !f.absent}, f.stateErr
}

func (f *fakeTeam) Usage(teamkey.Key) (teamslice.Usage, error) {
	used := f.extra
	for _, v := range f.vms {
		used += v.MemoryBytes
	}
	return teamslice.Usage{MemoryBytes: used}, f.useErr
}

func (f *fakeTeam) List(_ context.Context, key teamkey.Key) ([]teamslice.VM, error) {
	f.lists = append(f.lists, key)
	if f.inList != nil {
		f.inList()
	}
	return slices.Clone(f.vms), f.listErr
}

func (f *fakeTeam) Stop(_ context.Context, key teamkey.Key, vm teamslice.VM) error {
	if f.inAct != nil {
		f.inAct()
	}
	if f.actErr != nil {
		return f.actErr
	}
	f.acts = append(f.acts, "stop "+string(key)+" "+vm.ID)
	f.vms = slices.DeleteFunc(f.vms, func(v teamslice.VM) bool { return v.ID == vm.ID })
	return nil
}

func (f *fakeTeam) Freeze(_ context.Context, key teamkey.Key, vm teamslice.VM) error {
	if f.inAct != nil {
		f.inAct()
	}
	if f.actErr != nil {
		return f.actErr
	}
	if err := f.freezeErr[vm.ID]; err != nil {
		return err
	}
	f.acts = append(f.acts, "freeze "+string(key)+" "+vm.ID)
	return nil
}

func (f *fakeTeam) Thaw(_ context.Context, key teamkey.Key, id string) error {
	if f.actErr != nil {
		return f.actErr
	}
	// The runtime refuses a VM that is gone.
	if !slices.ContainsFunc(f.vms, func(v teamslice.VM) bool { return v.Team == key && v.ID == id }) {
		f.acts = append(f.acts, "refused thaw "+string(key)+" "+id)
		return errors.New("no such VM")
	}
	f.acts = append(f.acts, "thaw "+string(key)+" "+id)
	return nil
}

func (f *fakeTeam) grow(id string, by uint64) {
	for i := range f.vms {
		if f.vms[i].ID == id {
			f.vms[i].MemoryBytes += by
		}
	}
}

const mib = 1 << 20

func newCapGuard(f *fakeTeam) *CapGuard {
	return &CapGuard{Settings: Settings{MemoryCap: true, GuardPercent: 90}, Slice: f, VMs: f}
}

func pending(t *testing.T, err error, what string) {
	t.Helper()
	if !errors.Is(err, ErrPending) {
		t.Fatalf("%s: %v; want an error that is ErrPending", what, err)
	}
}

func TestCheckStopsOnePausedVMACallThenFreezesWhatGrows(t *testing.T) {
	f := &fakeTeam{vms: []teamslice.VM{
		{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 300 * mib},
		{Team: teamA, ID: "quiet", State: teamslice.AwakeQuiet, MemoryBytes: 100 * mib},
		{Team: teamA, ID: "new", State: teamslice.Paused, PausedSince: t0.Add(time.Hour), MemoryBytes: 200 * mib},
		{Team: teamA, ID: "old", State: teamslice.Paused, PausedSince: t0, MemoryBytes: 200 * mib},
		{Team: teamB, ID: "other", State: teamslice.Paused, PausedSince: t0.Add(-time.Hour), MemoryBytes: 1},
	}}
	g := newCapGuard(f)
	ctx := t.Context()
	// 800 MiB held; the line of a 800 MiB cap is 720 MiB.
	const capBytes = 800 * mib
	if err := g.AfterCap(ctx, teamA, capBytes); err != nil || len(f.acts) != 0 {
		t.Fatalf("AfterCap at the line: %v, did %q; want the cap recorded and nothing done", err, f.acts)
	}

	pending(t, g.Check(ctx, teamA), "at the line")
	if got := strings.Join(f.acts, ", "); got != "stop taaaaaaaaaaaa old" {
		t.Fatalf("first call did %q; want only the longest paused VM stopped", got)
	}
	// 600 MiB now: under the line, but only a new reading says so.
	if err := g.Check(ctx, teamA); err != nil {
		t.Fatalf("a reading under the line after the stop: %v", err)
	}
	if len(f.acts) != 1 {
		t.Fatalf("a call under the line did %q", f.acts[1:])
	}

	f.grow("work", 150*mib)
	pending(t, g.Check(ctx, teamA), "at the line again")
	f.grow("work", 200*mib)
	pending(t, g.Check(ctx, teamA), "no paused VM left")
	pending(t, g.Check(ctx, teamA), "frozen and still over")
	want := "stop taaaaaaaaaaaa old, stop taaaaaaaaaaaa new, freeze taaaaaaaaaaaa work"
	if got := strings.Join(f.acts, ", "); got != want {
		t.Fatalf("the guard did %q; want %q", got, want)
	}

	f.vms = slices.DeleteFunc(f.vms, func(v teamslice.VM) bool { return v.ID == "quiet" })
	if err := g.Check(ctx, teamA); err != nil {
		t.Fatalf("under the line once memory was freed: %v", err)
	}
	if got := f.acts[len(f.acts)-1]; got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("under the line the guard did %q last; want the frozen VM thawed", got)
	}
}

// frozenTeam is a team whose one working VM the guard froze under a cap of
// 800 MiB, with the guard that did it.
func frozenTeam(t *testing.T) (*fakeTeam, *CapGuard) {
	t.Helper()
	f := &fakeTeam{vms: []teamslice.VM{{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 700 * mib}}}
	g := newCapGuard(f)
	if err := g.AfterCap(t.Context(), teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	f.grow("work", 50*mib)
	pending(t, g.Check(t.Context(), teamA), "the check that freezes")
	if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa work" {
		t.Fatalf("the guard did %q; want the VM frozen", got)
	}
	f.acts = nil
	return f, g
}

func TestAFrozenVMThawsOnlyAfterTheCapIsLifted(t *testing.T) {
	for name, settings := range map[string]Settings{
		"cap of 0":         {MemoryCap: true, GuardPercent: 90},
		"cap switched off": {},
	} {
		f, g := frozenTeam(t)
		g.Settings = settings
		if err := g.BeforeCap(t.Context(), teamA, 0); err != nil || len(f.acts) != 0 {
			t.Fatalf("%s: BeforeCap: %v, did %q; want nil and no thaw while the old cap is on the slice", name, err, f.acts)
		}
		// The timer runs before the apply, or after one that failed.
		pending(t, g.Check(t.Context(), teamA), name+": a check while the old cap is on the slice")
		if len(f.acts) != 0 {
			t.Fatalf("%s: a check before the apply did %q; want the VM left frozen", name, f.acts)
		}
		if err := g.AfterCap(t.Context(), teamA, 0); err != nil {
			t.Fatalf("%s: AfterCap: %v", name, err)
		}
		if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa work" {
			t.Fatalf("%s: AfterCap did %q; want the frozen VM thawed", name, got)
		}
		if err := g.Check(t.Context(), teamA); err != nil || len(f.acts) != 1 {
			t.Fatalf("%s: a check with no cap: %v, did %q", name, err, f.acts)
		}
	}
}

func TestLiftingTheCapThawsTheFrozenVMsThatAreLeft(t *testing.T) {
	for name, settings := range map[string]Settings{
		"cap of 0":         {MemoryCap: true, GuardPercent: 90},
		"cap switched off": {},
	} {
		f, g := growingTeam(t)
		ctx := t.Context()
		pending(t, g.Check(ctx, teamA), name+": the check that freezes")
		if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa work, freeze taaaaaaaaaaaa more" {
			t.Fatalf("%s: the guard did %q; want both VMs frozen", name, got)
		}
		// One frozen VM is deleted before any other reading.
		f.vms = slices.DeleteFunc(f.vms, func(v teamslice.VM) bool { return v.ID == "work" })
		// A VM with the same ID in another team is not the missing VM.
		f.vms = append(f.vms, teamslice.VM{Team: teamB, ID: "work", State: teamslice.AwakeWorking})
		f.acts, f.lists = nil, nil
		g.Settings = settings
		if err := g.AfterCap(ctx, teamA, 0); err != nil {
			t.Fatalf("%s: AfterCap with one frozen VM gone: %v; want nil", name, err)
		}
		if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa more" {
			t.Fatalf("%s: AfterCap did %q; want only the VM that is left thawed", name, got)
		}
		if !slices.Equal(f.lists, []teamkey.Key{teamA}) {
			t.Fatalf("%s: AfterCap listed the VMs of %q; want one list of the team", name, f.lists)
		}
		// Nothing is frozen now: the timer has nothing to ask the runtime.
		if err := g.Check(ctx, teamA); err != nil || len(f.acts) != 1 || len(f.lists) != 1 {
			t.Fatalf("%s: a check with no cap and nothing frozen: %v, did %q, listed %q", name, err, f.acts, f.lists)
		}
	}
}

func TestLiftingTheCapWaitsOnAListThatFails(t *testing.T) {
	f, g := frozenTeam(t)
	ctx := t.Context()
	boom := errors.New("boom")
	f.listErr = boom
	if err := g.AfterCap(ctx, teamA, 0); !errors.Is(err, ErrPending) || !errors.Is(err, boom) || len(f.acts) != 0 {
		t.Fatalf("AfterCap that cannot list: %v, did %q; want ErrPending that wraps the cause and no thaw", err, f.acts)
	}
	f.listErr = nil
	// The cap was recorded all the same: the timer finishes the thaw.
	if err := g.Check(ctx, teamA); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("the check after a failed list did %q; want the thaw", got)
	}
}

func TestLiftingTheCapOfOneTeamLeavesAnotherFrozen(t *testing.T) {
	f, g := frozenTeam(t)
	ctx := t.Context()
	// 760 MiB: at the line of the other team's cap on its first reading.
	f.vms = append(f.vms, teamslice.VM{Team: teamB, ID: "side", State: teamslice.AwakeWorking, MemoryBytes: 10 * mib})
	if err := g.AfterCap(ctx, teamB, 800*mib); err != nil {
		t.Fatal(err)
	}
	f.grow("side", 10*mib)
	pending(t, g.Check(ctx, teamB), "the other team's check that freezes")
	if got := strings.Join(f.acts, ", "); got != "freeze tbbbbbbbbbbbb side" {
		t.Fatalf("the guard did %q; want the other team's VM frozen", got)
	}
	f.acts, f.lists = nil, nil
	if err := g.AfterCap(ctx, teamA, 0); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("AfterCap did %q; want only the VM of the team whose cap was lifted thawed", got)
	}
	if !slices.Equal(f.lists, []teamkey.Key{teamA}) {
		t.Fatalf("AfterCap listed the VMs of %q; want only the team whose cap was lifted", f.lists)
	}
	pending(t, g.Check(ctx, teamB), "the other team, still at its line")
	if len(f.acts) != 1 {
		t.Fatalf("a check of the other team did %q; want its VM left frozen", f.acts[1:])
	}
}

func TestAGuardWithNoCapAndNothingFrozenListsNoVMs(t *testing.T) {
	for name, settings := range map[string]Settings{
		"cap of 0":         {MemoryCap: true, GuardPercent: 90},
		"cap switched off": {},
	} {
		f := &fakeTeam{vms: []teamslice.VM{{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 700 * mib}}}
		g := &CapGuard{Settings: settings, Slice: f, VMs: f}
		ctx := t.Context()
		if err := errors.Join(g.BeforeCap(ctx, teamA, 0), g.AfterCap(ctx, teamA, 0), g.Check(ctx, teamA)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(f.lists) != 0 || len(f.acts) != 0 {
			t.Fatalf("%s: a guard with no cap listed %q and did %q; want neither", name, f.lists, f.acts)
		}
	}
}

func TestARaisedCapThawsOnlyOnceItIsApplied(t *testing.T) {
	f, g := frozenTeam(t)
	ctx := t.Context()
	// 750 MiB held: over the line of 800 MiB, under that of 2000 MiB.
	if err := g.BeforeCap(ctx, teamA, 2000*mib); err != nil || len(f.acts) != 0 {
		t.Fatalf("BeforeCap for the higher cap: %v, did %q; want nil and no thaw", err, f.acts)
	}
	// The apply fails: nobody calls AfterCap, and the old cap stands.
	pending(t, g.Check(ctx, teamA), "a check under the old cap")
	if len(f.acts) != 0 {
		t.Fatalf("after a failed apply the guard did %q; want the VM left frozen", f.acts)
	}
	// The retry.
	if err := g.BeforeCap(ctx, teamA, 2000*mib); err != nil || len(f.acts) != 0 {
		t.Fatalf("BeforeCap again: %v, did %q", err, f.acts)
	}
	if err := g.AfterCap(ctx, teamA, 2000*mib); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("AfterCap did %q; want the frozen VM thawed", got)
	}
}

func TestACheckDoesNotThawWhatALowerCapWaitsFor(t *testing.T) {
	for name, first := range map[string]int64{"from a higher cap": 2000 * mib, "from no cap": 0} {
		f := &fakeTeam{vms: []teamslice.VM{{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 730 * mib}}}
		g := newCapGuard(f)
		ctx := t.Context()
		if err := g.AfterCap(ctx, teamA, first); err != nil {
			t.Fatal(err)
		}
		pending(t, g.BeforeCap(ctx, teamA, 800*mib), name+": the first reading for the lower cap")
		f.grow("work", 50*mib)
		pending(t, g.BeforeCap(ctx, teamA, 800*mib), name+": the lower cap")
		if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa work" {
			t.Fatalf("%s: BeforeCap did %q; want the VM frozen", name, got)
		}
		// The timer runs before the lower cap is on the slice.
		if err := g.Check(ctx, teamA); err != nil || len(f.acts) != 1 {
			t.Fatalf("%s: a check before the apply: %v, did %q; want the VM left frozen", name, err, f.acts[1:])
		}
		// The lower cap is given up: the slice keeps the cap it had.
		if err := g.AfterCap(ctx, teamA, first); err != nil {
			t.Fatal(err)
		}
		if got := f.acts[len(f.acts)-1]; got != "thaw taaaaaaaaaaaa work" {
			t.Fatalf("%s: after the lower cap was given up the guard did %q last; want the thaw", name, got)
		}
	}
}

// growingTeam is a team of two working VMs that both grew over the line of
// its 800 MiB cap since the guard's last reading, with that guard.
func growingTeam(t *testing.T) (*fakeTeam, *CapGuard) {
	t.Helper()
	f := &fakeTeam{vms: []teamslice.VM{
		{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 350 * mib},
		{Team: teamA, ID: "more", State: teamslice.AwakeWorking, MemoryBytes: 350 * mib},
	}}
	g := newCapGuard(f)
	if err := g.AfterCap(t.Context(), teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	f.grow("work", 25*mib)
	f.grow("more", 25*mib)
	return f, g
}

func TestAFreezeThatFailsIsTriedAgain(t *testing.T) {
	f, g := growingTeam(t)
	ctx := t.Context()
	boom := errors.New("boom")
	f.inAct = func() {
		f.inAct = nil
		f.actErr = boom
	}
	if err := g.Check(ctx, teamA); !errors.Is(err, ErrPending) || !errors.Is(err, boom) || len(f.acts) != 0 {
		t.Fatalf("the freeze fails: %v, did %q; want ErrPending that wraps the cause and nothing frozen", err, f.acts)
	}
	f.actErr = nil
	// Neither VM grew since the reading of the failed freeze.
	pending(t, g.Check(ctx, teamA), "the next check, with flat readings")
	want := "freeze taaaaaaaaaaaa work, freeze taaaaaaaaaaaa more"
	if got := strings.Join(f.acts, ", "); got != want {
		t.Fatalf("the check after a failed freeze did %q; want %q", got, want)
	}
	pending(t, g.Check(ctx, teamA), "frozen and still over")
	if len(f.acts) != 2 {
		t.Fatalf("a check with both VMs frozen did %q", f.acts[2:])
	}
}

func TestAFreezeThatKeepsFailingDoesNotHoldUpTheOtherVMs(t *testing.T) {
	f, g := growingTeam(t)
	ctx := t.Context()
	boom := errors.New("boom")
	f.freezeErr = map[string]error{"work": boom}
	for _, tick := range []string{"the first check", "the next check, with the same freeze still failing"} {
		if err := g.Check(ctx, teamA); !errors.Is(err, ErrPending) || !errors.Is(err, boom) {
			t.Fatalf("%s: %v; want ErrPending that wraps the cause", tick, err)
		}
		if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa more" {
			t.Fatalf("%s: the guard did %q; want the other VM that grew frozen, once", tick, got)
		}
	}
	f.freezeErr = nil
	pending(t, g.Check(ctx, teamA), "the check whose freeze works")
	want := "freeze taaaaaaaaaaaa more, freeze taaaaaaaaaaaa work"
	if got := strings.Join(f.acts, ", "); got != want {
		t.Fatalf("the guard did %q; want %q", got, want)
	}
}

func TestACapThatIsRefusedLeavesTheAppliedCapGuarded(t *testing.T) {
	f := &fakeTeam{vms: []teamslice.VM{{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 700 * mib}}}
	g := newCapGuard(f)
	ctx := t.Context()
	if err := g.AfterCap(ctx, teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	g.Settings.GuardPercent = 100
	if err := g.BeforeCap(ctx, teamA, 790*mib); err == nil || errors.Is(err, ErrPending) {
		t.Fatalf("BeforeCap with a guard at 100%%: %v; want an error that is not ErrPending", err)
	}
	g.Settings.GuardPercent = 90
	// 750 MiB: over the 720 MiB line of the cap the slice still has.
	f.grow("work", 50*mib)
	pending(t, g.Check(ctx, teamA), "a check over the applied cap's line after a refused cap")
	if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa work" {
		t.Fatalf("the guard did %q; want the VM that grew frozen", got)
	}
}

func TestAReadingUnderEveryLineForgetsAFreezeThatFailed(t *testing.T) {
	f := &fakeTeam{vms: []teamslice.VM{
		{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 350 * mib},
		{Team: teamA, ID: "more", State: teamslice.AwakeWorking, MemoryBytes: 350 * mib},
	}}
	g := newCapGuard(f)
	ctx := t.Context()
	if err := g.AfterCap(ctx, teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	f.grow("work", 50*mib)
	f.actErr = boom
	if err := g.Check(ctx, teamA); !errors.Is(err, ErrPending) || !errors.Is(err, boom) || len(f.acts) != 0 {
		t.Fatalf("the freeze fails: %v, did %q; want ErrPending that wraps the cause and nothing frozen", err, f.acts)
	}
	f.actErr = nil
	// 700 MiB: under the 720 MiB line of 800 MiB and the 711 MiB line of 790 MiB.
	f.vms[0].MemoryBytes = 350 * mib
	if err := g.BeforeCap(ctx, teamA, 790*mib); err != nil || len(f.acts) != 0 {
		t.Fatalf("BeforeCap under both lines: %v, did %q; want nil and nothing done", err, f.acts)
	}
	// The timer runs before the new cap is on the slice.
	f.grow("more", 50*mib)
	pending(t, g.Check(ctx, teamA), "a check after only the other VM grew")
	if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa more" {
		t.Fatalf("the guard did %q; want only the VM that grew since the reading under both lines frozen", got)
	}
}

func TestACheckDoesNotThawUnderACapPreparedMeanwhile(t *testing.T) {
	f, g := frozenTeam(t)
	ctx := t.Context()
	// 700 MiB: under the line of 800 MiB, over the 666 MiB line of 740 MiB.
	f.vms[0].MemoryBytes = 700 * mib
	var during error
	f.inList = func() {
		f.inList = nil
		during = g.BeforeCap(ctx, teamA, 740*mib)
	}
	pending(t, g.Check(ctx, teamA), "the check the lower cap overtook")
	pending(t, during, "BeforeCap during a check")
	if len(f.acts) != 0 {
		t.Fatalf("a check that read before the lower cap was prepared did %q; want the VM left frozen", f.acts)
	}
	if err := g.Check(ctx, teamA); err != nil || len(f.acts) != 0 {
		t.Fatalf("the next check, over the prepared cap's line: %v, did %q; want the VM left frozen", err, f.acts)
	}
	// The lower cap is given up.
	if err := g.AfterCap(ctx, teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("after the lower cap was given up the guard did %q; want the thaw", got)
	}
}

func TestACheckStopsFreezingWhenTheCapChanges(t *testing.T) {
	f, g := growingTeam(t)
	ctx := t.Context()
	var during error
	f.inAct = func() {
		f.inAct = nil
		during = g.AfterCap(ctx, teamA, 2000*mib)
	}
	pending(t, g.Check(ctx, teamA), "the check the new cap overtook")
	pending(t, during, "AfterCap during a freeze")
	if got := strings.Join(f.acts, ", "); got != "freeze taaaaaaaaaaaa work" {
		t.Fatalf("a check whose cap was raised during its first freeze did %q; want no second freeze", got)
	}
	// 750 MiB is under the line of 2000 MiB.
	if err := g.Check(ctx, teamA); err != nil {
		t.Fatal(err)
	}
	want := "freeze taaaaaaaaaaaa work, thaw taaaaaaaaaaaa work"
	if got := strings.Join(f.acts, ", "); got != want {
		t.Fatalf("the guard did %q; want %q", got, want)
	}
}

func TestAfterCapNeverStopsOrFreezes(t *testing.T) {
	f, g := frozenTeam(t)
	f.vms = append(f.vms,
		teamslice.VM{Team: teamA, ID: "old", State: teamslice.Paused, PausedSince: t0, MemoryBytes: 10 * mib},
		teamslice.VM{Team: teamA, ID: "more", State: teamslice.AwakeWorking, MemoryBytes: 10 * mib})
	if err := g.AfterCap(t.Context(), teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	f.grow("more", 10*mib)
	// 780 MiB: over the line of 820 MiB's cap too.
	if err := g.AfterCap(t.Context(), teamA, 820*mib); err != nil || len(f.acts) != 0 {
		t.Fatalf("AfterCap over the new line: %v, did %q; want nothing done and the VM left frozen", err, f.acts)
	}
	f.listErr = errors.New("boom")
	pending(t, g.AfterCap(t.Context(), teamA, 2000*mib), "AfterCap that cannot list")
	f.listErr = nil
	// The cap was recorded all the same: the timer finishes the thaw.
	if err := g.Check(t.Context(), teamA); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.acts, ", "); got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("the check after a failed AfterCap did %q; want the thaw", got)
	}
}

func TestACheckThatReadUnderAnOlderCapDoesNotAct(t *testing.T) {
	f := &fakeTeam{vms: []teamslice.VM{{Team: teamA, ID: "old", State: teamslice.Paused, PausedSince: t0, MemoryBytes: 790 * mib}}}
	g := newCapGuard(f)
	ctx := t.Context()
	if err := g.AfterCap(ctx, teamA, 800*mib); err != nil {
		t.Fatal(err)
	}
	var during error
	f.inList = func() {
		f.inList = nil
		during = g.AfterCap(ctx, teamA, 2000*mib)
	}
	pending(t, g.Check(ctx, teamA), "the check the new cap overtook")
	pending(t, during, "AfterCap during a check")
	if len(f.acts) != 0 {
		t.Fatalf("a check that read under the old cap did %q; want nothing", f.acts)
	}
	if err := g.Check(ctx, teamA); err != nil || len(f.acts) != 0 {
		t.Fatalf("the next check, under the new cap: %v, did %q", err, f.acts)
	}
}

func TestBeforeCapFreezesNothingOnItsFirstReading(t *testing.T) {
	f := &fakeTeam{vms: []teamslice.VM{{Team: teamA, ID: "work", State: teamslice.AwakeWorking, MemoryBytes: 790 * mib}}}
	g := newCapGuard(f)
	pending(t, g.BeforeCap(t.Context(), teamA, 800*mib), "over on the first reading")
	if len(f.acts) != 0 {
		t.Fatalf("with one reading, so nothing known to grow, the guard did %q", f.acts)
	}
}

func TestBeforeCapLetsACapOntoASliceThatIsNotThereYet(t *testing.T) {
	f := &fakeTeam{absent: true, useErr: errors.New("no such file")}
	if err := newCapGuard(f).BeforeCap(t.Context(), teamA, 800*mib); err != nil {
		t.Fatalf("no slice yet: %v; want nil so the cap can make it", err)
	}
	off := &CapGuard{Settings: Settings{}, Slice: f, VMs: f}
	f.absent, f.extra = false, 1<<40
	if err := off.BeforeCap(t.Context(), teamA, 800*mib); err != nil {
		t.Fatalf("the cap switched off: %v", err)
	}
	if err := newCapGuard(f).BeforeCap(t.Context(), teamA, 0); err != nil {
		t.Fatalf("no cap: %v", err)
	}
}

func TestBeforeCapWaitsOnWhatItCannotReadOrDo(t *testing.T) {
	boom := errors.New("boom")
	over := []teamslice.VM{{Team: teamA, ID: "old", State: teamslice.Paused, PausedSince: t0, MemoryBytes: 790 * mib}}
	for name, f := range map[string]*fakeTeam{
		"the slice's state":   {stateErr: boom},
		"a slice that exists": {useErr: boom},
		"the VM list":         {listErr: boom, extra: 790 * mib},
		"the stop":            {actErr: boom, vms: slices.Clone(over)},
	} {
		err := newCapGuard(f).BeforeCap(t.Context(), teamA, 800*mib)
		if !errors.Is(err, ErrPending) || !errors.Is(err, boom) {
			t.Errorf("%s fails: %v; want ErrPending that wraps the cause", name, err)
		}
		if len(f.acts) != 0 {
			t.Errorf("%s fails: the guard still did %q", name, f.acts)
		}
	}
	if err := newCapGuard(&fakeTeam{}).BeforeCap(t.Context(), "team", 800*mib); err == nil || errors.Is(err, ErrPending) {
		t.Errorf("an invalid key: %v; want an error that is not ErrPending", err)
	}
}

func TestBeforeCapActsForATeamOnceAtATime(t *testing.T) {
	f := &fakeTeam{vms: []teamslice.VM{
		{Team: teamA, ID: "old", State: teamslice.Paused, PausedSince: t0, MemoryBytes: 400 * mib},
		{Team: teamA, ID: "new", State: teamslice.Paused, PausedSince: t0.Add(time.Hour), MemoryBytes: 400 * mib},
	}}
	g := newCapGuard(f)
	var inner error
	f.inAct = func() {
		f.inAct = nil
		inner = g.BeforeCap(t.Context(), teamA, 800*mib)
	}
	pending(t, g.BeforeCap(t.Context(), teamA, 800*mib), "the outer call")
	pending(t, inner, "a call during the stop")
	if got := strings.Join(f.acts, ", "); got != "stop taaaaaaaaaaaa old" {
		t.Fatalf("two calls at once did %q; want one VM stopped", got)
	}
}

func TestGuardInventoryV1(t *testing.T) {
	ctx := context.Background()
	for _, change := range []string{"question", "resume", "pressure", "unknown age", "duplicate"} {
		t.Run(change, func(t *testing.T) {
			f := &fakeTeam{extra: 800 * mib, vms: []teamslice.VM{
				{Team: teamA, ID: "paused", State: teamslice.Paused, PausedSince: t0},
				{Team: teamA, ID: "running", State: teamslice.AwakeWorking, MemoryBytes: mib},
			}}
			f.inList = func() {
				if len(f.lists) != 2 {
					return
				}
				switch change {
				case "question":
					f.vms[0].KeepPaused = true
				case "resume":
					f.vms[0].State = teamslice.AwakeWorking
				case "pressure":
					f.extra = 0
				case "unknown age":
					f.vms[0].PausedSince = time.Time{}
				case "duplicate":
					f.vms = append(f.vms, f.vms[0])
				}
			}
			pending(t, newCapGuard(f).BeforeCap(ctx, teamA, 800*mib), change)
			if len(f.acts) != 0 {
				t.Fatal(f.acts)
			}
		})
	}
}

func TestGuardGrowthWithinTeam(t *testing.T) {
	f := &fakeTeam{extra: 800 * mib, vms: []teamslice.VM{
		{Team: teamA, ID: "same", State: teamslice.AwakeWorking, MemoryBytes: 2 * mib},
		{Team: teamB, ID: "same", State: teamslice.AwakeWorking, MemoryBytes: mib},
	}}
	g := newCapGuard(f)
	for range 2 {
		pending(t, g.BeforeCap(context.Background(), teamA, 800*mib), "steady")
	}
	if len(f.acts) != 0 {
		t.Fatal(f.acts)
	}
}

func TestGuardSkipsProtectedPauseAfterRestart(t *testing.T) {
	f := &fakeTeam{extra: 800 * mib, vms: []teamslice.VM{
		{Team: teamA, ID: "question", State: teamslice.Paused, PausedSince: t0, KeepPaused: true},
		{Team: teamA, ID: "new", State: teamslice.Paused, PausedSince: t0.Add(2 * time.Hour)},
		{Team: teamA, ID: "older", State: teamslice.Paused, PausedSince: t0.Add(time.Hour)},
		{Team: teamA, ID: "active", State: teamslice.AwakeWorking, MemoryBytes: mib},
	}}
	for _, id := range []string{"older", "new"} {
		f.acts = nil
		pending(t, newCapGuard(f).BeforeCap(context.Background(), teamA, 800*mib), id)
		if !slices.Equal(f.acts, []string{"stop " + string(teamA) + " " + id}) {
			t.Fatal(f.acts)
		}
	}
}

func TestPressureFallsBetweenFreezes(t *testing.T) {
	f := &fakeTeam{extra: 800 * mib, vms: []teamslice.VM{
		{Team: teamA, ID: "first", State: teamslice.AwakeWorking, MemoryBytes: mib},
		{Team: teamA, ID: "second", State: teamslice.AwakeWorking, MemoryBytes: mib},
	}}
	g := newCapGuard(f)
	ctx := context.Background()
	pending(t, g.BeforeCap(ctx, teamA, 800*mib), "initial")
	f.grow("first", mib)
	f.grow("second", mib)
	f.inAct = func() { f.extra = 0 }
	pending(t, g.BeforeCap(ctx, teamA, 800*mib), "growth")
	if !slices.Equal(f.acts, []string{"freeze " + string(teamA) + " first"}) {
		t.Fatal(f.acts)
	}
	f.extra = 800 * mib
	pending(t, g.BeforeCap(ctx, teamA, 800*mib), "new pressure with steady readings")
	if len(f.acts) != 1 {
		t.Fatal(f.acts)
	}
}

func TestConfirmEachGrowingVM(t *testing.T) {
	f, g := growingTeam(t)
	f.inList = func() {
		if len(f.lists) == 3 {
			f.vms[0].MemoryBytes -= mib
		}
	}
	pending(t, g.Check(t.Context(), teamA), "one working set shrank")
	if !slices.Equal(f.acts, []string{"freeze " + string(teamA) + " more"}) {
		t.Fatal(f.acts)
	}
}
