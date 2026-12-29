package teamlimit

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

// Held follows one team's slice from reading to reading and finds the
// stretches in which its vCPU quota held it back.
type Held struct {
	prev     sysstats.CgroupCPUStat
	havePrev bool
	since    time.Time
	last     time.Time
	told     bool
}

// HeldState is what one reading says.
type HeldState struct {
	// Held is true when the quota stopped the slice in at least half of
	// the periods since the reading before.
	Held bool
	// Since is when the current stretch began, or zero outside one.
	Since time.Time
	// Tell is true once a stretch, on the first held reading at least
	// HeldAfter into it.
	Tell bool
}

// Observe takes the slice's CPU counters read at now.
func (h *Held) Observe(now time.Time, cpu sysstats.CgroupCPUStat, s Settings) HeldState {
	prev, had := h.prev, h.havePrev
	h.prev, h.havePrev = cpu, true
	// Counters that went back belong to a new slice of the same name.
	held := had && cpu.Periods > prev.Periods && cpu.Throttled >= prev.Throttled &&
		(cpu.Throttled-prev.Throttled)*2 >= cpu.Periods-prev.Periods
	switch {
	case held:
		if h.since.IsZero() {
			h.since = now
		}
		h.last = now
	case !h.since.IsZero() && now.Sub(h.last) >= s.HeldGap:
		h.since, h.told = time.Time{}, false
	}
	st := HeldState{Held: held, Since: h.since}
	if held && !h.told && now.Sub(h.since) >= s.HeldAfter {
		h.told, st.Tell = true, true
	}
	return st
}
