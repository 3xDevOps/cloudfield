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
		name:    "republish",
		short:   "publish to its workspace now the unpublished branches of a session that has no sandbox, as the server's hourly try does",
		usage:   "cloudfield republish <session-id>",
		example: "cloudfield republish run-d6ay38tj8j",
		guides:  map[string]string{"republish": "docs/teams.md#push-and-publish-bounds"},
		run:     runRepublish,
	})
}

func runRepublish(args []string) error {
	if len(args) != 1 {
		return errors.New(named("usage: cloudfield republish <session-id>"))
	}
	return withControl(func(c *protocol.Client) error {
		var res protocol.RunRepublishResult
		if err := c.Call(protocol.MethodRunRepublish, protocol.RunIDParams{RunID: args[0]}, &res); err != nil {
			return runNotFound(args[0], err)
		}
		return printRepublished(os.Stdout, args[0], res.PublishRefusals)
	})
}

// printRepublished says what a republish of runID left unpublished, and
// fails when it left any.
func printRepublished(w io.Writer, runID string, refusals []protocol.PublishRefusal) error {
	if len(refusals) == 0 {
		_, err := fmt.Fprintf(w, "session %s: no branch is left to publish; its timeline says what became of each\n", runID)
		return err
	}
	for _, r := range refusals {
		if _, err := fmt.Fprintf(w, "session %s: %s is not published: %s\n", runID, printable(r.Branch), refusalWords(r)); err != nil {
			return err
		}
	}
	if err := printPublishErrors(w, runID, refusals, true); err != nil {
		return err
	}
	return fmt.Errorf("session %s: %d of its branches not published", runID, len(refusals))
}
