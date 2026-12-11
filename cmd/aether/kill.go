package main

import (
	"errors"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "kill",
		short:   "end a session and remove its sandbox; cloudfield resume reopens it only in a new one",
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
		return actOnRun(c, os.Stdout, protocol.MethodRunKill, args[0])
	})
}
