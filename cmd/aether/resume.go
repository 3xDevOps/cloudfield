package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "resume",
		short:   "resume a paused session, or start a Standard session's agent that is not running",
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

// resumeRun resumes or wakes runID, which starts a Standard session's
// agent where its terminal ran a shell, and says what it did. With the
// server's refusal, or when no conversation is open after it, it says why
// and how to open one.
func resumeRun(c *protocol.Client, w io.Writer, runID string) error {
	before, err := getRun(c, runID)
	if err != nil {
		return err
	}
	r, err := actOnRun(c, w, protocol.MethodRunResume, runID)
	if err != nil {
		if got, getErr := getRun(c, runID); getErr == nil {
			_ = printConversation(w, got)
		}
		return err
	}
	if standardRun(before) && before.ConversationError != "" && r.ConversationError == "" {
		if _, err := fmt.Fprintln(w, "its agent runs again on the conversation the session records"); err != nil {
			return err
		}
	}
	return printConversation(w, r)
}
