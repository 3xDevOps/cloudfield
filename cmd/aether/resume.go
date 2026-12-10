package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "resume",
		short:   "resume a paused or sleeping session, or start a Standard session's agent that is not running",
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

// resumeRun resumes runID and says what that did: woke it, un-paused it,
// or started a Standard session's agent on the conversation it records.
// When no conversation is open after it, or the server refused, it says
// why and how to open one.
func resumeRun(c *protocol.Client, w io.Writer, runID string) error {
	before, err := getRun(c, runID)
	if err != nil {
		return err
	}
	r, err := actOnRun(c, w, protocol.MethodRunResume, runID)
	if err != nil {
		if got, getErr := getRun(c, runID); getErr == nil {
			_ = printConversation(w, got, !denied(err))
		}
		return err
	}
	var did []string
	if before.AsleepSince != nil && r.AsleepSince == nil {
		did = append(did, "woke the session")
	}
	if before.Paused && !r.Paused {
		did = append(did, "un-paused the session")
	}
	if standardRun(r) && before.ConversationError != "" && r.ConversationError == "" {
		did = append(did, "started its agent on the conversation it records")
	}
	if len(did) > 0 {
		if _, err := fmt.Fprintln(w, strings.Join(did, ", then ")); err != nil {
			return err
		}
	}
	return printConversation(w, r, true)
}
