package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/3xDevOps/cloudfield/internal/attribution"
)

func init() {
	register(command{
		name:    "servers",
		short:   "list the servers your edge account can link",
		usage:   "cloudfield servers [--edge <url>]",
		example: "cloudfield servers",
		flags:   true,
		run:     runServers,
	})
}

// identityStaleHint answers an edge list that says signing in again would
// list more servers.
const identityStaleHint = "an invitation names the GitHub login or email you had at your last sign-in, over 24 hours ago; sign in again to list its server: cloudfield login"

func runServers(args []string) error {
	fs := newFlagSet("servers")
	edgeURL := fs.String("edge", "", edgeFlagUsage)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(named("usage: cloudfield servers [--edge <url>]"))
	}
	client, err := edgeClient(*edgeURL)
	if err != nil {
		return err
	}
	list, err := client.Servers(context.Background())
	if err != nil {
		return err
	}
	servers := list.Servers
	if list.IdentityStale {
		defer fmt.Println(named(identityStaleHint))
	}
	if len(servers) == 0 {
		c := attribution.ColorsFor(os.Stdout)
		fmt.Printf("no servers yet on %s; claim yours with %s, or join one with %s\n",
			client.Host(), c.Cmd(named("cloudfield link --claim <code>")), c.Cmd(named("cloudfield link '<invite link>'")))
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tROLE\tONLINE\tKIND\tACCESS\tINVITED")
	for _, s := range servers {
		online, invited := "no", ""
		if s.Online {
			online = "yes"
		}
		// Blank, not "no": an edge before the field marks no server.
		if s.Invited {
			invited = "yes"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, s.Name, s.Role, online, s.Kind, s.AccessPolicy, invited)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	c := attribution.ColorsFor(os.Stdout)
	fmt.Printf("Link one with the id its admin gave you: %s\n", c.Cmd(named("cloudfield link <id>")))
	fmt.Printf("or with an id from this list, checked first: %s\n", c.Cmd(named("cloudfield link --from-edge <id>")))
	for _, s := range servers {
		if s.Invited {
			fmt.Printf("You are invited to %s; linking it joins: %s\n", s.Name, c.Cmd(named("cloudfield link --from-edge "+s.ID)))
		}
	}
	return nil
}
