package main

import (
	"errors"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "kill",
		short:   "end a session for good: it cannot be reopened, and its sandbox is removed",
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
		_, err := actOnRun(c, os.Stdout, protocol.MethodRunKill, args[0])
		return err
	})
}
