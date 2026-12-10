package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const runConversationUsage = "usage: cloudfield session conversation <session-id> retry|new"

// runConversation opens the conversation of a session whose agent did not
// restore it: retry asks the agent to restore it again, new starts another
// in its place.
func runConversation(args []string) error {
	if len(args) != 2 || args[1] != protocol.RunConversationRetry && args[1] != protocol.RunConversationNew {
		return errors.New(named(runConversationUsage))
	}
	return withControl(func(c *protocol.Client) error {
		return openConversation(c, os.Stdout, args[0], args[1])
	})
}

func openConversation(c *protocol.Client, w io.Writer, runID, action string) error {
	var res protocol.RunConversationResult
	if err := c.Call(protocol.MethodRunConversation, protocol.RunConversationParams{RunID: runID, Action: action}, &res); err != nil {
		return runNotFound(runID, err)
	}
	done := "session %s restored its conversation\n"
	if action == protocol.RunConversationNew || res.Opened == protocol.RunConversationNew {
		done = "session %s started a new conversation\n"
	}
	_, err := fmt.Fprintf(w, done, runID)
	return err
}

// conversationCommands are the two ways to open the conversation of run,
// whose agent did not restore it.
func conversationCommands(run string) []string {
	return []string{
		fmt.Sprintf(named("cloudfield session conversation %s retry    # asks the agent to restore it again"), run),
		fmt.Sprintf(named("cloudfield session conversation %s new    # starts another in its place; the earlier one cannot be continued"), run),
	}
}

// printConversation says why r's agent did not restore its conversation and,
// with commands, how to open one; it prints nothing while r has its
// conversation open.
func printConversation(w io.Writer, r protocol.Run, commands bool) error {
	if r.ConversationError == "" {
		return nil
	}
	if _, err := fmt.Fprintf(w, "conversation not restored: %s\n", printable(r.ConversationError)); err != nil {
		return err
	}
	if !commands {
		return nil
	}
	for _, line := range conversationCommands(r.ID) {
		if _, err := fmt.Fprintln(w, "  "+line); err != nil {
			return err
		}
	}
	return nil
}
