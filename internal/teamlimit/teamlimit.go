// Package teamlimit turns a team's vCPU and memory limits into what one
// machine sets on the team's slice, guards the memory limit so the cap
// itself never ends a VM, and says when a team has been held at its vCPU
// limit long enough to tell its agents.
//
// Like teamslice it has no side effect: the caller reads the slice, applies
// the Shape and acts on each Decision.
package teamlimit

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// quotaStep is the smallest CPU quota systemd sets, 1% of a core, in
// thousandths of a core.
const quotaStep = 10

// Limits is this machine's part of a team's limits. Zero means no limit.
type Limits struct {
	// CPUMilliCores is in thousandths of a core, so a team's vCPU limit
	// can be split over machines in parts that are not whole vCPUs.
	CPUMilliCores int64
	MemoryBytes   int64
}

// MilliCores is a limit of vcpus whole vCPUs as Limits.CPUMilliCores.
func MilliCores(vcpus int64) (int64, error) {
	if vcpus < 0 || vcpus > math.MaxInt64/1000 {
		return 0, fmt.Errorf("team limit: %d vCPUs is not a limit", vcpus)
	}
	return vcpus * 1000, nil
}

// Settings switches each limit on. The zero value sets no quota and no cap.
type Settings struct {
	// CPUQuota puts Limits.CPUMilliCores on the slice as a quota. A quota under
	// the vCPUs of the VMs in a slice can stall a guest, so it stays off
	// on a machine where that is not measured.
	CPUQuota bool
	// MemoryCap puts Limits.MemoryBytes on the slice as a hard cap and
	// turns the guard on.
	MemoryCap bool
	// GuardPercent is the share of the memory limit at which the guard
	// acts, from 1 to 99. With no swap a slice at its cap loses a process,
	// so the guard has to act below it.
	GuardPercent int
	// HeldAfter is how long a team stays at its vCPU limit before its
	// agents are told, and HeldGap how long under the limit ends that
	// stretch.
	HeldAfter, HeldGap time.Duration
}

func (s Settings) validate(l Limits) error {
	if l.CPUMilliCores < 0 || l.MemoryBytes < 0 {
		return fmt.Errorf("team limit: limits %+v have a negative value", l)
	}
	if s.CPUQuota && l.CPUMilliCores > 0 && l.CPUMilliCores < quotaStep {
		return fmt.Errorf("team limit: a CPU limit of %d thousandths of a core is under the %d a slice can be set to", l.CPUMilliCores, quotaStep)
	}
	if s.MemoryCap && (s.GuardPercent < 1 || s.GuardPercent > 99) {
		return fmt.Errorf("team limit: a guard at %d%% of the memory limit is not from 1 to 99", s.GuardPercent)
	}
	return nil
}

// Shape is the slice setting for a team that reserves reservedMilliCores
// here and holds limits. The quota is rounded down to what a slice can be
// set to, so parts of one limit never sum to more than it.
func (s Settings) Shape(reservedMilliCores int64, l Limits) (teamslice.Shape, error) {
	if err := s.validate(l); err != nil {
		return teamslice.Shape{}, err
	}
	shape := teamslice.Shape{ReservedMilliCores: reservedMilliCores}
	if s.CPUQuota {
		shape.CPUQuotaMilliCores = l.CPUMilliCores / quotaStep * quotaStep
	}
	if s.MemoryCap {
		shape.MemoryMaxBytes = l.MemoryBytes
	}
	return shape, nil
}

// Decision is what the memory guard asks for after one reading.
type Decision struct {
	// Over is true while the team holds its guard line or more. A start
	// or wake of the team waits, and VMs the guard froze stay frozen,
	// until it is false.
	Over bool
	// LineBytes is the guard line: GuardPercent of the limit.
	LineBytes uint64
	// Stop is the team's paused VMs, the longest paused first. The caller
	// stops the first with its disks kept, reads the slice and asks again.
	Stop []teamslice.VM
	// Freeze is the team's VMs that grew since the last reading. It is set
	// only when the team has no paused VM left to stop.
	Freeze []teamslice.VM
}

// Guard decides for team key from what its slice holds and the machine's
// VMs. It reads only that team's VMs and never touches another's.
func (s Settings) Guard(key teamkey.Key, l Limits, usedBytes uint64, vms []teamslice.VM) (Decision, error) {
	if err := s.validate(l); err != nil {
		return Decision{}, err
	}
	if !key.Valid() {
		return Decision{}, fmt.Errorf("team limit: team key %q is not valid", key)
	}
	if !s.MemoryCap || l.MemoryBytes == 0 {
		return Decision{}, nil
	}
	d := Decision{LineBytes: uint64(l.MemoryBytes) / 100 * uint64(s.GuardPercent)}
	if usedBytes < d.LineBytes {
		return d, nil
	}
	d.Over = true
	for _, v := range vms {
		if v.Team == key && v.State == teamslice.Paused && !v.KeepPaused {
			d.Stop = append(d.Stop, v)
		}
	}
	if len(d.Stop) > 0 {
		slices.SortStableFunc(d.Stop, func(a, b teamslice.VM) int {
			return cmp.Or(a.PausedSince.Compare(b.PausedSince), cmp.Compare(a.ID, b.ID))
		})
		return d, nil
	}
	for _, v := range vms {
		if v.Team == key && v.State != teamslice.Own && v.State != teamslice.Paused && v.Grew {
			d.Freeze = append(d.Freeze, v)
		}
	}
	return d, nil
}
