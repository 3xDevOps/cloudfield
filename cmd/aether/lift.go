package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const runLiftUsage = "usage: cloudfield session lift [--undo] <session-id>"

// runLift lets a carried session merge its own pull request, or with
// --undo makes its merges requests to you again.
func runLift(args []string) error {
	fs := newFlagSet("session lift")
	undo := fs.Bool("undo", false, "make the session ask you before merging again")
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
	method, done := protocol.MethodCarryLift, "Session %s may merge its pull request; it stays carried.\n"
	if undo {
		method, done = protocol.MethodCarryLiftUndo, "Session %s asks you before merging again.\n"
	}
	if err := c.Call(method, protocol.RunIDParams{RunID: runID}, nil); err != nil {
		return runNotFound(runID, err)
	}
	_, err := fmt.Fprintf(w, done, runID)
	return err
}
