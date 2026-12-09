package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:  "member",
		short: "list, approve, color, set the git identity of, set your assistant's auto-approval and approval rules, change the role of, link, list or unlink the edge accounts of, merge, transfer server ownership to, or remove members",
		usage: "cloudfield member list\n" +
			"cloudfield member approve <member-id>\n" +
			"cloudfield member remove <member-id>\n" +
			"cloudfield member color <#rrggbb> [<member-id>]\n" +
			"cloudfield member git [--name <name>] [--email <email>] [<member-id>]\n" +
			"cloudfield member assistant [--auto-approve <on|off>]\n" +
			"cloudfield member assistant rules [--revoke <rule-id>]\n" +
			"cloudfield member role <member-id> <super_admin|admin|collaborator|viewer>\n" +
			"cloudfield member link --github <login> [--member <member-id>]\n" +
			"cloudfield member link --email <address> [--member <member-id>]\n" +
			"cloudfield member link --reviewer <login> <member-id>\n" +
			"cloudfield member identities <member-id>\n" +
			"cloudfield member unlink <member-id> <provider>:<subject>\n" +
			"cloudfield member merge start\n" +
			"cloudfield member merge <code> [--keep <member-id>] [--keep-admin] [--yes]\n" +
			"cloudfield member merge accept [<proposal-id>] [--keep-admin] [--yes]\n" +
			"cloudfield member merge cancel\n" +
			"cloudfield member merges\n" +
			"cloudfield member transfer <member-id>",
		example: "cloudfield member list\n" +
			"cloudfield member approve mem-rbekp4h6fx\n" +
			"cloudfield member role mem-rbekp4h6fx collaborator\n" +
			"cloudfield member git --name \"Alice Doe\" --email alice@example.com\n" +
			"cloudfield member assistant --auto-approve on\n" +
			"cloudfield member assistant rules\n" +
			"cloudfield member identities mem-rbekp4h6fx",
		run: runMember,
	})
}

func runMember(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: cloudfield member <list|approve|color|git|assistant|role|link|identities|unlink|merge|merges|transfer|remove>"))
	}
	switch args[0] {
	case "list":
		return memberList()
	case "approve":
		if len(args) < 2 {
			return errors.New(named("usage: cloudfield member approve <member-id>"))
		}
		return memberApprove(args[1])
	case "remove":
		if len(args) < 2 {
			return errors.New(named("usage: cloudfield member remove <member-id>"))
		}
		return memberRemove(args[1])
	case "color":
		return memberColor(args[1:])
	case "git":
		return memberGit(args[1:])
	case "assistant":
		return memberAssistant(args[1:])
	case "role":
		return memberRole(args[1:])
	case "link":
		return memberLink(args[1:])
	case "identities":
		if len(args) != 2 {
			return errors.New(named("usage: cloudfield member identities <member-id>"))
		}
		return memberIdentities(args[1])
	case "unlink":
		return memberUnlink(args[1:])
	case "merge":
		return memberMerge(args[1:])
	case "merges":
		return memberMerges()
	case "transfer":
		return memberTransfer(args[1:])
	default:
		return fmt.Errorf("unknown member command %q", args[0])
	}
}

func memberList() error {
	return withControl(func(c *protocol.Client) error {
		var ml protocol.MemberListResult
		if err := c.Call(protocol.MethodMemberList, struct{}{}, &ml); err != nil {
			return err
		}
		color := term.IsTerminal(int(os.Stdout.Fd()))
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tNAME\tROLE\tPENDING")
		for _, m := range ml.Members {
			pending := ""
			if m.Pending {
				pending = "pending"
			}
			name := m.DisplayName
			if color {
				name = attribution.Sprint(m.Color, name)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", m.ID, name, m.Role, pending)
		}
		return tw.Flush()
	})
}

func memberApprove(id string) error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.MemberApproveResult
		if err := c.Call(protocol.MethodMemberApprove, protocol.MemberApproveParams{MemberID: id}, &res); err != nil {
			return err
		}
		fmt.Printf("approved %s %s\n", res.Member.ID, res.Member.DisplayName)
		return nil
	})
}

func memberRemove(id string) error {
	return withControl(func(c *protocol.Client) error {
		if err := c.Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: id}, nil); err != nil {
			return err
		}
		fmt.Printf("removed %s\n", id)
		return nil
	})
}

// memberLink binds a GitHub account at the edge to your own member, or a
// super admin's to another member, once that account opens the join link:
// it then signs in as that member, and an admin's can claim this server
// with a claim code.
func memberLink(args []string) error {
	fs := newFlagSet("member link")
	github := fs.String("github", "", "the GitHub login to link")
	email := fs.String("email", "", "the verified primary email of the GitHub account to link")
	member := fs.String("member", "", "the member to link it to, for a super admin; default your own")
	reviewer := fs.String("reviewer", "", "the login in the edge's reviewer account file, bound to <member-id> (admins only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *reviewer != "" && *github == "" && *email == "" && fs.NArg() == 1 {
		member := fs.Arg(0)
		return withControl(func(c *protocol.Client) error {
			var res protocol.Identity
			if err := c.Call(protocol.MethodMemberReviewerLink, protocol.MemberReviewerLinkParams{MemberID: member, Login: *reviewer}, &res); err != nil {
				return err
			}
			fmt.Printf(named("bound %s:%s to member %s; unbind it with cloudfield member unlink %s %s:%s\n"),
				res.Provider, res.Subject, member, member, res.Provider, res.Subject)
			return nil
		})
	}
	if (*github == "") == (*email == "") || fs.NArg() != 0 || *reviewer != "" {
		return errors.New(named("usage: cloudfield member link --github <login> | --email <address> [--member <member-id>]\n" +
			"links a GitHub account to your own member, or as a super admin to another's; to join two members you already are, use cloudfield member merge start\n" +
			"usage: cloudfield member link --reviewer <login> <member-id>\nbinds the edge's reviewer account to a member who is no admin"))
	}
	params := protocol.MemberIdentityLinkParams{Login: *github, Email: *email, MemberID: *member}
	return withControl(func(c *protocol.Client) error {
		// An older server drops member_id and binds the account to the caller.
		if *member != "" {
			var info protocol.ServerInfoResult
			if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
				return err
			}
			if !slices.Contains(info.Features, protocol.FeatureLinkMember) {
				return fmt.Errorf("--member: server %s links an account only to your own member; update the server with %s", info.ServerVersion, serverUpdateCommand(info))
			}
		}
		var res protocol.MemberInvitationResult
		if err := c.Call(protocol.MethodMemberIdentityLink, params, &res); err != nil {
			return err
		}
		printInvitationLink(res)
		fmt.Printf("%s can link to member %s until %s: open the link on a device signed in with that account\n",
			inviteeOf(res.Invitation), res.Invitation.MemberID, res.Invitation.ExpiresAt)
		if *member != "" {
			fmt.Println("send the link to that member; signing in through it keeps their sessions")
		}
		return nil
	})
}

// memberIdentities lists a member's edge accounts and every device of the
// member with the account it signed in as.
func memberIdentities(id string) error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.MemberIdentityListResult
		if err := c.Call(protocol.MethodMemberIdentityList, protocol.MemberIdentityListParams{MemberID: id}, &res); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "IDENTITY\tLOGIN\tEMAIL\tLINKED")
		for _, i := range res.Identities {
			_, _ = fmt.Fprintf(tw, "%s:%s\t%s\t%s\t%s\n", i.Provider, i.Subject, i.Login, i.Email, i.CreatedAt)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Println()
		return printDevices(res.Devices)
	})
}

// memberUnlink removes one edge account from a member: its devices are
// revoked and their connections closed, and the connectors its sign-in
// authorized are deleted. The member, its role, its other accounts and
// its tailnet identity stay.
func memberUnlink(args []string) error {
	const usage = "usage: cloudfield member unlink <member-id> <provider>:<subject>\n" +
		"the identity as cloudfield member identities prints it; the member or an admin"
	if len(args) != 2 {
		return errors.New(named(usage))
	}
	provider, subject, ok := strings.Cut(args[1], ":")
	if !ok || provider == "" || subject == "" {
		return errors.New(named(usage))
	}
	return withControl(func(c *protocol.Client) error {
		var res protocol.MemberIdentityRemoveResult
		params := protocol.MemberIdentityRemoveParams{MemberID: args[0], Provider: provider, Subject: subject}
		if err := c.Call(protocol.MethodMemberIdentityRemove, params, &res); err != nil {
			return err
		}
		fmt.Printf("unlinked %s:%s from member %s; revoked %d device(s) that signed in with it\n", provider, subject, args[0], len(res.Revoked))
		for _, d := range res.Revoked {
			fmt.Printf("  %s %q %s\n", d.ID, d.Label, d.Fingerprint)
		}
		if res.SlackMessageError != "" {
			fmt.Println("slack last message failed: " + visible(res.SlackMessageError))
		}
		return nil
	})
}

// memberTransfer makes another admin the server's owner at its edge,
// through their GitHub identity. The server reports it to the edge; the
// edge records it only from that report.
func memberTransfer(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New(named("usage: cloudfield member transfer <member-id>\nadmins only; the new owner must already be an admin with a linked GitHub account"))
	}
	return withControl(func(c *protocol.Client) error {
		var res protocol.ServerOwnerTransferResult
		if err := c.Call(protocol.MethodServerOwnerTransfer, protocol.ServerOwnerTransferParams{MemberID: args[0]}, &res); err != nil {
			return err
		}
		who := res.Login
		if who == "" {
			who = res.Email
		}
		if who == "" {
			who = res.Subject
		}
		fmt.Printf("member %s now owns this server at its edge, as %s account %s\n", res.MemberID, res.Provider, who)
		return nil
	})
}
