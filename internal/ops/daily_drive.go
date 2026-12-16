package ops

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type driveStep struct {
	Kind      string   `json:"kind"`
	Cols      uint     `json:"cols,omitempty"`
	Rows      uint     `json:"rows,omitempty"`
	URL       string   `json:"url,omitempty"`
	Direction string   `json:"direction,omitempty"`
	Role      string   `json:"role,omitempty"`
	Name      string   `json:"name,omitempty" jsonschema:"a node the page shows once"`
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
	Cols     uint        `json:"cols,omitempty"`
	Rows     uint        `json:"rows,omitempty"`
	Steps    []driveStep `json:"steps,omitempty"`
	URL      string      `json:"url,omitempty"`
	Captures []string    `json:"capture_ids,omitempty"`
	Notes    string      `json:"notes,omitempty"`
}

func init() {
	op := opOf("aether_session_drive", "Drive a session's terminal or browser", "", false, "",
		"Start (the account shell), resize or stop a session's terminal; open, step or close its browser; keep or delete its captures.", driveSession).
		enum("action", protocol.DailyDriveTerminalStart, protocol.DailyDriveTerminalSteps, protocol.DailyDriveTerminalStop,
			protocol.DailyDriveBrowserOpen, protocol.DailyDriveBrowserSteps, protocol.DailyDriveBrowserClose,
			protocol.DailyDriveCapturesKeep, protocol.DailyDriveCapturesDrop).
		enum("steps.kind", protocol.DailyStepResize, protocol.DailyStepNavigate, protocol.DailyStepClick, protocol.DailyStepSelect,
			protocol.DailyStepScroll, protocol.DailyStepViewport, protocol.DailyStepWait, protocol.DailyStepReset).
		enum("steps.direction", "back", "forward", "reload").
		enum("steps.condition", "text", "url", "visible", "hidden", "load").
		hints(true, false).offer(TierConfirmed).behindAccess().calling(protocol.MethodDailyDrive)
	op.Daily = true
	Ops = append(Ops, op)
}

func driveSession(ctx context.Context, c calls, in driveInput) (string, any, error) {
	p := protocol.DailyDriveParams{Action: in.Action, RunID: in.RunID, Terminal: in.Terminal, Cols: in.Cols, Rows: in.Rows,
		URL: in.URL, Captures: in.Captures, Notes: in.Notes}
	for _, s := range in.Steps {
		p.Steps = append(p.Steps, protocol.DailyStep{Kind: s.Kind, Cols: s.Cols, Rows: s.Rows, URL: s.URL, Direction: s.Direction, Role: s.Role, Name: s.Name,
			Values: s.Values, DeltaX: s.DeltaX, DeltaY: s.DeltaY, Width: s.Width, Height: s.Height, Condition: s.Condition, Match: s.Match})
	}
	var out protocol.DailyDriveResult
	if err := c.act(ctx, protocol.MethodDailyDrive, p, &out); err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Done: %d of %d steps.", out.Done, out.Total), map[string]any{"write": writeDone, "result": out}, nil
}
