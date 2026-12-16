package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type driveStep struct {
	Kind      string   `json:"kind" jsonschema:"resize; navigate, click, select_option, scroll, viewport, wait, reset"`
	Cols      int      `json:"cols,omitempty"`
	Rows      int      `json:"rows,omitempty"`
	URL       string   `json:"url,omitempty"`
	Direction string   `json:"direction,omitempty"`
	Role      string   `json:"role,omitempty"`
	Name      string   `json:"name,omitempty"`
	Values    []string `json:"values,omitempty"`
	DeltaX    float64  `json:"delta_x,omitempty"`
	DeltaY    float64  `json:"delta_y,omitempty"`
	Width     int      `json:"width,omitempty"`
	Height    int      `json:"height,omitempty"`
	Condition string   `json:"condition,omitempty"`
	Match     string   `json:"match,omitempty"`
}

type driveInput struct {
	Action   string      `json:"action"`
	RunID    string      `json:"run_id"`
	Terminal string      `json:"terminal_id,omitempty"`
	Cols     int         `json:"cols,omitempty"`
	Rows     int         `json:"rows,omitempty"`
	Steps    []driveStep `json:"steps,omitempty"`
	URL      string      `json:"url,omitempty"`
	Captures []string    `json:"capture_ids,omitempty"`
	Notes    string      `json:"notes,omitempty"`
}

func init() {
	op := opOf("aether_session_drive", "Drive a session's terminal or browser", "", false, "",
		"A session's terminal (account shell only), browser and captures.", driveSession).
		enum("action", protocol.DailyDriveTerminalStart, protocol.DailyDriveTerminalSteps, protocol.DailyDriveTerminalStop,
			protocol.DailyDriveBrowserOpen, protocol.DailyDriveBrowserSteps, protocol.DailyDriveBrowserClose,
			protocol.DailyDriveCapturesKeep, protocol.DailyDriveCapturesDrop).
		enum("steps.direction", "back", "forward", "reload").
		enum("steps.condition", "text", "url", "visible", "hidden", "load").
		hints(true, false).offer(TierConfirmed).behindAccess().calling(protocol.MethodDailyDrive).checking(checkDriveSteps, "steps")
	op.Daily = true
	Ops = append(Ops, op)
}

// checkDriveSteps refuses, before the steps are decoded, a step that would
// type, in the same words daily.drive does, and a step of a kind or with a
// field a card does not take. No typed text is passed on.
func checkDriveSteps(args map[string]json.RawMessage) error {
	var action string
	var steps []map[string]json.RawMessage
	if json.Unmarshal(args["action"], &action) != nil || json.Unmarshal(args["steps"], &steps) != nil {
		return nil
	}
	fields := map[string]bool{}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[driveStep]()) {
		fields[strings.Split(f.Tag.Get("json"), ",")[0]] = true
	}
	for i, step := range steps {
		var kind string
		_ = json.Unmarshal(step["kind"], &kind)
		refusal := protocol.DailyTypingRefusal(action, strings.ToLower(kind))
		for field := range step {
			if refusal == "" && !fields[field] {
				refusal = protocol.DailyTypingRefusal(action, "text")
			}
		}
		if refusal != "" {
			return &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
		}
		if !slices.Contains([]string{protocol.DailyStepResize, protocol.DailyStepNavigate, protocol.DailyStepClick, protocol.DailyStepSelect,
			protocol.DailyStepScroll, protocol.DailyStepViewport, protocol.DailyStepWait, protocol.DailyStepReset}, kind) {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf(
				"aether_session_drive: step %d is %q; a step is resize, or navigate, click, select_option, scroll, viewport, wait or reset", i+1, kind)}
		}
	}
	return nil
}

func driveSession(ctx context.Context, c calls, in driveInput) (string, any, error) {
	sizes := []int{in.Cols, in.Rows}
	for _, s := range in.Steps {
		sizes = append(sizes, s.Cols, s.Rows)
	}
	if slices.ContainsFunc(sizes, func(n int) bool { return n < 0 }) {
		return "", nil, fmt.Errorf("aether_session_drive: cols and rows are 1 to %d", protocol.MaxDevTerminalDimension)
	}
	p := protocol.DailyDriveParams{Action: in.Action, RunID: in.RunID, Terminal: in.Terminal, Cols: uint(in.Cols), Rows: uint(in.Rows),
		URL: in.URL, Captures: in.Captures, Notes: in.Notes}
	for _, s := range in.Steps {
		p.Steps = append(p.Steps, protocol.DailyStep{Kind: s.Kind, Cols: uint(s.Cols), Rows: uint(s.Rows), URL: s.URL, Direction: s.Direction, Role: s.Role, Name: s.Name,
			Values: s.Values, DeltaX: s.DeltaX, DeltaY: s.DeltaY, Width: s.Width, Height: s.Height, Condition: s.Condition, Match: s.Match})
	}
	var out protocol.DailyDriveResult
	if err := c.act(ctx, protocol.MethodDailyDrive, p, &out); err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Done: %d of %d steps.", out.Done, out.Total), map[string]any{"write": writeDone, "result": out}, nil
}
