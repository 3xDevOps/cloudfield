package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:  "account",
		short: "list your agent account and show its vendor usage",
		usage: "cloudfield account list\n" +
			"cloudfield account usage [--json]",
		example: "cloudfield account list\n" +
			"cloudfield account usage --json",
		run: runAccount,
	})
}

func runAccount(args []string) error {
	if len(args) == 0 {
		return errors.New(named("usage: cloudfield account <list|usage>"))
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return errors.New(named("usage: cloudfield account list"))
		}
		return accountList()
	case "usage":
		jsonOut := len(args) == 2 && args[1] == "--json"
		if len(args) != 1 && !jsonOut {
			return errors.New(named("usage: cloudfield account usage [--json]"))
		}
		return accountUsage(jsonOut)
	default:
		return fmt.Errorf("unknown account command %q", args[0])
	}
}

func accountList() error {
	return withControl(func(c *protocol.Client) error {
		var result protocol.AccountListResult
		if err := c.Call(protocol.MethodAccountList, struct{}{}, &result); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "YOUR ACCOUNT\tMEMBER ID")
		for _, member := range result.Accounts {
			_, _ = fmt.Fprintf(tw, "%s\t%s\n", member.DisplayName, member.ID)
		}
		return tw.Flush()
	})
}

func accountUsage(jsonOut bool) error {
	return withControl(func(c *protocol.Client) error {
		var result protocol.AccountUsageResult
		if err := c.Call(protocol.MethodAccountUsage, protocol.AccountUsageParams{}, &result); err != nil {
			return err
		}
		if jsonOut {
			return json.NewEncoder(os.Stdout).Encode(result)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PROVIDER\tSTATUS\tDETAIL")
		for _, p := range result.Providers {
			used := make([]string, 0, len(p.Windows))
			for _, w := range p.Windows {
				used = append(used, fmt.Sprintf("%s: %.0f%% used", w.Label, w.UsedPercent))
			}
			detail := strings.Join(used, ", ")
			if p.Error != "" {
				detail = strings.TrimPrefix(detail+"; "+p.Error, "; ")
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Provider, p.Status, detail)
		}
		return tw.Flush()
	})
}
