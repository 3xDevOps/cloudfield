package protocol

import "encoding/json"

const (
	// MethodDailyDrive starts, resizes or stops a session's
	// development terminal as the card of the same params showed it, as the
	// member's Assistant.
	MethodDailyDrive = "daily.drive"
	// MethodDailyDriveCard reads the card of a daily.drive
	// and its params pinned to what the card shows. It changes nothing.
	MethodDailyDriveCard = "daily.drive.card"
	// MethodDailyDriveStop ends the batch a running card of the
	// member's runs: the card's Stop button.
	MethodDailyDriveStop = "daily.drive.stop"
)

// Actions of DailyDriveParams.
const (
	DailyDriveTerminalStart = "terminal_start"
	DailyDriveTerminalSteps = "terminal_steps"
	DailyDriveTerminalStop  = "terminal_stop"
)

// Kinds of DailyStep.
const (
	DailyStepResize = "resize"
)

// DailyDriveMaxSteps bounds the steps of one card, each shown whole.
const DailyDriveMaxSteps = 20

// DailyDriveParams is one card's action on a session's development
// terminal. terminal_start takes Cols and Rows and starts the account
// shell; terminal_steps takes Terminal and Steps; terminal_stop takes
// Terminal. Incarnation and Pin are the server's: the terminal
// incarnation the card showed and the digest of the card, which the call
// runs only while both still hold.
type DailyDriveParams struct {
	Action      string      `json:"action"`
	RunID       string      `json:"run_id"`
	Terminal    string      `json:"terminal_id,omitempty"`
	Cols        uint        `json:"cols,omitempty"`
	Rows        uint        `json:"rows,omitempty"`
	Steps       []DailyStep `json:"steps,omitempty"`
	Incarnation string      `json:"incarnation,omitempty"`
	Pin         string      `json:"pin,omitempty"`
}

// DailyStep is one step of a batch: a resize to Cols by Rows.
type DailyStep struct {
	Kind string `json:"kind"`
	Cols uint   `json:"cols,omitempty"`
	Rows uint   `json:"rows,omitempty"`
}

// DailyDriveResult is what a daily.drive did: the steps it sent
// of the batch's, and the terminal as it is after them, its incarnation
// cut as a card cuts it.
type DailyDriveResult struct {
	Done     int          `json:"done"`
	Total    int          `json:"total"`
	Terminal *DevTerminal `json:"terminal,omitempty"`
}

// DailyDriveCardResult is the card of a daily.drive and its params
// pinned to that card.
type DailyDriveCardResult struct {
	Params json.RawMessage `json:"params"`
	Card   DailyCard       `json:"card"`
}

// DailyDriveStopParams names the running card whose batch to end.
type DailyDriveStopParams struct {
	CardID string `json:"card_id"`
}

// DailyDriveStopResult reports whether a batch of that card was running.
type DailyDriveStopResult struct {
	Stopped bool `json:"stopped"`
}
