package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "kill",
		short:   "end a session now, a live one as abandoned: its work is committed to its branch, then its sandbox is removed with the files git ignores; cloudfield resume reopens it in a new one",
		usage:   "cloudfield kill <session-id>",
		example: "cloudfield kill run-d6ay38tj8j",
		run:     runKill,
	})
}

func runKill(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: cloudfield kill <session-id>"))
	}
	return withControl(func(c *protocol.Client) error {
		return killSession(c, os.Stdout, args[0])
	})
}

func killSession(c *protocol.Client, w io.Writer, runID string) error {
	if err := c.Call(protocol.MethodRunKill, protocol.RunIDParams{RunID: runID}, nil); err != nil {
		return runNotFound(runID, err)
	}
	r, err := getRun(c, runID)
	if err != nil {
		return fmt.Errorf("%s session %s succeeded; reading its status failed: %w", protocol.MethodRunKill, runID, err)
	}
	return printEnd(w, r)
}

// printEnd says how r stands after a call that ends it: its status and
// each branch its end did not publish, or the step of the end that, on the
// server, saves its work and removes its sandbox.
func printEnd(w io.Writer, r protocol.Run) error {
	if ending(r.Sandbox) {
		_, err := fmt.Fprintf(w, named("session %s ending: %s; the server finishes it, and cloudfield sessions %s shows the outcome\n"), r.ID, r.Sandbox.Step, r.ID)
		return err
	}
	if _, err := fmt.Fprintf(w, "session %s %s\n", r.ID, r.Status); err != nil {
		return err
	}
	for _, p := range r.PublishRefusals {
		if _, err := fmt.Fprintf(w, "session %s: %s is not published: %s\n", r.ID, printable(p.Branch), refusalWords(p)); err != nil {
			return err
		}
	}
	return printPublishErrors(w, r.ID, r.PublishRefusals, false)
}
