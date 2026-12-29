package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "allow-for-now",
		short:   "show or temporarily allow eligible tool requests in all sessions you launched and own",
		usage:   "cloudfield allow-for-now\ncloudfield allow-for-now on [--for 1h|8h|24h] [--yes]\ncloudfield allow-for-now off\ncloudfield allow-for-now deny [--yes]\ncloudfield allow-for-now permit [--yes]",
		example: "cloudfield allow-for-now on --for 1h\ncloudfield allow-for-now off",
		flags:   true,
		run:     runAllowForNow,
	})
}

func runAllowForNow(args []string) error {
	fs := newFlagSet("allow-for-now")
	var hours int
	fs.Func("for", "how long to allow tools (1h, 8h or 24h, default 8h)", func(duration string) error {
		hours = map[string]int{"1h": 1, "8h": 8, "24h": 24}[duration]
		if hours == 0 {
			return errors.New("--for must be 1h, 8h or 24h")
		}
		return nil
	})
	yes := fs.Bool("yes", false, "confirm on, deny or permit without a prompt")
	var action string
	if len(args) > 0 {
		var err error
		if action, err = parseLeadingArg(fs, args); err != nil {
			return err
		}
	}
	switch action {
	case "on":
		if hours == 0 {
			hours = 8
		}
	case "", "off", "deny", "permit":
		if hours != 0 {
			return errors.New("--for applies only to on")
		}
	default:
		return errors.New(named("usage: cloudfield allow-for-now [on [--for 1h|8h|24h] | off | deny | permit]"))
	}
	return withControl(func(c *protocol.Client) error {
		return allowForNow(c, action, hours, *yes, term.IsTerminal(int(os.Stdin.Fd())), stdin, os.Stdout)
	})
}

func allowForNow(c *protocol.Client, action string, hours int, yes, interactive bool, in io.Reader, out io.Writer) error {
	var current protocol.AllowForNowResult
	if err := c.Call(protocol.MethodMemberAllowForNow, struct{}{}, &current); err != nil {
		return olderServer(err)
	}
	var prompt string
	switch action {
	case "on":
		prompt = fmt.Sprintf("For %dh, eligible tools can run without asking in all open and new sessions you launched and own, including sessions set to Ask and attached children. %d sessions qualify now. %d pending requests will still wait. Turn on Allow for now?", hours, current.Sessions, current.Pending)
	case "deny":
		prompt = "End Allow for now for every member and block new timers on this server?"
	case "permit":
		prompt = "Let members use Allow for now on this server again? Previous timers stay off."
	}
	if prompt != "" && !yes {
		if !interactive {
			return fmt.Errorf("%s Use --yes to confirm without a terminal", prompt)
		}
		if _, err := fmt.Fprint(out, prompt, " [y/N] "); err != nil {
			return err
		}
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New("allow for now was unchanged")
		}
	}
	if action != "" {
		method := protocol.MethodMemberAllowForNow
		change := protocol.MemberAllowForNowParams{State: action, Was: current.Revision}
		if action == "on" {
			change.Hours, change.Confirm = &hours, true
		}
		var p any = change
		if action == "deny" || action == "permit" {
			method = protocol.MethodServerAllowForNow
			denied := action == "deny"
			p = protocol.ServerAllowForNowParams{Denied: &denied, Was: current.Revision, Confirm: true}
		}
		current = protocol.AllowForNowResult{}
		if err := c.Call(method, p, &current); err != nil {
			return olderServer(err)
		}
	}
	state := "off"
	if current.Denied {
		state = "disabled on this server"
	} else if current.Active && current.AllowForNow != nil {
		state = fmt.Sprintf(named("on for %dh until %s, set by %s via %s at %s. Stop early with cloudfield allow-for-now off"), current.Hours, current.ExpiresAt, current.SetBy, current.Client, current.SetAt)
	} else if action == "permit" {
		state = "off for you, permitted on this server"
	}
	_, err := fmt.Fprintf(out, "Allow for now is %s\nEligible sessions %d, pending requests still waiting %d\n", state, current.Sessions, current.Pending)
	return err
}
