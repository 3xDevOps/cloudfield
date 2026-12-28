package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const runLiftUsage = "usage: cloudfield session lift [--undo] <session-id>   (every session of its tree)"

// runLift lets the sessions of a carried session's tree merge their pull
// requests, or with --undo makes their merges requests to you again.
func runLift(args []string) error {
	fs := newFlagSet("session lift")
	undo := fs.Bool("undo", false, "make the sessions of its tree ask you before merging again")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(named(runLiftUsage))
	}
	return withControl(func(c *protocol.Client) error {
		return liftSession(c, os.Stdout, fs.Arg(0), *undo)
	})
}

func liftSession(c *protocol.Client, w io.Writer, runID string, undo bool) error {
	method, done := protocol.MethodCarryLift, "Session %[1]s and every other session of its tree may merge their pull requests with your GitHub login; they stay carried. To stop: cloudfield session lift --undo %[1]s\n"
	if undo {
		method, done = protocol.MethodCarryLiftUndo, "Session %[1]s and every other session of its tree ask you before merging again.\n"
	}
	if err := c.Call(method, protocol.RunIDParams{RunID: runID}, nil); err != nil {
		return runNotFound(runID, err)
	}
	_, err := fmt.Fprintf(w, done, runID)
	return err
}
