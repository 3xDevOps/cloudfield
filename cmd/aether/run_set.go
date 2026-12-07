package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const runSetUsage = "usage: cloudfield session set <session-id> [--model <model>] [--effort <level>] [--permission-prompts allow|ask|follow]\n   (give at least one)"

func runSet(args []string) error {
	runID := args[0]
	fs := newFlagSet("session set")
	model := fs.String("model", "", "model to change to, one the session's agent offers")
	effort := fs.String("effort", "", "effort or thinking level to change to, one the session's agent offers")
	prompts := fs.String("permission-prompts", "", "allow: Cloudfield answers the agent's own permission requests in this session and every subsession under it without you, replacing a subsession's own choice; ask: they wait for a person; follow: drop the session's own choice so it follows its parent session or your setting")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	promptsGiven := false
	fs.Visit(func(f *flag.Flag) { promptsGiven = promptsGiven || f.Name == "permission-prompts" })
	if (*model == "" && *effort == "" && !promptsGiven) || fs.NArg() != 0 {
		return errors.New(named(runSetUsage))
	}
	state, ok := promptStates[*prompts]
	if promptsGiven && !ok {
		return errors.New("--permission-prompts must be allow, ask or follow\n" + named(runSetUsage))
	}
	return withControl(func(c *protocol.Client) error {
		if state != "" {
			if err := needAutoAllow(c, "--permission-prompts"); err != nil {
				return err
			}
		}
		if *model != "" || *effort != "" {
			if err := setSessionOptions(c, os.Stdout, runID, *model, *effort); err != nil {
				return err
			}
		}
		if state == "" {
			return nil
		}
		return setPermissionPrompts(c, os.Stdout, runID, state)
	})
}

func setSessionOptions(c *protocol.Client, w io.Writer, runID, model, effort string) error {
	var res protocol.RunOptionSetResult
	if err := c.Call(protocol.MethodRunOptionSet, protocol.RunOptionSetParams{RunID: runID, Model: model, Effort: effort}, &res); err != nil {
		// A change that set the model alone fails naming the model the agent reports.
		var perr *protocol.Error
		if errors.As(err, &perr) {
			perr.Message = printable(perr.Message)
		}
		return runNotFound(runID, err)
	}
	// What the agent reports: it can take a value under another name.
	var set []string
	if model != "" {
		set = append(set, "model "+printable(res.Model))
	}
	if effort != "" {
		set = append(set, "effort "+printable(res.Effort))
	}
	_, err := fmt.Fprintf(w, "session %s set to %s\n", runID, strings.Join(set, ", "))
	return err
}
