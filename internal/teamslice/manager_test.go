package teamslice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	teamA teamkey.Key = "taaaaaaaaaaaa"
	teamB teamkey.Key = "tbbbbbbbbbbbb"
)

// fakeUnits records what systemd was asked, and on Start makes the
// slice's cgroup directory as the kernel would, with frozen as its state.
type fakeUnits struct {
	root   string
	frozen string
	mu     sync.Mutex
	calls  []string
	// onStart runs at the end of each Start and onSet at the start of
	// each SetProperties, as what the machine does meanwhile.
	onStart func(ctx context.Context) error
	onSet   func()
}

func (f *fakeUnits) called(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeUnits) Start(ctx context.Context, unit string) error {
	f.called("start " + unit)
	dir := filepath.Join(f.root, runtime.SessionSlice, Parent, unit)
	if _, err := os.Stat(dir); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for name, content := range map[string]string{"cgroup.freeze": "0\n", "cgroup.events": "populated 0\nfrozen " + f.frozen + "\n", "memory.max": "max\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				return err
			}
		}
	}
	if f.onStart != nil {
		return f.onStart(ctx)
	}
	return nil
}

func (f *fakeUnits) Stop(_ context.Context, unit string) error {
	f.called("stop " + unit)
	return nil
}

// SetProperties puts MemoryMax in the slice's memory.max, as systemd does.
func (f *fakeUnits) SetProperties(_ context.Context, unit string, properties ...string) error {
	if f.onSet != nil {
		f.onSet()
	}
	f.called("set " + unit + " " + strings.Join(properties, " "))
	for _, p := range properties {
		if v, ok := strings.CutPrefix(p, "MemoryMax="); ok {
			if v == "infinity" {
				v = "max"
			}
			return os.WriteFile(filepath.Join(f.root, runtime.SessionSlice, Parent, unit, "memory.max"), []byte(v+"\n"), 0o644)
		}
	}
	return nil
}

func newTestManager(t *testing.T, frozen string) (*Manager, *fakeUnits) {
	t.Helper()
	units := &fakeUnits{root: t.TempDir(), frozen: frozen}
	m := NewAt(units, units.root)
	m.confirm = 50 * time.Millisecond
	return m, units
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestWeightNeverExceedsTheReservation(t *testing.T) {
	for milli, want := range map[int64]int64{0: 1, 5: 1, 19: 1, 500: 50, 2509: 250, 14000: 1400, 100000: 10000, 96000000: 10000} {
		if got := Weight(milli); got != want {
			t.Errorf("Weight(%d) = %d, want %d", milli, got, want)
		}
	}
}

func TestApplySetsEveryProperty(t *testing.T) {
	m, units := newTestManager(t, "1")
	err := m.Apply(context.Background(), teamA, Shape{ReservedMilliCores: 2500, CPUQuotaMilliCores: 4005, MemoryMaxBytes: 33 << 30})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"start cloudfield-t-taaaaaaaaaaaa.slice",
		"set cloudfield-t-taaaaaaaaaaaa.slice CPUWeight=250 IOWeight=250 CPUQuota=400% CPUQuotaPeriodSec=10ms MemoryMax=35433480192 MemorySwapMax=0",
	}
	if !slices.Equal(units.calls, want) {
		t.Fatalf("calls = %q\nwant    %q", units.calls, want)
	}
}

// A shape with no quota and no cap must clear the ones an earlier shape
// set.
func TestApplyClearsAQuotaAndACap(t *testing.T) {
	m, units := newTestManager(t, "0")
	if err := m.Apply(context.Background(), teamA, Shape{ReservedMilliCores: 500}); err != nil {
		t.Fatal(err)
	}
	want := "set cloudfield-t-taaaaaaaaaaaa.slice CPUWeight=50 IOWeight=50 CPUQuota= CPUQuotaPeriodSec=10ms MemoryMax=infinity MemorySwapMax=0"
	if units.calls[len(units.calls)-1] != want {
		t.Fatalf("last call = %q\nwant        %q", units.calls[len(units.calls)-1], want)
	}
}

func TestApplyRefusesBeforeItCallsSystemd(t *testing.T) {
	m, units := newTestManager(t, "0")
	ctx := context.Background()
	for name, shape := range map[string]Shape{
		"negative reservation": {ReservedMilliCores: -1},
		"negative quota":       {CPUQuotaMilliCores: -1},
		"negative cap":         {MemoryMaxBytes: -1},
		"quota under 1%":       {CPUQuotaMilliCores: 9},
	} {
		if err := m.Apply(ctx, teamA, shape); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := m.Apply(ctx, "taaaaaaaaaaa-x", Shape{}); err == nil {
		t.Error("invalid key: no error")
	}
	if len(units.calls) != 0 {
		t.Fatalf("systemd was called: %q", units.calls)
	}
}

// With no swap the kernel meets a cap under what a slice holds by ending
// a process in it. Apply must refuse it and leave the slice as it was.
func TestApplyRefusesACapUnderWhatTheSliceHolds(t *testing.T) {
	m, units := newTestManager(t, "1")
	ctx := context.Background()
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 8 << 30}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	if err := os.WriteFile(filepath.Join(dir, "memory.current"), []byte("5368709120\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := len(units.calls)
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 4 << 30}); !errors.Is(err, ErrOverCap) {
		t.Fatalf("Apply = %v, want ErrOverCap", err)
	}
	if slices.ContainsFunc(units.calls[before:], func(call string) bool { return strings.HasPrefix(call, "set ") }) {
		t.Fatalf("the slice was set for a refused cap: %q", units.calls[before:])
	}
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 5 << 30}); err != nil {
		t.Fatalf("a cap equal to what the slice holds: %v", err)
	}
}

// capped is a manager whose team A slice holds held bytes under a cap of
// 8 GiB, with the slice's folder.
func capped(t *testing.T, frozen string, held int64) (*Manager, *fakeUnits, string) {
	t.Helper()
	m, units := newTestManager(t, frozen)
	if err := m.Apply(context.Background(), teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	for name, content := range map[string]string{"memory.max": "8589934592", "memory.current": strconv.FormatInt(held, 10)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return m, units, dir
}

func setCalls(units *fakeUnits, from int) []string {
	var out []string
	for _, call := range units.calls[from:] {
		if strings.HasPrefix(call, "set ") {
			out = append(out, call)
		}
	}
	return out
}

// A cap is lowered only on a reading taken while nothing in the slice can
// grow: the slice is held still from before the reading until the cap is
// set.
func TestApplyLowersACapOnlyWhileNothingGrows(t *testing.T) {
	const gib = int64(1) << 30
	ctx := context.Background()
	m, units, dir := capped(t, "1", 39*gib/10)
	freeze := func() string { return readFile(t, filepath.Join(dir, "cgroup.freeze")) }

	// The team grows past the new cap while systemd is asked for the
	// slice.
	units.onStart = func(context.Context) error {
		return os.WriteFile(filepath.Join(dir, "memory.current"), []byte(strconv.FormatInt(41*gib/10, 10)), 0o644)
	}
	before := len(units.calls)
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 4 * gib}); !errors.Is(err, ErrOverCap) {
		t.Fatalf("Apply = %v, want ErrOverCap", err)
	}
	if got := setCalls(units, before); len(got) != 0 {
		t.Fatalf("the slice was set for a cap under what it grew to: %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "memory.max")); got != "8589934592" || freeze() != "0" {
		t.Fatalf("after the refusal memory.max = %q, cgroup.freeze = %q", got, freeze())
	}

	units.onStart = nil
	var during []string
	units.onSet = func() { during = append(during, freeze()) }
	for _, c := range []struct {
		name   string
		shape  Shape
		during string
	}{
		{"a cap raised", Shape{MemoryMaxBytes: 16 * gib}, "0"},
		{"the same cap again", Shape{MemoryMaxBytes: 16 * gib}, "0"},
		{"a cap lowered", Shape{MemoryMaxBytes: 5 * gib}, "1"},
		{"the cap lifted", Shape{}, "0"},
		{"a cap where there was none", Shape{MemoryMaxBytes: 5 * gib}, "1"},
	} {
		during = nil
		if err := m.Apply(ctx, teamA, c.shape); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !slices.Equal(during, []string{c.during}) || freeze() != "0" {
			t.Errorf("%s: cgroup.freeze was %q while the slice was set and is %q after; want %q and 0", c.name, during, freeze(), c.during)
		}
	}
}

// Lowering a cap never lifts a freeze it did not ask for, and never lets
// the team run before the cap is set.
func TestApplyKeepsAFreezeItDidNotAsk(t *testing.T) {
	const gib = int64(1) << 30
	ctx := context.Background()
	lower := Shape{MemoryMaxBytes: 4 * gib}
	for name, c := range map[string]struct {
		before func(m *Manager, dir string) error
		onSet  func(m *Manager) error
		after  string
	}{
		"a freeze asked for before": {
			before: func(m *Manager, _ string) error { return m.Freeze(ctx, teamA) }, after: "1",
		},
		"a freeze found on the slice": {
			before: func(_ *Manager, dir string) error {
				return os.WriteFile(filepath.Join(dir, "cgroup.freeze"), []byte("1\n"), 0o644)
			}, after: "1",
		},
		"a freeze asked for while the cap is lowered": {
			onSet: func(m *Manager) error { return m.Freeze(ctx, teamA) }, after: "1",
		},
		"a thaw while the cap is lowered": {
			onSet: func(m *Manager) error { return m.Thaw(teamA) }, after: "0",
		},
	} {
		m, units, dir := capped(t, "1", 3*gib)
		if c.before != nil {
			if err := c.before(m, dir); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		during := ""
		units.onSet = func() {
			if c.onSet != nil {
				if err := c.onSet(m); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
			during = readFile(t, filepath.Join(dir, "cgroup.freeze"))
		}
		if err := m.Apply(ctx, teamA, lower); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if after := readFile(t, filepath.Join(dir, "cgroup.freeze")); during != "1" || after != c.after {
			t.Errorf("%s: cgroup.freeze was %q while the cap was set and is %q after; want 1 and %s", name, during, after, c.after)
		}
	}
}

// A slice that does not come to a stop keeps its cap: nothing is lowered
// on a reading the team can outgrow.
func TestApplyDoesNotLowerACapOnASliceItCannotHold(t *testing.T) {
	m, units, dir := capped(t, "0", 3<<30)
	before := len(units.calls)
	err := m.Apply(context.Background(), teamA, Shape{MemoryMaxBytes: 4 << 30})
	if err == nil || errors.Is(err, ErrOverCap) {
		t.Fatalf("Apply = %v, want an error that is not ErrOverCap", err)
	}
	if got := setCalls(units, before); len(got) != 0 {
		t.Fatalf("the slice was set: %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "cgroup.freeze")); got != "0" {
		t.Fatalf("cgroup.freeze = %q after the refusal", got)
	}
	if err := m.Apply(context.Background(), teamA, Shape{MemoryMaxBytes: 16 << 30}); err != nil {
		t.Fatalf("control: a cap raised on the same slice: %v", err)
	}
}

// A cap is lowered on a reading of what the slice holds, never on the
// lack of one: only a slice that reads empty may get its first cap before
// its memory is counted.
func TestApplyNeedsAReadingToLowerACap(t *testing.T) {
	ctx := context.Background()
	refused := func(name string, m *Manager, units *fakeUnits, dir, wantMax string) {
		t.Helper()
		before := len(units.calls)
		err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 4 << 30})
		if err == nil || errors.Is(err, ErrOverCap) {
			t.Fatalf("%s: Apply = %v, want an error that is not ErrOverCap", name, err)
		}
		if got := setCalls(units, before); len(got) != 0 {
			t.Fatalf("%s: the slice was set: %q", name, got)
		}
		if got, freeze := readFile(t, filepath.Join(dir, "memory.max")), readFile(t, filepath.Join(dir, "cgroup.freeze")); got != wantMax || freeze != "0" {
			t.Fatalf("%s: after the refusal memory.max = %q, cgroup.freeze = %q", name, got, freeze)
		}
	}
	events := func(dir, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	m, units, dir := capped(t, "1", 3<<30)
	if err := os.Remove(filepath.Join(dir, "memory.current")); err != nil {
		t.Fatal(err)
	}
	refused("a capped slice with no reading", m, units, dir, "8589934592")
	events(dir, "populated 1\nfrozen 1\n")
	refused("a capped slice in use with no reading", m, units, dir, "8589934592")

	m, units = newTestManager(t, "1")
	if err := m.Apply(ctx, teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ = Path(units.root, teamA)
	events(dir, "populated 1\nfrozen 1\n")
	refused("a first cap on a slice in use with no reading", m, units, dir, "max")
	events(dir, "frozen 1\n")
	refused("a first cap on a slice that does not say it is empty", m, units, dir, "max")
	events(dir, "populated 0\nfrozen 1\n")
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 4 << 30}); err != nil {
		t.Fatalf("a first cap on an empty slice with no reading: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.current"), []byte("1073741824\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	events(dir, "populated 1\nfrozen 1\n")
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 2 << 30}); err != nil {
		t.Fatalf("control: a cap lowered on a slice in use with a reading: %v", err)
	}
}

// Two changes to one team's slice take effect in the order they were
// decided: one decided while the cap was 4 GiB is not written after a
// later one raised it and the team grew. A change that waits ends with
// its context, and neither another team nor a freeze waits for it.
func TestApplyKeepsOneTeamsChangesInOrder(t *testing.T) {
	const gib = int64(1) << 30
	ctx := context.Background()
	m, units, dir := capped(t, "1", 3*gib)
	four, eight := Shape{MemoryMaxBytes: 4 * gib}, Shape{MemoryMaxBytes: 8 * gib}
	if err := m.Apply(ctx, teamA, four); err != nil {
		t.Fatal(err)
	}
	number := func(name string) int64 {
		t.Helper()
		n, err := strconv.ParseInt(readFile(t, filepath.Join(dir, name)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The same cap is applied again, and systemd is slow to take it.
	var sets atomic.Int32
	entered, resume := make(chan struct{}), make(chan struct{})
	units.onSet = func() {
		if sets.Add(1) == 1 {
			close(entered)
			<-resume
		}
	}
	again := make(chan error, 1)
	go func() { again <- m.Apply(ctx, teamA, four) }()
	<-entered

	if err := m.Apply(ctx, teamB, four); err != nil {
		t.Errorf("another team's slice meanwhile: %v", err)
	}
	if err := m.Freeze(ctx, teamA); err != nil {
		t.Errorf("a freeze of the team meanwhile: %v", err)
	}
	if err := m.Thaw(teamA); err != nil || readFile(t, filepath.Join(dir, "cgroup.freeze")) != "0" {
		t.Errorf("a thaw of the team meanwhile: %v", err)
	}
	short, cancel := context.WithTimeout(ctx, m.confirm)
	defer cancel()
	if err := m.Apply(short, teamA, eight); !errors.Is(err, context.DeadlineExceeded) || number("memory.max") != 4*gib {
		t.Errorf("a change that waits past its context: %v, memory.max %d", err, number("memory.max"))
	}

	// The cap is raised, and under it the team grows past the old one.
	raised := make(chan error, 1)
	go func() {
		err := m.Apply(ctx, teamA, eight)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "memory.current"), []byte(strconv.FormatInt(5*gib, 10)), 0o644)
		}
		raised <- err
	}()
	var err error
	waiting := true
	select {
	case err = <-raised:
		waiting = false
	case <-time.After(4 * m.confirm):
	}
	close(resume)
	if err = errors.Join(err, <-again); waiting {
		err = errors.Join(err, <-raised)
	}
	if err != nil {
		t.Fatal(err)
	}
	if limit, held := number("memory.max"), number("memory.current"); limit < held {
		t.Fatalf("a cap of %d bytes was written over the %d the slice holds", limit, held)
	}
}

// A freeze needs no systemd on a slice that is there. When the start
// fails at once the freeze is asked for all the same, and the caller gets
// the start's error, with ErrNotFrozen when the slice did not stop in time.
func TestFreezeIsAskedForWhenTheStartFails(t *testing.T) {
	ctx := context.Background()
	bus := errors.New("bus")
	for frozen, unconfirmed := range map[string]bool{"1": false, "0": true} {
		m, units := newTestManager(t, frozen)
		if err := m.Apply(ctx, teamA, Shape{}); err != nil {
			t.Fatal(err)
		}
		dir, _ := Path(units.root, teamA)
		units.onStart = func(context.Context) error { return bus }
		err := m.Freeze(ctx, teamA)
		if !errors.Is(err, bus) || errors.Is(err, ErrNotFrozen) != unconfirmed {
			t.Fatalf("frozen %s: Freeze = %v; want the start's error, and ErrNotFrozen: %v", frozen, err, unconfirmed)
		}
		state, serr := m.State(teamA)
		if serr != nil || state != (State{Exists: true, Held: true, Frozen: !unconfirmed}) {
			t.Fatalf("frozen %s: State = %+v, %v", frozen, state, serr)
		}
		if err = m.Thaw(teamA); err != nil || readFile(t, filepath.Join(dir, "cgroup.freeze")) != "0" {
			t.Fatalf("frozen %s: the thaw after: %v", frozen, err)
		}
	}

	// Control: with no slice there is nothing to freeze, and the error
	// is the start's alone.
	m, units := newTestManager(t, "1")
	dir, _ := Path(units.root, teamA)
	units.onStart = func(context.Context) error {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		return bus
	}
	if err := m.Freeze(ctx, teamA); !errors.Is(err, bus) || errors.Is(err, ErrNotFrozen) {
		t.Fatalf("with no slice: Freeze = %v, want the start's error alone", err)
	}
	if state, err := m.State(teamA); err != nil || state != (State{}) {
		t.Fatalf("with no slice: State = %+v, %v", state, err)
	}
}

// The limit on a freeze counts from the call, the wait for systemd
// included, whatever the caller's own context allows.
func TestFreezeIsTimedFromTheCall(t *testing.T) {
	m, units := newTestManager(t, "1")
	ctx := context.Background()
	dir, _ := Path(units.root, teamA)

	units.onStart = func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * m.confirm):
			return nil
		}
	}
	began := time.Now()
	if err := m.Freeze(ctx, teamA); !errors.Is(err, ErrNotFrozen) {
		t.Fatalf("with systemd slower than the limit: Freeze = %v, want ErrNotFrozen", err)
	}
	if took := time.Since(began); took >= 10*m.confirm {
		t.Fatalf("Freeze took %s with a limit of %s", took, m.confirm)
	}
	if got := readFile(t, filepath.Join(dir, "cgroup.freeze")); got != "1" {
		t.Fatalf("cgroup.freeze = %q after an unconfirmed freeze", got)
	}
	if err := m.Thaw(teamA); err != nil {
		t.Fatal(err)
	}

	// A systemd that returns after the limit, with the slice frozen by
	// then, was still not confirmed in time.
	units.onStart = func(context.Context) error {
		time.Sleep(2 * m.confirm)
		return nil
	}
	if err := m.Freeze(ctx, teamA); !errors.Is(err, ErrNotFrozen) {
		t.Fatalf("with systemd back after the limit: Freeze = %v, want ErrNotFrozen", err)
	}
	if got := readFile(t, filepath.Join(dir, "cgroup.freeze")); got != "1" {
		t.Fatalf("cgroup.freeze = %q after a late freeze", got)
	}

	units.onStart = nil
	if err := m.Freeze(ctx, teamA); err != nil {
		t.Fatalf("control: with systemd in time: %v", err)
	}
}

// After one frozen unit of a held slice is ended, the slice's own events
// can read frozen 0 while every unit left is frozen. The slice then counts
// as frozen by its units: all of them, and at least one.
func TestFrozenByItsUnits(t *testing.T) {
	m, units := newTestManager(t, "0")
	ctx := context.Background()
	if err := m.Apply(ctx, teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	unit := func(name, events string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "cgroup.events"), []byte(events), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	frozen := func() bool {
		t.Helper()
		state, err := m.State(teamA)
		if err != nil || !state.Exists {
			t.Fatalf("State = %+v, %v", state, err)
		}
		return state.Frozen
	}

	unit("vm1.service", "populated 1\nfrozen 1\n")
	if frozen() {
		t.Fatal("a slice nobody holds reads frozen by its units")
	}
	if err := m.Freeze(ctx, teamA); err != nil || !frozen() {
		t.Fatalf("held, with its one unit frozen: Freeze = %v, frozen %v", err, frozen())
	}
	unit("vm2.service", "populated 1\nfrozen 0\n")
	if err := m.Freeze(ctx, teamA); !errors.Is(err, ErrNotFrozen) || frozen() {
		t.Fatalf("with a unit that runs: Freeze = %v, frozen %v", err, frozen())
	}
	unit("vm2.service", "populated 1\n")
	if err := m.Freeze(ctx, teamA); !errors.Is(err, ErrNotFrozen) || frozen() {
		t.Fatalf("with a unit whose state cannot be read: Freeze = %v, frozen %v", err, frozen())
	}
	unit("vm2.service", "populated 1\nfrozen 1\n")
	if err := m.Freeze(ctx, teamA); err != nil || !frozen() {
		t.Fatalf("with both units frozen: Freeze = %v, frozen %v", err, frozen())
	}
	if err := m.Thaw(teamA); err != nil || frozen() {
		t.Fatalf("after the thaw: %v, frozen %v", err, frozen())
	}
}

func TestFreezeActsOnOneTeam(t *testing.T) {
	m, units := newTestManager(t, "1")
	ctx := context.Background()
	if err := m.Apply(ctx, teamB, Shape{ReservedMilliCores: 500}); err != nil {
		t.Fatal(err)
	}
	if err := m.Freeze(ctx, teamA); err != nil {
		t.Fatal(err)
	}
	dirA, _ := Path(units.root, teamA)
	dirB, _ := Path(units.root, teamB)
	if got := readFile(t, filepath.Join(dirA, "cgroup.freeze")); got != "1" {
		t.Fatalf("team A cgroup.freeze = %q", got)
	}
	if got := readFile(t, filepath.Join(dirB, "cgroup.freeze")); got != "0" {
		t.Fatalf("team B cgroup.freeze = %q after team A's freeze", got)
	}
	// The freeze of the slice above is another file, which a team's
	// freeze and thaw never write.
	for _, dir := range []string{filepath.Dir(dirA), filepath.Dir(filepath.Dir(dirA))} {
		if _, err := os.Stat(filepath.Join(dir, "cgroup.freeze")); err == nil {
			t.Fatalf("%s/cgroup.freeze was written", dir)
		}
	}
	if err := m.Thaw(teamA); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dirA, "cgroup.freeze")); got != "0" {
		t.Fatalf("team A cgroup.freeze = %q after its thaw", got)
	}
}

// A team with no VM on the machine must still be frozen: a unit started
// in its slice afterwards starts frozen.
func TestFreezeMakesAnAbsentSlice(t *testing.T) {
	m, units := newTestManager(t, "1")
	if err := m.Freeze(context.Background(), teamA); err != nil {
		t.Fatal(err)
	}
	if units.calls[0] != "start cloudfield-t-taaaaaaaaaaaa.slice" {
		t.Fatalf("calls = %q", units.calls)
	}
	state, err := m.State(teamA)
	if err != nil || state != (State{Exists: true, Held: true, Frozen: true}) {
		t.Fatalf("State = %+v, %v", state, err)
	}
}

func TestFreezeNotConfirmedStaysAskedFor(t *testing.T) {
	m, units := newTestManager(t, "0")
	err := m.Freeze(context.Background(), teamA)
	if !errors.Is(err, ErrNotFrozen) {
		t.Fatalf("Freeze = %v, want ErrNotFrozen", err)
	}
	dir, _ := Path(units.root, teamA)
	if got := readFile(t, filepath.Join(dir, "cgroup.freeze")); got != "1" {
		t.Fatalf("cgroup.freeze = %q after an unconfirmed freeze", got)
	}
	state, err := m.State(teamA)
	if err != nil || state != (State{Exists: true, Held: true}) {
		t.Fatalf("State = %+v, %v", state, err)
	}
}

func TestFreezeEndsWithItsContext(t *testing.T) {
	m, _ := newTestManager(t, "0")
	m.confirm = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.Freeze(ctx, teamA); !errors.Is(err, ErrNotFrozen) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Freeze = %v", err)
	}
}

func TestThawAndStateOfAnAbsentSlice(t *testing.T) {
	m, units := newTestManager(t, "0")
	if err := m.Thaw(teamA); err != nil {
		t.Fatal(err)
	}
	state, err := m.State(teamA)
	if err != nil || state != (State{}) {
		t.Fatalf("State = %+v, %v", state, err)
	}
	if len(units.calls) != 0 {
		t.Fatalf("calls = %q", units.calls)
	}
}

func TestRemoveRefusesWhileAUnitIsInTheSlice(t *testing.T) {
	m, units := newTestManager(t, "0")
	ctx := context.Background()
	if err := m.Apply(ctx, teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	unit := filepath.Join(dir, "cloudfield-vm-taaaaaaaaaaaa-s1.service")
	if err := os.Mkdir(unit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, teamA); err == nil || !strings.Contains(err.Error(), "cloudfield-vm-taaaaaaaaaaaa-s1.service") {
		t.Fatalf("Remove = %v, want it to name the unit", err)
	}
	if slices.Contains(units.calls, "stop cloudfield-t-taaaaaaaaaaaa.slice") {
		t.Fatal("the slice was stopped with a unit in it")
	}
	if err := os.Remove(unit); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, teamA); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(units.calls, "stop cloudfield-t-taaaaaaaaaaaa.slice") {
		t.Fatalf("calls = %q", units.calls)
	}
	if err := m.Remove(ctx, teamB); err != nil {
		t.Fatalf("Remove of a slice that is not there: %v", err)
	}
}

func TestUsage(t *testing.T) {
	m, units := newTestManager(t, "0")
	if err := m.Apply(context.Background(), teamA, Shape{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Path(units.root, teamA)
	for name, content := range map[string]string{
		"memory.current": "1000000\n",
		"memory.stat":    "anon 700000\ninactive_file 250000\n",
		"cpu.stat":       "usage_usec 42000000\nnr_periods 10\nnr_throttled 3\nthrottled_usec 900\n",
		"cpu.max":        "40000 10000\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	u, err := m.Usage(teamA)
	if err != nil {
		t.Fatal(err)
	}
	if u.MemoryBytes != 750000 || u.CPU.UsageUsec != 42000000 || u.CPU.Throttled != 3 || u.CPU.QuotaCores != 4 {
		t.Fatalf("Usage = %+v", u)
	}
	if _, err := m.Usage(teamB); err == nil {
		t.Fatal("Usage of a slice that is not there: no error")
	}
}
