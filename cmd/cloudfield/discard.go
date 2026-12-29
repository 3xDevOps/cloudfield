package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const discardUsage = "usage: cloudfield discard <session-id> [--yes]"

func init() {
	register(command{
		name:    "discard",
		short:   "delete the checkout Cloudfield keeps for a session's unpublished work, and that work; it lists what is lost and asks first",
		usage:   "cloudfield discard <session-id> [--yes]",
		example: "cloudfield discard run-d6ay38tj8j",
		guides:  map[string]string{"discard": "docs/failure-handling.md#a-kept-checkout"},
		flags:   true,
		run:     runDiscard,
	})
}

func runDiscard(args []string) error {
	fs := newFlagSet("discard")
	yes := fs.Bool("yes", false, "discard without asking; needed when stdin is not a terminal")
	runID, err := parseLeadingArg(fs, args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, named(discardUsage))
	}
	if runID == "" {
		return errors.New(named(discardUsage))
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	return withControl(func(c *protocol.Client) error {
		return discardKept(c, runID, *yes, interactive, stdin, os.Stdout)
	})
}

// discardKept lists what runID's kept checkout holds that its branches
// lack, asks unless yes, then has the server delete it.
func discardKept(c *protocol.Client, runID string, yes, interactive bool, in io.Reader, out io.Writer) error {
	r, err := getRun(c, runID)
	if err != nil {
		return err
	}
	if len(r.PublishRefusals) == 0 {
		return fmt.Errorf("session %s has no kept checkout to discard", r.ID)
	}
	_, _ = fmt.Fprintf(out, "session %s's kept checkout holds work its branches lack:\n", r.ID)
	for _, p := range r.PublishRefusals {
		_, _ = fmt.Fprintf(out, "  %s: %s\n", printable(p.Branch), refusalWords(p))
		if p.Error != "" {
			_, _ = fmt.Fprintf(out, "    %s\n", strings.ReplaceAll(printableLines(p.Error), "\n", "\n    "))
		}
	}
	switch {
	case yes:
	case !interactive:
		return fmt.Errorf(named("--yes is required because cloudfield discard deletes that work: cloudfield discard %s --yes"), r.ID)
	default:
		_, _ = fmt.Fprint(out, "Discarding deletes the checkout and that work; the branches and the session's history stay. Discard? [y/N]: ")
		if !yesAnswer(bufio.NewReader(in)) {
			return fmt.Errorf(named("cloudfield discard: nothing of %s was discarded"), r.ID)
		}
	}
	if err = c.Call(protocol.MethodRunDiscard, protocol.RunIDParams{RunID: r.ID}, nil); err != nil {
		return runNotFound(r.ID, olderServer(err))
	}
	_, err = fmt.Fprintf(out, "discarded session %s's kept checkout; its timeline names what it held\n", r.ID)
	return err
}
