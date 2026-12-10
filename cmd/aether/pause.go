package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "pause",
		short:   "pause a session",
		usage:   "cloudfield pause <session-id>",
		example: "cloudfield pause run-d6ay38tj8j",
		run:     runPause,
	})
}

func runPause(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: cloudfield pause <session-id>"))
	}
	return withControl(func(c *protocol.Client) error {
		_, err := actOnRun(c, os.Stdout, protocol.MethodRunPause, args[0])
		return err
	})
}

// actOnRun calls method on runID, then prints and returns the session as it
// is after.
func actOnRun(c *protocol.Client, w io.Writer, method, runID string) (protocol.Run, error) {
	if err := c.Call(method, protocol.RunIDParams{RunID: runID}, nil); err != nil {
		return protocol.Run{}, runNotFound(runID, err)
	}
	r, err := getRun(c, runID)
	if err != nil {
		return protocol.Run{}, fmt.Errorf("%s session %s succeeded; reading its status failed: %w", method, runID, err)
	}
	status := r.Status
	if r.Paused {
		status = "paused"
	}
	_, err = fmt.Fprintf(w, "session %s %s\n", r.ID, status)
	return r, err
}
