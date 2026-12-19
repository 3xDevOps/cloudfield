package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const sizeSetUsage = `usage: cloudfield size set <session-id> <name> --reason "<why>"`

func init() {
	register(command{
		name:    "size",
		short:   "restart a session's sandbox at another size",
		usage:   sizeSetUsage,
		example: `cloudfield size set run-d6ay38tj8j mem-32 --reason "the build is killed at 16 GiB"`,
		// Off on a server by default (session-sizes).
		unlisted: true,
		run:      runSize,
	})
}

func runSize(args []string) error {
	if len(args) == 0 || args[0] != "set" {
		return errors.New(named(sizeSetUsage))
	}
	fs := newFlagSet("size set")
	reason := fs.String("reason", "", "why the session needs the size, in a sentence")
	// The session and the size may come before the flag or after it.
	var names []string
	for rest := args[1:]; ; {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		names, rest = append(names, fs.Arg(0)), fs.Args()[1:]
	}
	if len(names) != 2 || *reason == "" {
		return errors.New(named(sizeSetUsage))
	}
	return withControl(func(c *protocol.Client) error {
		return setSize(c, os.Stdout, names[0], names[1], *reason)
	})
}

// setSize asks for runID's sandbox to restart at size and prints the
// server's answer: the outcome, why, and what the restart stops.
func setSize(c *protocol.Client, w io.Writer, runID, size, reason string) error {
	var res protocol.RunSizeSetResult
	if err := c.Call(protocol.MethodRunSizeRequest, protocol.RunSizeRequestParams{RunID: runID, Size: size, Reason: reason}, &res); err != nil {
		return runNotFound(runID, err)
	}
	line := res.Outcome
	if res.Detail != "" {
		line += ": " + res.Detail
	}
	if res.Until != "" {
		line += " (ask again at " + res.Until + ")"
	}
	if _, err := fmt.Fprintf(w, "session %s %s\n", runID, line); err != nil {
		return err
	}
	if len(res.Stops) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "The restart stops:"); err != nil {
		return err
	}
	for _, stop := range res.Stops {
		if _, err := fmt.Fprintf(w, "- %s\n", stop); err != nil {
			return err
		}
	}
	return nil
}
