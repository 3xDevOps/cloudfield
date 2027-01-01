package main

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:  "trigger",
		short: "list, set, or delete the tools whose web requests launch task templates",
		usage: "cloudfield trigger list [--workspace <name>]\n" +
			"cloudfield trigger set <template> <tool> [--limit <n>] [--secret | --new-key] [--workspace <name>]\n" +
			"cloudfield trigger delete <trigger-id> [--workspace <name>]",
		example: "cloudfield trigger set fix-errors datadog\n" +
			"cloudfield trigger set fix-errors sentry\n" +
			"cloudfield trigger set fix-errors sentry --secret\n" +
			"cloudfield trigger list",
		run: runTrigger,
	})
}

func runTrigger(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "set":
			return triggerSet(args[1:])
		case "delete":
			return triggerDelete(args[1:])
		case "list":
			args = args[1:]
		}
	}
	fs := newFlagSet("trigger list")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return withControl(func(c *protocol.Client) error {
		wsID, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		var res protocol.TriggerListResult
		if err := c.Call(protocol.MethodTriggerList, protocol.TriggerListParams{WorkspaceID: wsID}, &res); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tTEMPLATE\tTOOL\tLIMIT\tOWNER\tLAST REQUEST\tADDRESS")
		for _, g := range res.Triggers {
			last := orDash(g.LastRequestAt)
			if g.NeedsSecret {
				last = "needs its secret"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d an hour\t%s\t%s\t%s\n", g.ID, g.Template, g.Provider, g.HourlyLimit, g.MemberID, last, orDash(g.URL))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if res.Unavailable != "" {
			fmt.Println("\n" + res.Unavailable)
		}
		return nil
	})
}

func triggerSet(args []string) error {
	fs := newFlagSet("trigger set")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	limit := fs.Int("limit", 0, "most sessions it starts in an hour, 1 to 60 (default: 5, or what it has)")
	secret := fs.Bool("secret", false, "save the signing secret sentry or pagerduty shows you; it is read from stdin")
	newKey := fs.Bool("new-key", false, "replace the key datadog, grafana or another tool sends")
	takeOver := fs.Bool("take-over", false, "as a workspace admin, make another member's trigger yours; the key or secret they saved stops")
	rest, err := parseTwoArgs(fs, args)
	if err != nil {
		return errors.New(named("usage: cloudfield trigger set <template> <tool> [--limit <n>] [--secret | --new-key] [--take-over] [--workspace <name>]\ntool is sentry, datadog, pagerduty, grafana or other"))
	}
	return withControl(func(c *protocol.Client) error {
		wsID, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		p := protocol.TriggerSaveParams{WorkspaceID: wsID, Template: rest[0], Provider: rest[1], HourlyLimit: *limit, NewKey: *newKey, TakeOver: *takeOver}
		if *secret {
			if p.Secret, err = readSecretValue("the signing secret", stdin); err != nil {
				return err
			}
		}
		var res protocol.TriggerSaveResult
		if err := c.Call(protocol.MethodTriggerSave, p, &res); err != nil {
			return err
		}
		g := res.Trigger
		fmt.Printf("template %s launches as you on %s requests, at most %d sessions an hour\naddress %s\n", g.Template, g.Provider, g.HourlyLimit, orDash(g.URL))
		if res.Key != "" {
			fmt.Printf("header  Authorization: Bearer %s\nSave the key now; it is not shown again.\n", res.Key)
		}
		if g.NeedsSecret {
			fmt.Printf(named("It refuses requests until you save the signing secret %s shows you: cloudfield trigger set %s %s --secret\n"), g.Provider, g.Template, g.Provider)
		}
		return nil
	})
}

func triggerDelete(args []string) error {
	fs := newFlagSet("trigger delete")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	id, err := parseLeadingArg(fs, args)
	if err != nil || id == "" {
		return errors.New(named("usage: cloudfield trigger delete <trigger-id> [--workspace <name>]"))
	}
	return withControl(func(c *protocol.Client) error {
		wsID, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		if err := c.Call(protocol.MethodTriggerDelete, protocol.TriggerDeleteParams{WorkspaceID: wsID, ID: id}, nil); err != nil {
			return err
		}
		fmt.Printf("trigger %s is deleted; its address answers 404\n", id)
		return nil
	})
}
