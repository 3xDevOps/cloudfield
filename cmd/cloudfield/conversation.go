package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const runConversationUsage = "usage: cloudfield session conversation <session-id> retry|new"

// runConversation opens the conversation of a session that has none open:
// retry asks an Enhanced agent to restore it again, or starts a Standard
// session's agent on the conversation it records; new starts another in its
// place.
func runConversation(args []string) error {
	if len(args) != 2 || args[1] != protocol.RunConversationRetry && args[1] != protocol.RunConversationNew {
		return errors.New(named(runConversationUsage))
	}
	return withControl(func(c *protocol.Client) error {
		return openConversation(c, os.Stdout, args[0], args[1])
	})
}

// openConversation says what action did. After a refusal it says why the
// session has no conversation open and how to open one.
func openConversation(c *protocol.Client, w io.Writer, runID, action string) error {
	var res protocol.RunConversationResult
	err := c.Call(protocol.MethodRunConversation, protocol.RunConversationParams{RunID: runID, Action: action}, &res)
	r, getErr := getRun(c, runID)
	if err != nil {
		if getErr == nil {
			_ = printConversation(w, r, !denied(err))
		}
		return runNotFound(runID, err)
	}
	if getErr != nil {
		return fmt.Errorf("%s session %s succeeded; reading its status failed: %w", protocol.MethodRunConversation, runID, getErr)
	}
	done := "session %s restored its conversation\n"
	anew := action == protocol.RunConversationNew || res.Opened == protocol.RunConversationNew
	switch {
	case standardRun(r) && anew:
		done = "session %s started its agent on a new conversation\n"
	case standardRun(r):
		done = "session %s started its agent on the conversation it records\n"
	case anew:
		done = "session %s started a new conversation\n"
	}
	_, err = fmt.Fprintf(w, done, runID)
	return err
}

func standardRun(r protocol.Run) bool {
	return r.Mode == string(domain.LaunchTUI)
}

// conversationCommands are the ways to open a conversation in r, which has
// none open: an Enhanced agent's restore or a new conversation, or a
// Standard session's agent started on the recorded conversation, where
// Cloudfield can bring it back, or on a new one. The server refuses each of
// them while r is paused, so then it is resume alone.
func conversationCommands(r protocol.Run) []string {
	if r.Paused {
		what := "un-pauses the session, then lists the commands that apply"
		if standardRun(r) && r.ConversationResumable {
			what = "un-pauses the session and starts the agent on the conversation the session records"
		}
		return []string{fmt.Sprintf(named("cloudfield resume %s    # %s"), r.ID, what)}
	}
	if !standardRun(r) {
		return []string{
			fmt.Sprintf(named("cloudfield session conversation %s retry    # asks the agent to restore it again"), r.ID),
			fmt.Sprintf(named("cloudfield session conversation %s new    # starts another in its place; the earlier one cannot be continued"), r.ID),
		}
	}
	var lines []string
	if r.ConversationResumable {
		lines = append(lines, fmt.Sprintf(named("cloudfield resume %s    # starts the agent on the conversation the session records"), r.ID))
	}
	return append(lines,
		fmt.Sprintf(named("cloudfield session conversation %s new    # starts the agent on a new conversation"), r.ID),
		fmt.Sprintf(named("cloudfield attach %s    # opens its terminal: the agent's last output, then a shell"), r.ID))
}

// denied reports a refusal for want of a permission. The commands that open
// a conversation need the one to steer, so they are not printed after it.
func denied(err error) bool {
	var perr *protocol.Error
	return errors.As(err, &perr) && perr.Code == protocol.CodeDenied
}

// printConversation says why r has no conversation open and, with commands,
// how to open one; it prints nothing while r has its conversation open.
func printConversation(w io.Writer, r protocol.Run, commands bool) error {
	if r.ConversationError == "" {
		return nil
	}
	state := "conversation not restored"
	if standardRun(r) {
		state = "agent not running"
	}
	if _, err := fmt.Fprintf(w, "%s: %s\n", state, printable(r.ConversationError)); err != nil {
		return err
	}
	if !commands {
		return nil
	}
	for _, line := range conversationCommands(r) {
		if _, err := fmt.Fprintln(w, "  "+line); err != nil {
			return err
		}
	}
	return nil
}
