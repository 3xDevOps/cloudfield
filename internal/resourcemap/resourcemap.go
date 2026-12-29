// Package resourcemap computes the team resource map from host readings:
// what each session VM uses, what its helpers use inside it, the shared
// remainder and what is free under the team's limit. It reads no title,
// owner or workspace.
package resourcemap

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Why an Amount has no value.
const (
	NotMeasured = "not_measured"
	NoReading   = "no_reading"
	ReadFailed  = "read_failed"
	NoLimit     = "no_limit"
)

const (
	helperFresh = 30 * time.Second
	treeFresh   = 3 * time.Minute
	// helperSlack is how far a helper's sample may lie outside the VM's
	// own readings and still be compared with them.
	helperSlack = 10 * time.Second
)

// Amount is cores or bytes. A missing reading has a Why and is never
// counted as zero.
type Amount struct {
	known bool
	Value float64
	Why   string
}

func Known(v float64) Amount { return Amount{known: true, Value: v} }

func Missing(why string) Amount { return Amount{Why: why} }

func (a Amount) OK() bool { return a.known }

// Sum adds the known amounts. With none known it is missing for the
// first one's reason.
func Sum(amounts ...Amount) Amount {
	var total float64
	var known bool
	for _, a := range amounts {
		if a.OK() {
			total, known = total+a.Value, true
		}
	}
	if !known && len(amounts) > 0 {
		return amounts[0]
	}
	return Known(total)
}

type State string

const (
	Awake State = "awake"
	// Paused holds its memory on the host and runs nothing.
	Paused State = "paused"
	// Stopped holds its disk alone.
	Stopped State = "stopped"
)

// HelperSample is one report of a helper's process group from inside its
// VM. A sample whose Run is the VM's own session is its parent agent's
// group.
type HelperSample struct {
	Run domain.RunID
	// Incarnation changes when the helper's group is made again, which
	// starts its counters over.
	Incarnation string
	At          time.Time
	CPUUsec     *uint64
	MemoryBytes *uint64
	// TreeBytes is the helper's working tree without the git storage it
	// shares, read at TreeAt; TreeAt is zero before the first reading.
	TreeBytes int64
	TreeAt    time.Time
}

// VM is one session VM's host readings. CPU is cores averaged between
// CPUFrom and CPUTo, Memory what the VM holds of the host and Disk its
// sandbox's own bytes.
type VM struct {
	Run               domain.RunID
	Spare             bool
	State             State
	Held, Frozen      bool
	CPU, Memory, Disk Amount
	CPUFrom, CPUTo    time.Time
	// Helpers are the samples of every group in the VM, oldest first.
	Helpers []HelperSample
}

type PartKind string

const (
	ParentPart PartKind = "parent"
	HelperPart PartKind = "helper"
	// SharedPart is what the VM holds that no group accounts for.
	SharedPart PartKind = "shared"
)

type Part struct {
	Kind              PartKind
	Run               domain.RunID
	CPU, Memory, Disk Amount
}

// Block is a VM and what its groups use of it. Parts is empty for a VM
// with no helper.
type Block struct {
	VM
	Parts []Part
}

// Total is one resource over every VM. Limit is zero when the team has
// none, and Free is then missing. Missing counts the VMs with no reading,
// which Used leaves out.
type Total struct {
	Limit   float64
	Used    float64
	Free    Amount
	Missing int
}

type Limits struct {
	CPUCores    float64
	MemoryBytes float64
	DiskBytes   float64
}

type Map struct {
	CPU, Memory, Disk Total
	Blocks            []Block
}

func Build(vms []VM, limits Limits, now time.Time) Map {
	m := Map{
		CPU:    Total{Limit: limits.CPUCores},
		Memory: Total{Limit: limits.MemoryBytes},
		Disk:   Total{Limit: limits.DiskBytes},
		Blocks: make([]Block, 0, len(vms)),
	}
	seen := map[domain.RunID]bool{}
	for _, vm := range vms {
		if vm.Run != "" && seen[vm.Run] {
			continue
		}
		seen[vm.Run] = true
		m.CPU.add(vm.CPU)
		m.Memory.add(vm.Memory)
		m.Disk.add(vm.Disk)
		m.Blocks = append(m.Blocks, Block{VM: vm, Parts: parts(vm, now)})
	}
	m.CPU.settle()
	m.Memory.settle()
	m.Disk.settle()
	return m
}

func (t *Total) add(a Amount) {
	if a.OK() {
		t.Used += a.Value
	} else {
		t.Missing++
	}
}

func (t *Total) settle() {
	if t.Limit <= 0 {
		t.Free = Missing(NoLimit)
		return
	}
	if t.Missing > 0 {
		t.Free = Missing(NoReading)
		return
	}
	t.Free = Known(max(0, t.Limit-t.Used))
}

// parts splits an awake VM between its groups. A paused or stopped VM's
// guest reports nothing, so it stays whole.
func parts(vm VM, now time.Time) []Part {
	if vm.State != Awake || len(vm.Helpers) == 0 {
		return nil
	}
	var order []domain.RunID
	by := map[domain.RunID][]HelperSample{}
	for _, s := range vm.Helpers {
		if _, seen := by[s.Run]; !seen {
			order = append(order, s.Run)
		}
		by[s.Run] = append(by[s.Run], s)
	}
	var assignedCPU float64
	out := make([]Part, 0, len(order)+1)
	shared := Part{Kind: SharedPart, CPU: vm.CPU, Memory: vm.Memory, Disk: vm.Disk}
	for _, run := range order {
		samples := by[run]
		last := samples[len(samples)-1]
		p := Part{Kind: HelperPart, Run: run, CPU: Missing(NotMeasured), Memory: Missing(NotMeasured), Disk: Missing(NotMeasured)}
		if run == vm.Run {
			p.Kind = ParentPart
		}
		if !last.At.After(now) && now.Sub(last.At) <= helperFresh {
			if vm.CPU.OK() {
				p.CPU = groupCPU(samples, vm.CPUFrom, vm.CPUTo)
			}
			if last.MemoryBytes != nil {
				p.Memory = Known(float64(*last.MemoryBytes))
			}
		}
		if last.TreeBytes >= 0 && !last.TreeAt.After(now) && !last.TreeAt.IsZero() && now.Sub(last.TreeAt) <= treeFresh {
			p.Disk = Known(float64(last.TreeBytes))
		}
		if p.CPU.OK() {
			assignedCPU += p.CPU.Value
		}
		shared.CPU = less(shared.CPU, p.CPU)
		shared.Memory = less(shared.Memory, p.Memory)
		shared.Disk = less(shared.Disk, p.Disk)
		out = append(out, p)
	}
	// Even a small offset can put a burst in only the guest's window.
	if assignedCPU > vm.CPU.Value {
		for i := range out {
			out[i].CPU = Missing(NotMeasured)
		}
		shared.CPU = Missing(NotMeasured)
	}
	return append(out, shared)
}

// less is rest without part, never under zero: a guest's figure can pass
// its VM's host figure by the time between the two readings. It is
// missing when either is.
func less(rest, part Amount) Amount {
	if !rest.OK() {
		return rest
	}
	if !part.OK() {
		return part
	}
	return Known(max(0, rest.Value-part.Value))
}

// groupCPU compares readings nearest the VM's two endpoints. Allow one
// tick of skew per minute, proportionally less for a shorter VM window.
func groupCPU(samples []HelperSample, from, to time.Time) Amount {
	window := to.Sub(from)
	if from.IsZero() || window <= 0 {
		return Missing(NotMeasured)
	}
	slack := min(helperSlack, window/6)
	nearest := func(at time.Time) int {
		index, best := -1, slack
		for i, s := range samples {
			if d := s.At.Sub(at).Abs(); d <= best {
				index, best = i, d
			}
		}
		return index
	}
	first, last := nearest(from), nearest(to)
	if first < 0 || first >= last {
		return Missing(NotMeasured)
	}
	span := samples[last].At.Sub(samples[first].At)
	if span.Microseconds() <= 0 || (span-window).Abs() > slack {
		return Missing(NotMeasured)
	}
	for i := first + 1; i <= last; i++ {
		a, b := samples[i-1], samples[i]
		if a.Incarnation == "" || a.Incarnation != b.Incarnation || a.CPUUsec == nil || b.CPUUsec == nil || *b.CPUUsec < *a.CPUUsec || !b.At.After(a.At) {
			return Missing(NotMeasured)
		}
	}
	used := *samples[last].CPUUsec - *samples[first].CPUUsec
	return Known(float64(used) / float64(span.Microseconds()))
}
