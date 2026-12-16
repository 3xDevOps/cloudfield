package ops

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type driveStep struct {
	Kind string `json:"kind"`
	Cols uint   `json:"cols,omitempty"`
	Rows uint   `json:"rows,omitempty"`
}

type driveInput struct {
	Action   string      `json:"action"`
	RunID    string      `json:"run_id"`
	Terminal string      `json:"terminal_id,omitempty"`
	Cols     uint        `json:"cols,omitempty"`
	Rows     uint        `json:"rows,omitempty"`
	Steps    []driveStep `json:"steps,omitempty"`
}

func init() {
	op := opOf("aether_session_drive", "Drive a session's terminal", "", false, "",
		"Start (the account shell), resize (steps, at most 20) or stop a session's development terminal.", driveSession).
		enum("action", protocol.DailyDriveTerminalStart, protocol.DailyDriveTerminalSteps, protocol.DailyDriveTerminalStop).
		enum("steps.kind", protocol.DailyStepResize).
		hints(true, false).offer(TierConfirmed).behindAccess().calling(protocol.MethodDailyDrive)
	op.Daily = true
	Ops = append(Ops, op)
}

func driveSession(ctx context.Context, c calls, in driveInput) (string, any, error) {
	p := protocol.DailyDriveParams{Action: in.Action, RunID: in.RunID, Terminal: in.Terminal, Cols: in.Cols, Rows: in.Rows}
	for _, s := range in.Steps {
		p.Steps = append(p.Steps, protocol.DailyStep{Kind: s.Kind, Cols: s.Cols, Rows: s.Rows})
	}
	var out protocol.DailyDriveResult
	if err := c.act(ctx, protocol.MethodDailyDrive, p, &out); err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Done: %d of %d steps.", out.Done, out.Total), map[string]any{"write": writeDone, "result": out}, nil
}
