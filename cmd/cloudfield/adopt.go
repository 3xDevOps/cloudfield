package main

import (
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "adopt",
		short:   "bring a session handed to you under your grants",
		usage:   "cloudfield adopt <session-id>",
		example: "cloudfield adopt run-d6ay38tj8j",
		guides:  map[string]string{"adopt": "docs/teams.md#hand-off-and-finish-sessions"},
		run:     runAdopt,
	})
}

func runAdopt(args []string) error {
	if len(args) != 1 {
		return errors.New(named("usage: cloudfield adopt <session-id>"))
	}
	return withControl(func(c *protocol.Client) error {
		if err := c.Call(protocol.MethodRunAdopt, protocol.RunIDParams{RunID: args[0]}, nil); err != nil {
			return runNotFound(args[0], err)
		}
		fmt.Printf("session %s adopted: your grants now reach it\n", args[0])
		return nil
	})
}
