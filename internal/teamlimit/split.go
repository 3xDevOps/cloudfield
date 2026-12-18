package teamlimit

import (
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// Demand describes one worker in a pair in stable worker ID order.
// Floor holds the reserved CPU and the memory the guard cannot release.
// Want includes that floor. A throttled slice can request the full CPU
// ceiling even when its measured usage is low.
type Demand struct {
	Floor, Want Limits
}

// Split divides each finite ceiling between two active workers. Recompute
// from one team snapshot, never treating an absent reading as an idle VM.
func Split(total Limits, workers [2]Demand) ([2]Limits, error) {
	var out [2]Limits
	if total.CPUMilliCores < 0 || total.CPUMilliCores%quotaStep != 0 || total.MemoryBytes < 0 {
		return out, errors.New("team limit: invalid total")
	}
	// systemd takes whole percentages of one core.
	cpu, err := divide(total.CPUMilliCores/quotaStep, workers[0].Floor.CPUMilliCores, workers[1].Floor.CPUMilliCores, workers[0].Want.CPUMilliCores, workers[1].Want.CPUMilliCores, quotaStep)
	if err != nil {
		return out, fmt.Errorf("team limit: CPU: %w", err)
	}
	memory, err := divide(total.MemoryBytes, workers[0].Floor.MemoryBytes, workers[1].Floor.MemoryBytes, workers[0].Want.MemoryBytes, workers[1].Want.MemoryBytes, 1)
	if err != nil {
		return out, fmt.Errorf("team limit: memory: %w", err)
	}
	for i := range out {
		out[i] = Limits{CPUMilliCores: cpu[i] * quotaStep, MemoryBytes: memory[i]}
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
		part.MemoryBytes > total.MemoryBytes || (part.MemoryBytes == 0) != (total.MemoryBytes == 0) {
		return teamslice.Shape{}, errors.New("team limit: invalid worker part")
	}
	return s.Shape(reserved, part)
}

// NextSplit uses the last confirmed limits from both workers. A reduction
// must be confirmed before the other worker gets the released capacity,
// even if CPU and memory move in opposite directions. After a lost reply
// refresh both readings before recomputing.
func NextSplit(total Limits, workers [2]Demand, current [2]*Limits) ([2]Limits, error) {
	if current[0] == nil || current[1] == nil {
		return [2]Limits{}, errors.New("team limit: missing worker reading")
	}
	target, err := Split(total, workers)
	if err != nil {
		return [2]Limits{}, err
	}
	lower := func(have, want int64) int64 {
		if have == 0 || want > 0 && want < have {
			return want
		}
		return have
	}
	var reduced [2]Limits
	changed := false
	for i, have := range current {
		if have.CPUMilliCores < 0 || have.MemoryBytes < 0 || have.CPUMilliCores%quotaStep != 0 {
			return [2]Limits{}, errors.New("team limit: invalid worker reading")
		}
		reduced[i] = Limits{CPUMilliCores: lower(have.CPUMilliCores, target[i].CPUMilliCores), MemoryBytes: lower(have.MemoryBytes, target[i].MemoryBytes)}
		changed = changed || reduced[i] != *have
	}
	if changed {
		return reduced, nil
	}
	return target, nil
}
