package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"golang.org/x/term"
)

const envUsage = "usage: cloudfield env save|reset [--yes]|draft [--overwrite]"

func init() {
	register(command{
		name:  "env",
		short: "save, reset or draft a recipe of your Environment",
		usage: "cloudfield env save\n" +
			"cloudfield env reset [--yes]\n" +
			"cloudfield env draft [--overwrite]",
		example: "cloudfield env save\n" +
			"cloudfield env reset --yes\n" +
			"cloudfield env draft",
		run: runEnv,
	})
}

func runEnv(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "save":
		return envSave()
	case len(args) == 1 && args[0] == "reset":
		return envReset(false, term.IsTerminal(int(os.Stdin.Fd())), stdin, os.Stdout)
	case len(args) == 2 && args[0] == "reset" && args[1] == "--yes":
		return envReset(true, false, nil, os.Stdout)
	case slices.Equal(args, []string{"draft"}), slices.Equal(args, []string{"draft", "--overwrite"}):
		return withControl(func(c *protocol.Client) error {
			return envDraft(c, len(args) == 2, os.Stdout, os.Stderr)
		})
	}
	return errors.New(named(envUsage))
}

func envSave() error {
	return withControl(func(c *protocol.Client) error {
		var result protocol.EnvSaveResult
		if err := c.Call(protocol.MethodEnvSave, struct{}{}, &result); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(os.Stdout, "saved %s\nnew sessions and terminals start from this environment\n", result.Image); err != nil {
			return err
		}
		return nil
	})
}

func envReset(yes, interactive bool, in io.Reader, out io.Writer) error {
	if !yes {
		if !interactive {
			return errors.New(named("--yes is required because cloudfield env reset destroys your Environment's sandbox, unsaved changes and saved image: cloudfield env reset --yes"))
		}
		_, _ = fmt.Fprint(out, "This destroys your Environment's sandbox, unsaved changes and saved image. Your home stays. Reset? [y/N]: ")
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New(named("cloudfield env reset: nothing was reset"))
		}
	}
	return withControl(func(c *protocol.Client) error {
		if err := c.Call(protocol.MethodEnvReset, struct{}{}, nil); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "environment reset to the standard image")
		return err
	})
}

// envDraft prints the draft on out, so it can be redirected, and what to do
// next on status.
func envDraft(c *protocol.Client, overwrite bool, out, status io.Writer) error {
	var result protocol.EnvDraftResult
	if err := c.Call(protocol.MethodEnvDraft, protocol.EnvDraftParams{Overwrite: overwrite}, &result); err != nil {
		return err
	}
	if _, err := io.WriteString(out, result.Draft); err != nil {
		return err
	}
	next := "~/" + protocol.EnvRecipePath + " already exists and was not changed; compare it with this draft, or replace it with " + cli.SelfCommand() + " env draft --overwrite"
	if result.Written {
		next = "wrote ~/" + protocol.EnvRecipePath + "; read and edit it, run it with bash ~/" + protocol.EnvRecipePath + " in " + cli.SelfCommand() + " terminal, then " + cli.SelfCommand() + " env save"
	}
	_, err := fmt.Fprintln(status, next)
	return err
}
