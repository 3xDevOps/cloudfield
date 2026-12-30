package teamlimit

import (
	"math"
	"time"
)

// Growth follows one unshared session VM for one boot. The caller serializes
// observations with reservations and retries of an outstanding increase.
type Growth struct {
	last, since  time.Time
	limit, kills uint64
	proposed     bool
}

type GrowthSample struct {
	Used, Limit, Ceiling uint64 // Session working set, measured limit and boot ceiling in bytes.
	Kills                uint64 // Monotonic count of kills attributed to this session's limit.
	TeamRoom, WorkerRoom uint64 // Additional host bytes after guards, reserves and other claims.
	HostDelta            uint64 // Host bytes for the step including guest and unit overhead.
	GuardClear           bool
}

type GrowthDecision struct {
	Measured uint64
	Target   uint64 // Proposed bytes, zero until a step qualifies and fits.
	Blocked  string
}

// Observe proposes at most one step per measured limit. Only a subsequent
// reading can confirm an increase.
func (g *Growth) Observe(now time.Time, s GrowthSample) GrowthDecision {
	const step = 4 << 30
	d := GrowthDecision{Measured: s.Limit}
	gap := now.Sub(g.last)
	if gap > 0 {
		g.last = now
	}
	if gap <= 0 || s.Limit == 0 || s.Limit < g.limit || s.Kills < g.kills ||
		s.Used > s.Limit || s.Ceiling == 0 || s.HostDelta < step {
		g.since = time.Time{}
		d.Blocked = "missing measurement"
		return d
	}

	killed := g.limit == s.Limit && s.Kills > g.kills
	if g.limit != s.Limit {
		g.proposed = false
	}
	if g.limit != s.Limit || g.kills != s.Kills || gap > 5*time.Second {
		g.since = time.Time{}
	}
	g.limit, g.kills = s.Limit, s.Kills
	if g.proposed {
		return d
	}
	if s.Used < s.Limit-s.Limit/10 {
		g.since = time.Time{}
	} else if g.since.IsZero() {
		g.since = now
	}
	if !killed && (g.since.IsZero() || now.Sub(g.since) < 10*time.Second) {
		return d
	}

	// The VM runtime takes a signed byte count.
	switch {
	case s.Limit > math.MaxInt64-step || s.Limit+step > s.Ceiling:
		d.Blocked = "session memory ceiling"
	case !s.GuardClear:
		d.Blocked = "memory guard"
	case s.TeamRoom < s.HostDelta:
		d.Blocked = "team memory limit"
	case s.WorkerRoom < s.HostDelta:
		d.Blocked = "worker memory"
	default:
		d.Target = s.Limit + step
		g.proposed = true
	}
	return d
}
