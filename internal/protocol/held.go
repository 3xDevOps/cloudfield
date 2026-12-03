package protocol

// MethodRunHeld reads what held a session's VM back for CPU over about the
// last minute, and for memory. Params are RunIDParams.
const MethodRunHeld = "run.held"

// RunHeld is the reply to run.held. Lines are the sentences to show, empty
// when nothing held the VM back or the session does not run in a VM. The
// CPU figures are absent until the server has read the VM for 30 seconds,
// and while it is idle, frozen or asleep. FrozenSince is set while the
// memory brake keeps the VM frozen, FrozenBeforeRestart instead when a
// server before this one froze it; MemorySavedAt while the VM sleeps saved
// to disk for memory. LastFrozen and LastMemorySave are the last freeze and
// save for memory that ended within the last hour. Times are RFC 3339.
type RunHeld struct {
	Lines               []string  `json:"lines"`
	WindowSeconds       int       `json:"window_seconds,omitempty"`
	Periods             uint64    `json:"periods,omitempty"`
	ThrottledPeriods    uint64    `json:"throttled_periods,omitempty"`
	LimitCPUs           float64   `json:"limit_cpus,omitempty"`
	CPUWaitedPercent    *float64  `json:"cpu_waited_percent,omitempty"`
	FrozenSince         *string   `json:"frozen_since,omitempty"`
	FrozenBeforeRestart bool      `json:"frozen_before_restart,omitempty"`
	LastFrozen          *HeldSpan `json:"last_frozen,omitempty"`
	MemorySavedAt       *string   `json:"memory_saved_at,omitempty"`
	LastMemorySave      *HeldSpan `json:"last_memory_save,omitempty"`
}

// HeldSpan is when a freeze or a save for memory began and ended.
type HeldSpan struct {
	From string `json:"from"`
	To   string `json:"to"`
}
