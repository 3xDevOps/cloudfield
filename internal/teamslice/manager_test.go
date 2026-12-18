package teamslice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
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
	calls  []string
}

func (f *fakeUnits) Start(_ context.Context, unit string) error {
	f.calls = append(f.calls, "start "+unit)
	dir := filepath.Join(f.root, runtime.SessionSlice, Parent, unit)
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, content := range map[string]string{"cgroup.freeze": "0\n", "cgroup.events": "populated 0\nfrozen " + f.frozen + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeUnits) Stop(_ context.Context, unit string) error {
	f.calls = append(f.calls, "stop "+unit)
	return nil
}

func (f *fakeUnits) SetProperties(_ context.Context, unit string, properties ...string) error {
	f.calls = append(f.calls, "set "+unit+" "+strings.Join(properties, " "))
	return nil
}

func newTestManager(t *testing.T, frozen string) (*Manager, *fakeUnits) {
	t.Helper()
	units := &fakeUnits{root: t.TempDir(), frozen: frozen}
	return &Manager{units: units, root: units.root, confirm: 50 * time.Millisecond}, units
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestNames(t *testing.T) {
	name, err := Name(teamA)
	if err != nil || name != "aether-t-taaaaaaaaaaaa.slice" {
		t.Fatalf("Name = %q, %v", name, err)
	}
	path, err := Path("/sys/fs/cgroup", teamkey.Local)
	if err != nil || path != "/sys/fs/cgroup/aether.slice/aether-t.slice/aether-t-tlocal.slice" {
		t.Fatalf("Path = %q, %v", path, err)
	}
	dir, err := Dir("/data", teamA)
	if err != nil || dir != "/data/teams/taaaaaaaaaaaa" {
		t.Fatalf("Dir = %q, %v", dir, err)
	}
	// systemd nests a slice by the dashes in its name: each name must
	// extend its parent's, or the tree is not the one Path gives.
	if !strings.HasPrefix(Parent, strings.TrimSuffix(runtime.SessionSlice, ".slice")+"-") ||
		!strings.HasPrefix(System, strings.TrimSuffix(runtime.SessionSlice, ".slice")+"-") ||
		!strings.HasPrefix(name, strings.TrimSuffix(Parent, ".slice")+"-") {
		t.Fatalf("%s, %s and %s do not nest under %s", Parent, System, name, runtime.SessionSlice)
	}
}

func TestNamesRefuseAnInvalidKey(t *testing.T) {
	for _, key := range []teamkey.Key{"", "../../etc", "taaaaaaaaaaa-x", "tlocal/x"} {
		if name, err := Name(key); err == nil {
			t.Errorf("Name(%q) = %q", key, name)
		}
		if path, err := Path("/sys/fs/cgroup", key); err == nil {
			t.Errorf("Path(%q) = %q", key, path)
		}
		if dir, err := Dir("/data", key); err == nil {
			t.Errorf("Dir(%q) = %q", key, dir)
		}
	}
}

func TestWeightNeverExceedsTheReservation(t *testing.T) {
	for milli, want := range map[int64]int64{0: 1, 5: 1, 19: 1, 500: 50, 2509: 250, 14000: 1400, 100000: 10000, 96000000: 10000} {
		if got := Weight(milli); got != want {
			t.Errorf("Weight(%d) = %d, want %d", milli, got, want)
		}
	}
}

func TestApplySetsEveryProperty(t *testing.T) {
	m, units := newTestManager(t, "0")
	err := m.Apply(context.Background(), teamA, Shape{ReservedMilliCores: 2500, CPUQuotaMilliCores: 4005, MemoryMaxBytes: 33 << 30})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"start aether-t-taaaaaaaaaaaa.slice",
		"set aether-t-taaaaaaaaaaaa.slice CPUWeight=250 IOWeight=250 CPUQuota=400% CPUQuotaPeriodSec=10ms MemoryMax=35433480192 MemorySwapMax=0",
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
	want := "set aether-t-taaaaaaaaaaaa.slice CPUWeight=50 IOWeight=50 CPUQuota= CPUQuotaPeriodSec=10ms MemoryMax=infinity MemorySwapMax=0"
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
	m, units := newTestManager(t, "0")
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
	if len(units.calls) != before {
		t.Fatalf("systemd was called for a refused cap: %q", units.calls[before:])
	}
	if err := m.Apply(ctx, teamA, Shape{MemoryMaxBytes: 5 << 30}); err != nil {
		t.Fatalf("a cap equal to what the slice holds: %v", err)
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
	if units.calls[0] != "start aether-t-taaaaaaaaaaaa.slice" {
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
	unit := filepath.Join(dir, "aether-vm-taaaaaaaaaaaa-s1.service")
	if err := os.Mkdir(unit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, teamA); err == nil || !strings.Contains(err.Error(), "aether-vm-taaaaaaaaaaaa-s1.service") {
		t.Fatalf("Remove = %v, want it to name the unit", err)
	}
	if slices.Contains(units.calls, "stop aether-t-taaaaaaaaaaaa.slice") {
		t.Fatal("the slice was stopped with a unit in it")
	}
	if err := os.Remove(unit); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, teamA); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(units.calls, "stop aether-t-taaaaaaaaaaaa.slice") {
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
