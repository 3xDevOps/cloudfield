package teamlimit

import (
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

// Both workers must report memory.max in 4 KiB pages.
const memoryStep = 4 << 10

// Demand describes one worker in a pair in stable worker ID order.
// Floor holds the CPU already reserved and the smallest safe memory cap,
// including guard headroom. Count a waiting start in Want until confirmed.
type Demand struct {
	Floor, Want Limits
}

// Split divides each finite ceiling between two active workers. Recompute
// from one team snapshot, never treating an absent reading as an idle VM.
func Split(total Limits, workers [2]Demand) ([2]Limits, error) {
	var out [2]Limits
	if total.CPUMilliCores < 0 || total.CPUMilliCores%quotaStep != 0 || total.MemoryBytes < 0 ||
		total.MemoryBytes > 0 && total.MemoryBytes < 2*memoryStep {
		return out, errors.New("team limit: invalid total")
	}
	// systemd takes whole percentages of one core.
	cpu, err := divide(total.CPUMilliCores/quotaStep, workers[0].Floor.CPUMilliCores, workers[1].Floor.CPUMilliCores, workers[0].Want.CPUMilliCores, workers[1].Want.CPUMilliCores, quotaStep)
	if err != nil {
		return out, fmt.Errorf("team limit: CPU: %w", err)
	}
	memory, err := divide(total.MemoryBytes/memoryStep, workers[0].Floor.MemoryBytes, workers[1].Floor.MemoryBytes, workers[0].Want.MemoryBytes, workers[1].Want.MemoryBytes, memoryStep)
	if err != nil {
		return out, fmt.Errorf("team limit: memory: %w", err)
	}
	for i := range out {
		out[i] = Limits{CPUMilliCores: cpu[i] * quotaStep, MemoryBytes: memory[i] * memoryStep}
	}
	return out, nil
}

// divide reserves both floors before sharing the remainder. Give unused
// capacity to the busier worker, then divide any spare capacity evenly.
func divide(units, floorA, floorB, wantA, wantB, unit int64) ([2]int64, error) {
	if floorA < 0 || floorB < 0 || wantA < floorA || wantB < floorB {
		return [2]int64{}, errors.New("invalid demand")
	}
	if units == 0 {
		return [2]int64{}, nil
	}
	round := func(n int64) int64 {
		if n == 0 {
			return 1
		}
		return 1 + (n-1)/unit
	}
	a, b := round(floorA), round(floorB)
	if a > units || b > units-a {
		return [2]int64{}, errors.New("workers' floors exceed the limit")
	}
	left := units - a - b
	needA, needB := round(wantA)-a, round(wantB)-b
	takeA, takeB := min(needA, left/2), min(needB, left-left/2)
	spare := left - takeA - takeB
	if takeA < needA {
		takeA += min(spare, needA-takeA)
	} else {
		takeB += min(spare, needB-takeB)
	}
	a += takeA + (left-takeA-takeB)/2
	return [2]int64{a, units - a}, nil
}

// PartShape checks a received part against the worker's own verified
// total. Reservation weight comes from local admission.
func (s Settings) PartShape(total, part Limits, reserved int64) (teamslice.Shape, error) {
	if reserved < 0 || part.CPUMilliCores%quotaStep != 0 ||
		part.CPUMilliCores > total.CPUMilliCores || (part.CPUMilliCores == 0) != (total.CPUMilliCores == 0) ||
		part.CPUMilliCores > 0 && part.CPUMilliCores < reserved ||
		part.MemoryBytes%memoryStep != 0 || part.MemoryBytes > total.MemoryBytes || (part.MemoryBytes == 0) != (total.MemoryBytes == 0) {
		return teamslice.Shape{}, errors.New("team limit: invalid worker part")
	}
	return s.Shape(reserved, part)
}

// Allocation is a paired snapshot for a fixed team and ordered worker pair.
// Revision must increase across transfers, including after recovery.
type Allocation struct {
	Revision uint64
	Parts    [2]Limits
}

// SplitPlan has one outstanding allocation. Serialize access per team.
type SplitPlan struct {
	total   Limits
	pending Allocation
}

// NewSplitPlan starts from a fenced, confirmed pair under a fixed policy.
func NewSplitPlan(total Limits, current Allocation) (*SplitPlan, error) {
	a, b := current.Parts[0], current.Parts[1]
	if current.Revision == 0 || total.CPUMilliCores%quotaStep != 0 {
		return nil, errors.New("team limit: invalid split baseline")
	}
	for _, p := range current.Parts {
		if _, err := (Settings{}).PartShape(total, p, 0); err != nil {
			return nil, err
		}
	}
	if a.CPUMilliCores > total.CPUMilliCores-b.CPUMilliCores || a.MemoryBytes > total.MemoryBytes-b.MemoryBytes {
		return nil, errors.New("team limit: overlapping parts")
	}
	return &SplitPlan{total: total, pending: current}, nil
}

// Next requires readback from both workers at the pending revision.
// Reissue the same pending allocation on a lost reply. Never infer release
// from a timeout. Each worker must fence older revisions before confirming.
func (p *SplitPlan) Next(confirmed Allocation, workers [2]Demand) (Allocation, error) {
	if confirmed != p.pending || confirmed.Revision == 0 || confirmed.Revision == ^uint64(0) {
		return Allocation{}, errors.New("team limit: unconfirmed or exhausted split revision")
	}
	target, err := Split(p.total, workers)
	if err != nil {
		return Allocation{}, err
	}
	// Either worker may apply first. Use already released room even if
	// changing demand calls for another reduction in the same revision.
	for i := range target {
		peer := confirmed.Parts[1-i]
		cpu := p.total.CPUMilliCores - peer.CPUMilliCores
		memory := (p.total.MemoryBytes - peer.MemoryBytes) / memoryStep * memoryStep
		target[i].CPUMilliCores = min(target[i].CPUMilliCores, cpu)
		target[i].MemoryBytes = min(target[i].MemoryBytes, memory)
		// CPU reservations wait for admission. Memory use can grow past
		// the guard line while the peer is still releasing capacity.
		if p.total.CPUMilliCores > 0 && target[i].CPUMilliCores < workers[i].Floor.CPUMilliCores {
			return Allocation{}, errors.New("team limit: CPU reservation needs unconfirmed capacity")
		}
	}
	if target != confirmed.Parts {
		p.pending = Allocation{confirmed.Revision + 1, target}
	}
	return p.pending, nil
}
