package teamslice

import (
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// Settings are the operator's values the lines below are drawn with. The
// caller reads them from the operator's settings; none has a default
// here. Parts of a whole are in thousandths: 1000 is 1.0.
type Settings struct {
	// SlotFloorMilliCores is the CPU each awake session is guaranteed, in
	// thousandths of a physical core.
	SlotFloorMilliCores int64
	// MemberVMFloorMilliCores is the CPU reserved for a VM that takes no
	// session slot, such as an environment terminal.
	MemberVMFloorMilliCores int64
	// FloorOversell is the part of a machine's cores that reserved floors
	// may fill.
	FloorOversell int64
	// WakeAllowance is the part of a sleeping session's floor that stays
	// reserved for its wake.
	WakeAllowance int64
	// HostReserveMilliCores is kept for the machine itself.
	HostReserveMilliCores int64

	// SlotMemBytes is the memory each session is entitled to.
	SlotMemBytes int64
	// MemberVMMemBytes is the memory entitlement of a VM that takes no
	// session slot.
	MemberVMMemBytes int64
	// PausedMemAllowance is the part of a paused session's entitlement
	// that stays counted. A paused VM holds its memory.
	PausedMemAllowance int64
	// MemFloor is the part of the machine's memory kept free, and
	// MemFloorMinBytes the least that part may be.
	MemFloor         int64
	MemFloorMinBytes int64
	// HostReserveMemBytes is kept for the machine itself.
	HostReserveMemBytes int64

	// SandboxProtectedBytes is the disk each sandbox on a machine is sure
	// of, pooled in its team.
	SandboxProtectedBytes int64
	// DiskOperatorReserveBytes is kept for the machine itself.
	DiskOperatorReserveBytes int64
	// DiskPlaceStop is the used part of the disk, in bytes or in inodes,
	// past which the machine takes no new sandbox.
	DiskPlaceStop int64
}

// Check validates the operator settings independently of machine occupancy.
func (s Settings) Check() error {
	for _, v := range []struct {
		name  string
		value int64
		min   int64
	}{
		{"slot floor", s.SlotFloorMilliCores, 1},
		{"member VM floor", s.MemberVMFloorMilliCores, 0},
		{"floor oversell", s.FloorOversell, 1},
		{"wake allowance", s.WakeAllowance, 0},
		{"host reserve cores", s.HostReserveMilliCores, 0},
		{"slot memory", s.SlotMemBytes, 1},
		{"member VM memory", s.MemberVMMemBytes, 0},
		{"paused memory allowance", s.PausedMemAllowance, 0},
		{"memory floor", s.MemFloor, 0},
		{"least memory floor", s.MemFloorMinBytes, 0},
		{"host reserve memory", s.HostReserveMemBytes, 0},
		{"sandbox protected bytes", s.SandboxProtectedBytes, 1},
		{"disk operator reserve", s.DiskOperatorReserveBytes, 0},
		{"disk place stop", s.DiskPlaceStop, 1},
	} {
		if v.value < v.min {
			return fmt.Errorf("team slice: setting %s is %d, want at least %d", v.name, v.value, v.min)
		}
	}
	for _, v := range []struct {
		name  string
		value int64
	}{
		{"wake allowance", s.WakeAllowance},
		{"paused memory allowance", s.PausedMemAllowance},
		{"memory floor", s.MemFloor},
		{"disk place stop", s.DiskPlaceStop},
	} {
		if v.value > 1000 {
			return fmt.Errorf("team slice: setting %s is %d thousandths, want at most 1000", v.name, v.value)
		}
	}
	return nil
}

// Machine is what one machine has.
type Machine struct {
	PhysicalCores int64
	MemoryBytes   int64
	// DiskBytes is the usable size of the disk that holds the teams, and
	// DiskUsedBytes what is used of it. Inodes are counted the same way.
	DiskBytes     int64
	DiskUsedBytes int64
	Inodes        int64
	InodesUsed    int64
}

// Team is what one team has on one machine.
type Team struct {
	Key teamkey.Key
	// PartMilli is this machine's part of the sessions reserved for the
	// team, in thousandths of a session.
	PartMilli int64
	// Awake, Paused and Stopped count its sessions here by state.
	Awake   int64
	Paused  int64
	Stopped int64
	// MemberVMs counts its VMs here that take no session slot.
	MemberVMs int64
	// Sandboxes counts its sandboxes that have a disk here, in any state.
	Sandboxes int64
}

func (t Team) check() error {
	if !t.Key.Valid() {
		return fmt.Errorf("team slice: team key %q is not valid", t.Key)
	}
	if t.PartMilli < 0 || t.Awake < 0 || t.Paused < 0 || t.Stopped < 0 || t.MemberVMs < 0 || t.Sandboxes < 0 {
		return fmt.Errorf("team slice: team %s has a negative count", t.Key)
	}
	return nil
}

// divUp is a/b rounded up, for a, b >= 0, b > 0.
func divUp(a, b int64) int64 { return (a + b - 1) / b }

// ReservedMilliCores is the CPU reserved for t on its machine, in
// thousandths of a core: the floor of each session it may have awake, as
// far as its part goes, and of each of its member VMs. A sleeping session
// counts by the wake allowance. It is rounded up, so the line counts no
// less than was promised.
func (s Settings) ReservedMilliCores(t Team) int64 {
	slots := min(t.PartMilli, t.Awake*1000+s.WakeAllowance*(t.Paused+t.Stopped))
	return divUp(s.SlotFloorMilliCores*slots, 1000) + s.MemberVMFloorMilliCores*t.MemberVMs
}

// EntitledBytes is the memory t is entitled to on its machine. Only a
// paused session counts among the sleeping: a stopped one holds none.
func (s Settings) EntitledBytes(t Team) int64 {
	slots := min(t.PartMilli, t.Awake*1000+s.PausedMemAllowance*t.Paused)
	return divUp(s.SlotMemBytes*slots, 1000) + s.MemberVMMemBytes*t.MemberVMs
}

// ProtectedBytes is the disk t is sure of on its machine.
func (s Settings) ProtectedBytes(t Team) int64 {
	return s.SandboxProtectedBytes * t.Sandboxes
}

// MemoryFloorBytes is the memory m keeps free.
func (s Settings) MemoryFloorBytes(m Machine) int64 {
	return max(part(m.MemoryBytes, s.MemFloor), s.MemFloorMinBytes)
}

// Class says which line refused a placement. A team learns the class and
// never a figure of the machine.
type Class string

const (
	ClassCPU    Class = "cpu"
	ClassMemory Class = "memory"
	ClassDisk   Class = "disk"
)

// Refused is the error of a placement over a line.
type Refused struct{ Class Class }

func (r *Refused) Error() string { return "no room: " + string(r.Class) }

// Admit decides a new placement on m. teams is every team on the machine
// as it would be with the placement made. The error is a *Refused when a
// line is crossed, whatever the caller was granted elsewhere.
//
// It is for placements only: a wake of a session already here is never
// refused for CPU.
func Admit(m Machine, teams []Team, s Settings) error {
	if err := s.Check(); err != nil {
		return err
	}
	if m.PhysicalCores < 0 || m.MemoryBytes < 0 || m.DiskBytes < 0 || m.DiskUsedBytes < 0 || m.Inodes < 0 || m.InodesUsed < 0 {
		return errors.New("team slice: the machine has a negative figure")
	}
	seen := make(map[teamkey.Key]bool, len(teams))
	var reserved, entitled, sandboxes int64
	for _, t := range teams {
		if err := t.check(); err != nil {
			return err
		}
		if seen[t.Key] {
			return fmt.Errorf("team slice: team %s is listed twice", t.Key)
		}
		seen[t.Key] = true
		reserved += s.ReservedMilliCores(t)
		entitled += s.EntitledBytes(t)
		sandboxes += t.Sandboxes
	}
	if reserved*1000 > s.FloorOversell*(m.PhysicalCores*1000-s.HostReserveMilliCores) {
		return &Refused{ClassCPU}
	}
	if entitled > m.MemoryBytes-s.MemoryFloorBytes(m)-s.HostReserveMemBytes {
		return &Refused{ClassMemory}
	}
	if s.SandboxProtectedBytes*sandboxes > m.DiskBytes-s.DiskOperatorReserveBytes ||
		pastStop(m.DiskUsedBytes, m.DiskBytes, s.DiskPlaceStop) ||
		pastStop(m.InodesUsed, m.Inodes, s.DiskPlaceStop) {
		return &Refused{ClassDisk}
	}
	return nil
}

// part is thousandths/1000 of v, rounded down, with no overflow for any v.
func part(v, thousandths int64) int64 {
	return v/1000*thousandths + v%1000*thousandths/1000
}

// pastStop reports whether used is at stop thousandths of total or past
// it. A total of zero has no such line: only something used is past it.
func pastStop(used, total, stop int64) bool {
	if total == 0 {
		return used > 0
	}
	line := part(total, stop)
	// part rounds down: a line that is not whole is first reached by the
	// next whole number.
	if total%1000*stop%1000 != 0 {
		line++
	}
	return used >= line
}
