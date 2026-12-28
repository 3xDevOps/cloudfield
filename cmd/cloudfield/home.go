package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const homeLocksGuide = "docs/environment-home.md#who-holds-a-lock-on-a-home-file"

func init() {
	register(command{
		name:    "home",
		short:   "inspect files in your home",
		usage:   "cloudfield home locks <path>",
		example: "cloudfield home locks .claude/history.db",
		guides:  map[string]string{"home": homeLocksGuide, "home locks": homeLocksGuide},
		run:     runHome,
	})
}

func runHome(args []string) error {
	if len(args) != 2 || args[0] != "locks" {
		return errors.New(named("usage: cloudfield home locks <path>"))
	}
	return withControl(func(c *protocol.Client) error {
		return homeLocks(c, args[1], os.Stdout)
	})
}

// homeLocks prints the locks on path, relative to the caller's home, and
// who holds each.
func homeLocks(c *protocol.Client, path string, w io.Writer) error {
	var result protocol.HomeLocksResult
	if err := c.Call(protocol.MethodHomeLocks, protocol.HomePathParams{Path: path}, &result); err != nil {
		return err
	}
	if len(result.Locks) == 0 && len(result.Unknown) == 0 {
		_, err := fmt.Fprintf(w, "no lock on %s\n", path)
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KIND\tMODE\tRANGE\tHOLDER\tSESSION\tSTATE")
	for _, l := range result.Locks {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", l.Kind, l.Mode, lockRange(l.HomeLockRange), lockHolder(l), l.RunID, l.State)
	}
	for _, l := range result.Unknown {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\tunknown holder\n", l.Kind, l.Mode, lockRange(l))
	}
	return tw.Flush()
}

func lockRange(l protocol.HomeLockRange) string {
	switch {
	case l.End == -1 && l.Start == 0:
		return "whole file"
	case l.End == -1:
		return fmt.Sprintf("bytes %d-end", l.Start)
	}
	return fmt.Sprintf("bytes %d-%d", l.Start, l.End)
}

func lockHolder(l protocol.HomeLock) string {
	switch {
	case l.Holder == "terminal":
		return "your Environment terminal"
	case l.MemberName != "":
		return l.MemberName + "'s session"
	case l.Title != "":
		return fmt.Sprintf("your session %q", l.Title)
	}
	return "your session"
}
