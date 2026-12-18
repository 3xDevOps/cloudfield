package teamlimit

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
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
	// inAct, when set, runs inside every Stop.
	inAct func()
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

func (f *fakeTeam) List(context.Context, teamkey.Key) ([]teamslice.VM, error) {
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
	if f.actErr != nil {
		return f.actErr
	}
	f.acts = append(f.acts, "freeze "+string(key)+" "+vm.ID)
	return nil
}

func (f *fakeTeam) Thaw(_ context.Context, key teamkey.Key, id string) error {
	if f.actErr != nil {
		return f.actErr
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

func TestBeforeCapStopsOnePausedVMACallThenFreezesWhatGrows(t *testing.T) {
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

	pending(t, g.BeforeCap(ctx, teamA, capBytes), "at the line")
	if got := strings.Join(f.acts, ", "); got != "stop taaaaaaaaaaaa old" {
		t.Fatalf("first call did %q; want only the longest paused VM stopped", got)
	}
	// 600 MiB now: under the line, but only a new reading says so.
	if err := g.BeforeCap(ctx, teamA, capBytes); err != nil {
		t.Fatalf("a reading under the line after the stop: %v", err)
	}
	if len(f.acts) != 1 {
		t.Fatalf("a call under the line did %q", f.acts[1:])
	}

	f.grow("work", 150*mib)
	pending(t, g.BeforeCap(ctx, teamA, capBytes), "at the line again")
	f.grow("work", 200*mib)
	pending(t, g.BeforeCap(ctx, teamA, capBytes), "no paused VM left")
	pending(t, g.BeforeCap(ctx, teamA, capBytes), "frozen and still over")
	want := "stop taaaaaaaaaaaa old, stop taaaaaaaaaaaa new, freeze taaaaaaaaaaaa work"
	if got := strings.Join(f.acts, ", "); got != want {
		t.Fatalf("the guard did %q; want %q", got, want)
	}

	f.vms = slices.DeleteFunc(f.vms, func(v teamslice.VM) bool { return v.ID == "quiet" })
	if err := g.BeforeCap(ctx, teamA, capBytes); err != nil {
		t.Fatalf("under the line once memory was freed: %v", err)
	}
	if got := f.acts[len(f.acts)-1]; got != "thaw taaaaaaaaaaaa work" {
		t.Fatalf("under the line the guard did %q last; want the frozen VM thawed", got)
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
