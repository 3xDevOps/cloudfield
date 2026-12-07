package main

import (
	"errors"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "resume",
		short:   "resume a paused session",
		usage:   "cloudfield resume <session-id>",
		example: "cloudfield resume run-d6ay38tj8j",
		run:     runResume,
	})
}

func runResume(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: cloudfield resume <session-id>"))
	}
	return withControl(func(c *protocol.Client) error {
		return actOnRun(c, os.Stdout, protocol.MethodRunResume, args[0])
	})
}
