package protocol

// MethodRunHeld reads what held a session's VM back for CPU over about the
// last minute. Params are RunIDParams.
const MethodRunHeld = "run.held"

// RunHeld is the reply to run.held. Lines are the sentences to show, empty
// when nothing held the VM back, the VM is idle, frozen or asleep, or the
// session does not run in a VM. The figures behind them are absent until
// the server has read the VM for 30 seconds.
type RunHeld struct {
	Lines            []string `json:"lines"`
	WindowSeconds    int      `json:"window_seconds,omitempty"`
	Periods          uint64   `json:"periods,omitempty"`
	ThrottledPeriods uint64   `json:"throttled_periods,omitempty"`
	LimitCPUs        float64  `json:"limit_cpus,omitempty"`
	CPUWaitedPercent *float64 `json:"cpu_waited_percent,omitempty"`
}
