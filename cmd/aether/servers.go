package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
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
	servers, err := client.Servers(context.Background())
	if err != nil {
		return err
	}
	if len(servers) == 0 {
		c := attribution.ColorsFor(os.Stdout)
		fmt.Printf("no servers yet on %s; claim yours with %s, or join one with %s\n",
			client.Host(), c.Cmd(named("cloudfield link --claim <code>")), c.Cmd(named("cloudfield link '<invite link>'")))
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tROLE\tONLINE\tKIND\tACCESS")
	for _, s := range servers {
		online := "no"
		if s.Online {
			online = "yes"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s: %s\n", s.ID, s.Name, s.Role, online, s.Kind, s.AccessPolicy, policyMeaning(s.AccessPolicy))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	c := attribution.ColorsFor(os.Stdout)
	fmt.Printf("Link one with the id its admin gave you: %s\n", c.Cmd(named("cloudfield link <id>")))
	fmt.Printf("or with an id from this list, checked first: %s\n", c.Cmd(named("cloudfield link --from-edge <id>")))
	return nil
}

// policyMeaning says in a few words what an access policy means for a
// device that connects for the first time.
func policyMeaning(p edgeproto.AccessPolicy) string {
	if p == edgeproto.PolicyAccount {
		return "signing in is enough"
	}
	return "a new device waits for approval"
}
