package main

import (
	"errors"
	"io"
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
		return resumeRun(c, os.Stdout, args[0])
	})
}

// resumeRun resumes or wakes runID and says when its agent did not restore
// its conversation, which no resume opens, and how to open one.
func resumeRun(c *protocol.Client, w io.Writer, runID string) error {
	r, err := actOnRun(c, w, protocol.MethodRunResume, runID)
	if err != nil {
		// The commands need the permission to steer, the same as resume.
		var perr *protocol.Error
		denied := errors.As(err, &perr) && perr.Code == protocol.CodeDenied
		if got, getErr := getRun(c, runID); getErr == nil {
			_ = printConversation(w, got, !denied)
		}
		return err
	}
	return printConversation(w, r, true)
}
