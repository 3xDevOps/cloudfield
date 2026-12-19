package teamslice

import (
	"cmp"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// VMState is what a VM is doing, as far as memory cares.
type VMState int

const (
	// Own is a VM of the machine itself, such as a spare: no team's.
	Own VMState = iota
	Paused
	AwakeQuiet
	AwakeWorking
)

// VM is one VM as the memory rules see it.
type VM struct {
	// Team is the zero Key for an Own VM.
	Team  teamkey.Key
	ID    string
	State VMState
	// PausedSince orders paused VMs: the longest paused goes first.
	PausedSince time.Time
	// KeepPaused marks a paused session that must not be stopped, such as
	// one that holds an unanswered question.
	KeepPaused  bool
	MemoryBytes uint64
	// Grew says the VM holds more memory than at the last check.
	Grew bool
}

// TeamMemory is a team's use and entitlement on the machine.
type TeamMemory struct {
	Key           teamkey.Key
	UsedBytes     uint64
	EntitledBytes int64
}

// overBy is how far a team is over its entitlement, or 0.
func (t TeamMemory) overBy() uint64 {
	entitled := uint64(max(t.EntitledBytes, 0))
	if t.UsedBytes <= entitled {
		return 0
	}
	return t.UsedBytes - entitled
}

// Action is how a VM's memory is taken.
type Action int

const (
	// Stop ends the VM and keeps its disks.
	Stop Action = iota
	// Save writes the VM's memory to an image and wakes it when there is
	// room: it loses nothing.
	Save
	// Leave takes nothing from the VM. Its Take only carries the fault: a
	// paused session that must not be stopped, of a team inside its
	// entitlement, for which no image may be written either.
	Leave
)

// Take is one VM to take memory from.
type Take struct {
	VM     VM
	Action Action
	// OperatorFault marks a VM of a team inside its entitlement. Reaching
	// one means the machine admitted more than it has: the caller raises
	// the fault and stops placing before it takes the VM.
	OperatorFault bool
}

// MemoryOrder is the order in which a machine short of memory takes VMs,
// first to last, from one reading. The caller takes the first, reads the
// machine again and asks again, until memory is back above the floor.
//
// A team inside its entitlement loses no awake VM, ever, and no paused VM
// before every team that is over has given all it can. Its paused sessions
// that must not be stopped are never taken: they come last, as Leave.
func MemoryOrder(vms []VM, teams []TeamMemory) []Take {
	over := make(map[teamkey.Key]uint64, len(teams))
	for _, t := range teams {
		over[t.Key] = t.overBy()
	}
	// furthest orders by team, the one furthest over first.
	furthest := func(a, b VM) int {
		return cmp.Or(cmp.Compare(over[b.Team], over[a.Team]), cmp.Compare(a.Team, b.Team))
	}
	longest := func(a, b VM) int {
		return cmp.Or(a.PausedSince.Compare(b.PausedSince), cmp.Compare(a.ID, b.ID))
	}
	pick := func(keep func(VM) bool, order ...func(a, b VM) int) []VM {
		var out []VM
		for _, v := range vms {
			if keep(v) {
				out = append(out, v)
			}
		}
		slices.SortStableFunc(out, func(a, b VM) int {
			for _, o := range order {
				if c := o(a, b); c != 0 {
					return c
				}
			}
			return 0
		})
		return out
	}
	isOver := func(v VM) bool { return v.State != Own && over[v.Team] > 0 }

	var takes []Take
	add := func(action Action, fault bool, list []VM) {
		for _, v := range list {
			takes = append(takes, Take{VM: v, Action: action, OperatorFault: fault})
		}
	}
	add(Stop, false, pick(func(v VM) bool { return v.State == Own }, func(a, b VM) int { return cmp.Compare(a.ID, b.ID) }))
	add(Stop, false, pick(func(v VM) bool { return isOver(v) && v.State == Paused && !v.KeepPaused }, furthest, longest))
	add(Save, false, pick(func(v VM) bool { return isOver(v) && v.State == Paused && v.KeepPaused }, furthest, longest))
	add(Stop, false, pick(func(v VM) bool { return isOver(v) && v.State == AwakeQuiet }, furthest, func(a, b VM) int { return cmp.Compare(a.ID, b.ID) }))
	add(Save, false, pick(func(v VM) bool { return isOver(v) && v.State == AwakeWorking }, func(a, b VM) int {
		return cmp.Or(cmp.Compare(b.MemoryBytes, a.MemoryBytes), cmp.Compare(a.ID, b.ID))
	}))
	inside := func(v VM) bool { return v.State == Paused && !isOver(v) }
	add(Stop, true, pick(func(v VM) bool { return inside(v) && !v.KeepPaused }, longest))
	add(Leave, true, pick(func(v VM) bool { return inside(v) && v.KeepPaused }, longest))
	return takes
}

// Brake is the VMs to freeze at once when memory runs out faster than
// MemoryOrder frees it: those that grew since the last check and belong to
// a team that is over. Below half the floor it is every VM that grew,
// whatever its team, and freezing any of them there is the machine's
// fault: fault is then true. A frozen VM loses nothing.
func Brake(vms []VM, teams []TeamMemory, belowHalfFloor bool) (freeze []VM, fault bool) {
	over := make(map[teamkey.Key]bool, len(teams))
	for _, t := range teams {
		over[t.Key] = t.overBy() > 0
	}
	for _, v := range vms {
		if !v.Grew {
			continue
		}
		teamOver := v.State != Own && over[v.Team]
		if teamOver || belowHalfFloor {
			freeze = append(freeze, v)
		}
	}
	return freeze, belowHalfFloor && len(freeze) > 0
}
