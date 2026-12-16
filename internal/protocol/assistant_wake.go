package protocol

import "time"

// AssistantWakeStatus is what a member's Assistant does on its own while
// they are away: the turn running now, a fault that keeps it from looking
// at their needs, turns it stopped that they have not seen, and every
// standing reason no turn starts.
type AssistantWakeStatus struct {
	Running *AssistantWakeRun   `json:"running,omitempty"`
	Fault   *AssistantWakeFault `json:"fault,omitempty"`
	Stopped []AssistantWakeStop `json:"stopped,omitempty"`
	Held    []AssistantWakeHeld `json:"held,omitempty"`
}

// AssistantWakeRun is a turn running now, for the session tree RunID.
type AssistantWakeRun struct {
	BatchID   string    `json:"batch_id"`
	RunID     string    `json:"run_id"`
	StartedAt time.Time `json:"started_at"`
}

// AssistantWakeFault is why the Assistant has not looked at Needs of the
// member's needs: Error is the real error, as is.
type AssistantWakeFault struct {
	Error     string     `json:"error"`
	Since     time.Time  `json:"since"`
	NextTryAt *time.Time `json:"next_try_at,omitempty"`
	Needs     int        `json:"needs"`
}

// AssistantWakeStop is a turn stopped because its steps needed the member:
// Tried names each, such as "run.inject parked".
type AssistantWakeStop struct {
	BatchID string    `json:"batch_id"`
	RunID   string    `json:"run_id"`
	Tried   []string  `json:"tried"`
	At      time.Time `json:"at"`
}

// The reasons no turn starts for a member, in AssistantWakeHeld.Reason.
const (
	AssistantWakeHeldSignedOut   = "signed_out"
	AssistantWakeHeldUnsupported = "unsupported"
	AssistantWakeHeldUsageLimit  = "usage_limit"
	AssistantWakeHeldBudget      = "budget"
	AssistantWakeHeldOff         = "held_off"
	AssistantWakeHeldPaused      = "paused"
)

// AssistantWakeHeld is a standing reason no turn starts: Text in server
// words, since when, until when where that is known, and Needs, the
// member's needs recorded since then that reached them without a pick.
type AssistantWakeHeld struct {
	Reason string     `json:"reason"`
	Text   string     `json:"text"`
	Since  time.Time  `json:"since"`
	Until  *time.Time `json:"until,omitempty"`
	Needs  int        `json:"needs"`
}
