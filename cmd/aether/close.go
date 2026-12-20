package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const closeUsage = "usage: cloudfield close <session-id> --outcome completed|merged|abandoned [--force]\n       cloudfield close --all-finished [--force]"

func init() {
	register(command{
		name:    "close",
		short:   "close a session as completed, merged or abandoned without merging or pushing upstream; Cloudfield saves work to its backup branch and removes the sandbox, including files git ignores",
		usage:   "cloudfield close <session-id> --outcome <completed|merged|abandoned> [--force] | --all-finished [--force]",
		example: "cloudfield close run-d6ay38tj8j --outcome merged",
		flags:   true,
		run:     runClose,
	})
}

func runClose(args []string) error {
	fs := newFlagSet("close")
	outcome := fs.String("outcome", "", "record completed, merged or abandoned; this does not merge branches or pull requests")
	force := fs.Bool("force", false, "close without asking even with close warnings, as answering yes does")
	allFinished := fs.Bool("all-finished", false, "mark every one of your sessions in Finished: review complete; those with a close warning are left out unless --force")
	runID, given, err := closeArgs(fs, args)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, named(closeUsage))
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	if *allFinished {
		if given || *outcome != "" && *outcome != "completed" {
			return errors.New(named(closeUsage))
		}
		return withControl(func(c *protocol.Client) error {
			return closeAllFinished(c, *force, interactive, os.Stdin, os.Stdout, os.Stderr)
		})
	}
	if runID == "" || (*outcome != "completed" && *outcome != "merged" && *outcome != "abandoned") {
		return errors.New(named(closeUsage))
	}
	return withControl(func(c *protocol.Client) error {
		return closeSession(c, runID, *outcome, *force, interactive, os.Stdin, os.Stdout, os.Stderr)
	})
}

func closeSession(c *protocol.Client, runID, outcome string, force, interactive bool, in io.Reader, out, errOut io.Writer) error {
	warnings, err := closeWarnings(c, runID, outcome)
	ask := false
	for _, w := range warnings {
		if outcome != "completed" || w.Subsession != "" || w.Kind != protocol.CloseWarningPullRequest && w.Kind != protocol.CloseWarningUnmergedWork {
			ask = true
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "Could not check what closing %s affects: %v\n", runID, err)
		// A server older than the CLI has no check; closing there worked
		// without one before.
		var perr *protocol.Error
		ask = !errors.As(err, &perr) || perr.Code != protocol.CodeMethodNotFound
	}
	if len(warnings) > 0 {
		_, _ = fmt.Fprintf(errOut, "Before closing %s:\n", runID)
		for _, w := range warnings {
			if w.Subsession != "" {
				_, _ = fmt.Fprintf(errOut, "  %s (subsession %s): %s\n", w.Kind, w.Subsession, w.Detail)
			} else {
				_, _ = fmt.Fprintf(errOut, "  %s: %s\n", w.Kind, w.Detail)
			}
			if w.URL != "" {
				_, _ = fmt.Fprintf(errOut, "    %s\n", w.URL)
			}
		}
	}
	if ask && interactive && !force {
		_, _ = fmt.Fprint(errOut, "Close anyway? [y/N]: ")
		if !yesAnswer(bufio.NewReader(in)) {
			return fmt.Errorf(named("cloudfield close: %s was not closed"), runID)
		}
	}
	var res protocol.RunResult
	if outcome == "completed" {
		err = c.Call(protocol.MethodRunReview, protocol.RunReviewParams{RunID: runID, Action: protocol.RunReviewComplete}, &res)
	} else {
		err = c.Call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: runID, Outcome: outcome}, &res)
	}
	if err != nil {
		return runNotFound(runID, err)
	}
	return printEnd(out, res.Run)
}

func closeWarnings(c *protocol.Client, runID, outcome string) ([]protocol.CloseWarning, error) {
	var check protocol.RunCloseCheckResult
	if err := c.Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{runID}, Outcome: outcome}, &check); err != nil {
		return nil, olderServer(err)
	}
	if len(check.Runs) != 1 {
		return nil, fmt.Errorf("run.close_check answered for %d sessions, want 1", len(check.Runs))
	}
	if check.Runs[0].Error != nil {
		return nil, runNotFound(runID, check.Runs[0].Error)
	}
	return check.Runs[0].Warnings, nil
}

// closeAllFinished marks the caller's sessions in Finished: review
// complete, as the dashboard's Mark all complete does: the server leaves
// out those with a close warning unless force acknowledges them, and
// checks each again as it closes.
func closeAllFinished(c *protocol.Client, force, interactive bool, in io.Reader, out, errOut io.Writer) error {
	var check protocol.RunReviewFinishedResult
	if err := c.Call(protocol.MethodRunReviewFinished, protocol.RunReviewFinishedParams{}, &check); err != nil {
		return olderServer(err)
	}
	var clean, warned []protocol.RunReviewFinished
	for _, row := range check.Runs {
		if row.Error != nil || len(row.Warnings) > 0 {
			warned = append(warned, row)
		} else {
			clean = append(clean, row)
		}
	}
	if check.Others > 0 {
		_, _ = fmt.Fprintf(errOut, "%d %s of other members %s not included.\n", check.Others, pick(check.Others, "session", "sessions"), pick(check.Others, "is", "are"))
	}
	closing := clean
	if force {
		closing = check.Runs
	}
	if len(closing) == 0 && len(warned) == 0 {
		_, _ = fmt.Fprintln(out, "No session of yours is in Finished: review.")
		return nil
	}
	n := len(closing)
	switch {
	case len(warned) == 0:
		_, _ = fmt.Fprintf(errOut, "Mark %d %s complete?\n", n, pick(n, "session", "sessions"))
	case force:
		_, _ = fmt.Fprintf(errOut, "Mark %d %s complete? %d with a close warning %s included:\n", n, pick(n, "session", "sessions"), len(warned), pick(len(warned), "is", "are"))
	default:
		_, _ = fmt.Fprintf(errOut, "Mark %d %s complete? %d with a close warning %s left out:\n", n, pick(n, "session", "sessions"), len(warned), pick(len(warned), "is", "are"))
	}
	for _, row := range warned {
		if row.Error != nil {
			_, _ = fmt.Fprintf(errOut, "  %s  error: %s\n", finishedLabel(row), row.Error.Message)
		}
		for _, w := range row.Warnings {
			_, _ = fmt.Fprintf(errOut, "  %s  %s: %s\n", finishedLabel(row), w.Kind, w.Detail)
		}
	}
	if n == 0 {
		return errors.New(named("cloudfield close: nothing was closed; --force includes the sessions with a close warning"))
	}
	if interactive && !force {
		_, _ = fmt.Fprintf(errOut, "Close %d? [y/N]: ", n)
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New(named("cloudfield close: nothing was closed"))
		}
	}
	var failed []protocol.RunReviewFinished
	ending, closed := 0, 0
	for start := 0; start < n; start += protocol.MaxReviewFinishedRuns {
		batch := closing[start:min(start+protocol.MaxReviewFinishedRuns, n)]
		p := protocol.RunReviewFinishedParams{}
		for _, row := range batch {
			p.Close = append(p.Close, row.Shown(force))
		}
		var res protocol.RunReviewFinishedResult
		if err := c.Call(protocol.MethodRunReviewFinished, p, &res); err != nil {
			_, _ = fmt.Fprintf(out, "Marked %d complete before closing stopped. Whether these closed is not known:\n", closed)
			for i, row := range closing[start:] {
				if i == len(batch) {
					_, _ = fmt.Fprintln(out, "Not tried:")
				}
				_, _ = fmt.Fprintf(out, "  %s\n", finishedLabel(row))
			}
			return fmt.Errorf("cloudfield close: closing stopped: %w", err)
		}
		for _, row := range res.Runs {
			switch {
			case !row.Closed:
				failed = append(failed, row)
				continue
			case row.Ending:
				ending++
			}
			closed++
		}
	}
	said := fmt.Sprintf("Marked %d complete.", closed)
	if ending > 0 {
		said += fmt.Sprintf(" %d %s still closing.", ending, pick(ending, "is", "are"))
	}
	if len(failed) == 0 {
		_, _ = fmt.Fprintln(out, said)
		if left := len(check.Runs) - n; left > 0 {
			return fmt.Errorf(named("cloudfield close: %d %s with a close warning %s left out; --force includes them"), left, pick(left, "session", "sessions"), pick(left, "was", "were"))
		}
		return nil
	}
	_, _ = fmt.Fprintf(out, "%s %d %s not closed:\n", said, len(failed), pick(len(failed), "was", "were"))
	for _, row := range failed {
		message := "not closed"
		if row.Error != nil {
			message = row.Error.Message
		}
		_, _ = fmt.Fprintf(out, "  %s  %s\n", finishedLabel(row), message)
	}
	return fmt.Errorf(named("cloudfield close: %d %s not closed"), len(failed), pick(len(failed), "session was", "sessions were"))
}

// closeArgs is parseLeadingArg that also takes no session id, which
// --all-finished closes without; given is whether one was passed, empty
// or not.
func closeArgs(fs *flag.FlagSet, args []string) (string, bool, error) {
	if len(args) > 0 && (args[0] == "-" || !strings.HasPrefix(args[0], "-")) {
		id, err := parseLeadingArg(fs, args)
		return id, true, err
	}
	if err := fs.Parse(args); err != nil {
		return "", false, err
	}
	if fs.NArg() > 1 {
		return "", false, errors.New("expected at most one positional argument")
	}
	return fs.Arg(0), fs.NArg() == 1, nil
}

func finishedLabel(row protocol.RunReviewFinished) string {
	if row.Title == "" {
		return row.RunID
	}
	return row.RunID + " (" + row.Title + ")"
}

func pick(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
