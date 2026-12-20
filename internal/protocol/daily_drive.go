package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

const (
	// MethodDailyDrive drives a session's development terminal or browser,
	// or keeps or deletes its captures, as the card of the same params
	// showed it, as the member's Assistant.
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
	DailyDriveBrowserOpen   = "browser_open"
	DailyDriveBrowserSteps  = "browser_steps"
	DailyDriveBrowserClose  = "browser_close"
	DailyDriveCapturesKeep  = "captures_keep"
	DailyDriveCapturesDrop  = "captures_delete"
)

// ErrorReasonDailyRefusal is the data.reason of a daily.drive refusal in
// the server's fixed words for the session as it is: a desktop preview
// shared, a shell ended, a session not awake or someone driving. Its message is the whole
// refusal, also when a card's approval reads it.
const ErrorReasonDailyRefusal = "daily_refusal"

// Kinds of DailyStep.
const (
	DailyStepResize = "resize"

	DailyStepNavigate = "navigate"
	DailyStepScroll   = "scroll"
	DailyStepViewport = "viewport"
	DailyStepWait     = "wait"
	DailyStepReset    = "reset"
)

// The refusals of a step only the member takes: one that clicks, chooses
// or types in a page, or waits on an element of one, and one that types
// into a terminal. A card never carries typed text.
const (
	DailyBrowserByHandRefusal  = MethodDailyDrive + ": only you click, choose or type in a page; do it in the session's Browser tab"
	DailyTerminalTypingRefusal = MethodDailyDrive + ": only you type into a terminal, in the session's Terminal tab; the Assistant starts, resizes and stops a terminal"
)

// DailyByHandRefusal is the refusal of a step of kind, waiting for
// condition, that only the member takes in the terminal or page action
// drives, or "" for any other step.
func DailyByHandRefusal(action, kind, condition string) string {
	is := func(names ...string) func(string) bool {
		return func(s string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, s) })
		}
	}
	if strings.HasPrefix(action, "browser_") {
		if is("click", "select_option", "fill", "key", "text", "type", "paste", "pointer", "touch", "select")(kind) ||
			(strings.EqualFold(kind, DailyStepWait) && is("visible", "hidden")(condition)) {
			return DailyBrowserByHandRefusal
		}
		return ""
	}
	if is("text", "type", "paste", "key", "mouse")(kind) {
		return DailyTerminalTypingRefusal
	}
	return ""
}

// dailyStepFields is a step's fields by name, and false when raw is not a
// JSON object or names a field twice or differently from a step's own
// field: the decoder matches names whatever their case and keeps the last,
// so such a step could be read two ways.
func dailyStepFields(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		token, err := dec.Token()
		name, isName := token.(string)
		var value json.RawMessage
		if err != nil || !isName || dec.Decode(&value) != nil {
			return nil, false
		}
		for seen := range fields {
			if strings.EqualFold(seen, name) {
				return nil, false
			}
		}
		for _, own := range dailyStepNames {
			if strings.EqualFold(own, name) && own != name {
				return nil, false
			}
		}
		fields[name] = value
	}
	return fields, true
}

// dailyStepNames are the names of a DailyStep's fields.
var dailyStepNames = func() []string {
	t := reflect.TypeFor[DailyStep]()
	names := make([]string, t.NumField())
	for i := range names {
		names[i], _, _ = strings.Cut(t.Field(i).Tag.Get("json"), ",")
	}
	return names
}()

// DailyDriveRefusal checks raw daily.drive params before they are decoded
// or anything is read: a step only the member takes, whatever the case of
// its kind or condition and whatever it names, is refused in the by-hand
// sentence; steps on an action that takes none, or of a kind the action
// does not take, are invalid, said after method.
func DailyDriveRefusal(method string, raw json.RawMessage) *Error {
	var shape struct {
		Action string            `json:"action"`
		Steps  []json.RawMessage `json:"steps"`
	}
	if json.Unmarshal(raw, &shape) != nil {
		return nil
	}
	kinds := make([]string, len(shape.Steps))
	for i, raw := range shape.Steps {
		step, ok := dailyStepFields(raw)
		if !ok {
			return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("%s: step %d is not a step; a step is a JSON object that names each field once, in lower case", method, i+1)}
		}
		var kind, condition string
		text := func(field string, into *string) bool {
			value, ok := step[field]
			return !ok || json.Unmarshal(value, into) == nil
		}
		if !text("kind", &kind) || !text("condition", &condition) {
			return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("%s: step %d is not a step; a step is a JSON object that names each field once, in lower case", method, i+1)}
		}
		kinds[i] = kind
		refusal := DailyByHandRefusal(shape.Action, kind, condition)
		for name := range step {
			if refusal == "" && strings.HasPrefix(shape.Action, "browser_") && slices.ContainsFunc([]string{"role", "name", "node_id", "values"}, func(f string) bool { return strings.EqualFold(f, name) }) {
				refusal = DailyBrowserByHandRefusal
			}
		}
		switch refusal {
		case DailyBrowserByHandRefusal:
			return &Error{Code: CodeDenied, Message: DailyBrowserByHandRefusal}
		case DailyTerminalTypingRefusal:
			return &Error{Code: CodeDenied, Message: DailyTerminalTypingRefusal}
		}
	}
	if len(shape.Steps) > 0 && shape.Action != DailyDriveTerminalSteps && shape.Action != DailyDriveBrowserSteps {
		return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("%s: %s takes no steps; only terminal_steps and browser_steps take steps", method, shape.Action)}
	}
	for i, kind := range kinds {
		switch {
		case shape.Action == DailyDriveTerminalSteps && kind != DailyStepResize:
			return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("%s: step %d is %q; a terminal step is a resize", method, i+1, kind)}
		case shape.Action == DailyDriveBrowserSteps && !slices.Contains([]string{DailyStepNavigate, DailyStepScroll, DailyStepViewport, DailyStepWait, DailyStepReset}, kind):
			return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("%s: step %d is %q; a browser step is navigate, scroll, viewport, wait or reset", method, i+1, kind)}
		}
	}
	return nil
}

// DailyNotesMaxBytes bounds the notes kept with captures, shown whole.
const DailyNotesMaxBytes = 2 << 10

// DailyDriveMaxSteps bounds the steps of one card, each shown whole.
const DailyDriveMaxSteps = 20

// DailyDriveParams is one card's action on a session's development
// terminal, browser or captures. terminal_start takes Cols and Rows and
// starts the account shell; terminal_steps takes Terminal and Steps;
// terminal_stop takes Terminal. browser_open takes URL; browser_steps
// takes Steps; browser_close takes nothing more. captures_keep takes
// Captures and Notes; captures_delete takes Captures. Incarnation, Page and
// Pin are the server's: the terminal or browser incarnation and the page
// the card showed and the digest of the card, which the call runs only
// while all still hold.
type DailyDriveParams struct {
	Action      string      `json:"action"`
	RunID       string      `json:"run_id"`
	Terminal    string      `json:"terminal_id,omitempty"`
	Cols        uint        `json:"cols,omitempty"`
	Rows        uint        `json:"rows,omitempty"`
	Steps       []DailyStep `json:"steps,omitempty"`
	URL         string      `json:"url,omitempty"`
	Captures    []string    `json:"capture_ids,omitempty"`
	Notes       string      `json:"notes,omitempty"`
	Incarnation string      `json:"incarnation,omitempty"`
	Page        string      `json:"page_id,omitempty"`
	Pin         string      `json:"pin,omitempty"`
}

// DailyStep is one step of a batch. A terminal step is a resize to Cols by
// Rows. A browser step navigates to URL or in Direction, scrolls by DeltaX
// and DeltaY, sets the viewport to Width by Height, waits for Condition,
// text or url with Match, or load, or resets the browser.
type DailyStep struct {
	Kind      string  `json:"kind"`
	Cols      uint    `json:"cols,omitempty"`
	Rows      uint    `json:"rows,omitempty"`
	URL       string  `json:"url,omitempty"`
	Direction string  `json:"direction,omitempty"`
	DeltaX    float64 `json:"delta_x,omitempty"`
	DeltaY    float64 `json:"delta_y,omitempty"`
	Width     int     `json:"width,omitempty"`
	Height    int     `json:"height,omitempty"`
	Condition string  `json:"condition,omitempty"`
	Match     string  `json:"match,omitempty"`
}

// DailyDriveResult is what a daily.drive did: the steps it sent of the
// batch's, and the terminal as it is after them, its incarnation cut as a
// card cuts it, or the packet that keeps the captures. Nothing of a page
// is in it.
type DailyDriveResult struct {
	Done     int          `json:"done"`
	Total    int          `json:"total"`
	Terminal *DevTerminal `json:"terminal,omitempty"`
	PacketID string       `json:"packet_id,omitempty"`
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
