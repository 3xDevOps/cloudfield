package teamslice

import (
	"errors"
	"strings"
	"testing"
)

const gib = int64(1) << 30

// testSettings are round figures for the tests, not anyone's values.
func testSettings() Settings {
	return Settings{
		SlotFloorMilliCores:      500,
		MemberVMFloorMilliCores:  100,
		FloorOversell:            1000,
		WakeAllowance:            1000,
		HostReserveMilliCores:    2000,
		SlotMemBytes:             2 * gib,
		MemberVMMemBytes:         gib / 2,
		PausedMemAllowance:       1000,
		MemFloor:                 100,
		MemFloorMinBytes:         2 * gib,
		HostReserveMemBytes:      2 * gib,
		SandboxProtectedBytes:    4 * gib,
		DiskOperatorReserveBytes: 20 * gib,
		DiskPlaceStop:            700,
	}
}

// testMachine has 16 cores, so 14 for floors: 28 awake sessions at 0.5.
func testMachine() Machine {
	return Machine{PhysicalCores: 16, MemoryBytes: 128 * gib, DiskBytes: 1000 * gib, DiskUsedBytes: 100 * gib, Inodes: 1 << 20, InodesUsed: 1 << 10}
}

func wantClass(t *testing.T, err error, class Class) {
	t.Helper()
	var refused *Refused
	if !errors.As(err, &refused) || refused.Class != class {
		t.Fatalf("Admit = %v, want a refusal of class %s", err, class)
	}
}

func TestReservedMilliCores(t *testing.T) {
	s := testSettings()
	for name, c := range map[string]struct {
		team Team
		want int64
	}{
		"awake inside its part":         {Team{PartMilli: 10000, Awake: 4}, 2000},
		"sleeping counts in full":       {Team{PartMilli: 10000, Awake: 4, Paused: 2, Stopped: 1}, 3500},
		"capped at its part":            {Team{PartMilli: 5000, Awake: 4, Paused: 20}, 2500},
		"awake past its part":           {Team{PartMilli: 5000, Awake: 30}, 2500},
		"member VMs take no slot":       {Team{PartMilli: 5000, Awake: 30, MemberVMs: 3}, 2800},
		"no part, only member VMs":      {Team{MemberVMs: 2}, 200},
		"a fraction of a session":       {Team{PartMilli: 1500, Awake: 3}, 750},
		"rounded up to a thousandth up": {Team{PartMilli: 1, Awake: 1}, 1},
	} {
		if got := s.ReservedMilliCores(c.team); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	s.WakeAllowance = 500
	if got := s.ReservedMilliCores(Team{PartMilli: 10000, Awake: 2, Paused: 3, Stopped: 1}); got != 2000 {
		t.Errorf("wake allowance 0.5: %d, want 2000", got)
	}
}

// A team that wakes every session it has gains no weight past its part,
// so what its neighbour reserved stays the neighbour's.
func TestWakingEverythingRaisesNoWeight(t *testing.T) {
	s := testSettings()
	quiet := Team{Key: teamA, PartMilli: 10000, Awake: 10}
	storm := Team{Key: teamA, PartMilli: 10000, Awake: 200, MemberVMs: 0}
	if a, b := Weight(s.ReservedMilliCores(quiet)), Weight(s.ReservedMilliCores(storm)); a != b || a != 500 {
		t.Fatalf("weights %d and %d, want 500 for both", a, b)
	}
}

func TestAdmitCPULine(t *testing.T) {
	s, m := testSettings(), testMachine()
	full := []Team{
		{Key: teamA, PartMilli: 20000, Awake: 14, Sandboxes: 14},
		{Key: teamB, PartMilli: 20000, Awake: 14, Sandboxes: 14},
	}
	if err := Admit(m, full, s); err != nil {
		t.Fatalf("a machine exactly at the line: %v", err)
	}
	over := []Team{full[0], {Key: teamB, PartMilli: 20000, Awake: 15, Sandboxes: 15}}
	wantClass(t, Admit(m, over, s), ClassCPU)

	// A sleeping session holds its reservation too.
	asleep := []Team{full[0], {Key: teamB, PartMilli: 20000, Awake: 14, Stopped: 1, Sandboxes: 15}}
	wantClass(t, Admit(m, asleep, s), ClassCPU)

	// Past its part a team's reservation does not grow, so the line is
	// not what refuses it here.
	capped := []Team{full[0], {Key: teamB, PartMilli: 14000, Awake: 15, Sandboxes: 15}}
	if err := Admit(m, capped, s); err != nil {
		t.Fatalf("a team past its part: %v", err)
	}

	s.FloorOversell = 500
	wantClass(t, Admit(m, full, s), ClassCPU)
}

func TestAdmitMemoryLine(t *testing.T) {
	s, m := testSettings(), testMachine()
	// 128 GiB less a floor of 12.8 and a reserve of 2 leaves 113.2 GiB:
	// 56 sessions of 2 GiB.
	m.PhysicalCores = 96
	fit := []Team{{Key: teamA, PartMilli: 60000, Awake: 20, Paused: 36}}
	if err := Admit(m, fit, s); err != nil {
		t.Fatalf("56 sessions: %v", err)
	}
	wantClass(t, Admit(m, []Team{{Key: teamA, PartMilli: 60000, Awake: 20, Paused: 37}}, s), ClassMemory)
	// A stopped session holds no memory.
	if err := Admit(m, []Team{{Key: teamA, PartMilli: 90000, Awake: 20, Paused: 36, Stopped: 30}}, s); err != nil {
		t.Fatalf("stopped sessions counted as memory: %v", err)
	}
	// On a small machine the floor is the least floor, not the part.
	small := Machine{PhysicalCores: 96, MemoryBytes: 8 * gib, DiskBytes: 1000 * gib, Inodes: 1 << 20}
	if got := s.MemoryFloorBytes(small); got != 2*gib {
		t.Fatalf("floor of a small machine = %d", got)
	}
	if err := Admit(small, []Team{{Key: teamA, PartMilli: 9000, Awake: 2}}, s); err != nil {
		t.Fatalf("2 sessions in 8 GiB: %v", err)
	}
	wantClass(t, Admit(small, []Team{{Key: teamA, PartMilli: 9000, Awake: 3}}, s), ClassMemory)
}

func TestAdmitDiskLines(t *testing.T) {
	s, m := testSettings(), testMachine()
	m.PhysicalCores, m.MemoryBytes = 960, 4096*gib
	// 1000 GiB less a reserve of 20 leaves 980: 245 sandboxes of 4 GiB.
	stopped := func(n int64) []Team { return []Team{{Key: teamA, PartMilli: 5000, Stopped: n, Sandboxes: n}} }
	if err := Admit(m, stopped(245), s); err != nil {
		t.Fatalf("245 sandboxes: %v", err)
	}
	wantClass(t, Admit(m, stopped(246), s), ClassDisk)

	// Placement stops at the place stop itself, for bytes and for inodes
	// each on its own.
	one := stopped(1)
	m.DiskUsedBytes = 700*gib - 1
	if err := Admit(m, one, s); err != nil {
		t.Fatalf("a byte under the place stop: %v", err)
	}
	m.DiskUsedBytes = 700 * gib
	wantClass(t, Admit(m, one, s), ClassDisk)

	m.DiskUsedBytes = 0
	m.Inodes = 1_000_000
	m.InodesUsed = m.Inodes*7/10 - 1
	if err := Admit(m, one, s); err != nil {
		t.Fatalf("an inode under the place stop: %v", err)
	}
	m.InodesUsed = m.Inodes * 7 / 10
	wantClass(t, Admit(m, one, s), ClassDisk)
}

func TestPastStop(t *testing.T) {
	for _, c := range []struct {
		used, total, stop int64
		want              bool
	}{
		{699, 1000, 700, false},
		{700, 1000, 700, true},
		{701, 1000, 700, true},
		// 70% of 1001 is 700.7: 700 is under it and 701 is past it.
		{700, 1001, 700, false},
		{701, 1001, 700, true},
		// 70% of 3 is 2.1.
		{2, 3, 700, false},
		{3, 3, 700, true},
		// A total that was not read stops nothing by itself.
		{0, 0, 700, false},
		{1, 0, 700, true},
	} {
		if got := pastStop(c.used, c.total, c.stop); got != c.want {
			t.Errorf("pastStop(%d, %d, %d) = %v", c.used, c.total, c.stop, got)
		}
	}
}

// A refusal tells a team which line, and no figure of the machine.
func TestRefusalNamesOnlyTheClass(t *testing.T) {
	for _, class := range []Class{ClassCPU, ClassMemory, ClassDisk} {
		msg := (&Refused{class}).Error()
		if msg != "no room: "+string(class) || strings.ContainsAny(msg, "0123456789") {
			t.Errorf("refusal reads %q", msg)
		}
	}
}

// Settings nobody filled in must refuse, not admit everything.
func TestAdmitRefusesUnsetAndBadInput(t *testing.T) {
	m := testMachine()
	team := []Team{{Key: teamA, PartMilli: 1000, Awake: 1, Sandboxes: 1}}
	var refused *Refused
	if err := Admit(m, team, Settings{}); err == nil || errors.As(err, &refused) {
		t.Fatalf("zero settings: %v", err)
	}
	for name, change := range map[string]func(*Settings){
		"no slot floor":         func(s *Settings) { s.SlotFloorMilliCores = 0 },
		"no slot memory":        func(s *Settings) { s.SlotMemBytes = 0 },
		"no protected bytes":    func(s *Settings) { s.SandboxProtectedBytes = 0 },
		"no oversell":           func(s *Settings) { s.FloorOversell = 0 },
		"negative reserve":      func(s *Settings) { s.HostReserveMemBytes = -1 },
		"wake allowance over 1": func(s *Settings) { s.WakeAllowance = 1001 },
		"place stop over 1":     func(s *Settings) { s.DiskPlaceStop = 1001 },
	} {
		s := testSettings()
		change(&s)
		if err := Admit(m, team, s); err == nil || errors.As(err, &refused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := testSettings()
	for name, teams := range map[string][]Team{
		"invalid key":    {{Key: "team-a", PartMilli: 1000}},
		"no key":         {{PartMilli: 1000}},
		"listed twice":   {{Key: teamA}, {Key: teamA}},
		"negative count": {{Key: teamA, Awake: -1}},
	} {
		if err := Admit(m, teams, s); err == nil || errors.As(err, &refused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := Admit(Machine{PhysicalCores: -1}, team, s); err == nil || errors.As(err, &refused) {
		t.Errorf("negative machine: %v", err)
	}
	// A machine smaller than its own reserve has no room at all.
	wantClass(t, Admit(Machine{PhysicalCores: 1, MemoryBytes: 128 * gib, DiskBytes: 1000 * gib}, team, s), ClassCPU)
}

func TestPartDoesNotOverflow(t *testing.T) {
	const big = int64(1) << 62
	if got := part(big, 1000); got != big {
		t.Fatalf("part(2^62, 1000) = %d", got)
	}
	if got := part(1999, 700); got != 1399 {
		t.Fatalf("part(1999, 700) = %d", got)
	}
}
