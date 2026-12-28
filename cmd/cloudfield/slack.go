package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

func init() {
	register(command{
		name:  "slack",
		short: "link your Slack account to the server's Slack bot, or unlink it",
		usage: "cloudfield slack\n" +
			"cloudfield slack link\n" +
			"cloudfield slack unlink",
		example: "cloudfield slack link",
		run:     runSlack,
	})
}

const slackUsage = "usage: cloudfield slack [link|unlink]"

func runSlack(args []string) error {
	switch {
	case len(args) == 0:
		return withControl(func(c *protocol.Client) error {
			var st protocol.SlackStatusResult
			if err := c.Call(protocol.MethodSlackStatus, struct{}{}, &st); err != nil {
				return olderServer(err)
			}
			var info protocol.ServerInfoResult
			if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
				return err
			}
			return printSlackStatus(os.Stdout, st, info.ServerVersion)
		})
	case len(args) == 1 && args[0] == "link":
		return withControl(func(c *protocol.Client) error {
			var res protocol.SlackLinkResult
			if err := c.Call(protocol.MethodSlackLink, struct{}{}, &res); err != nil {
				return olderServer(err)
			}
			return printSlackCode(os.Stdout, res, time.Now())
		})
	case len(args) == 1 && args[0] == "unlink":
		return withControl(func(c *protocol.Client) error {
			var res protocol.SlackUnlinkResult
			if err := c.Call(protocol.MethodSlackUnlink, struct{}{}, &res); err != nil {
				return olderServer(err)
			}
			fmt.Printf("unlinked Slack user %s (workspace %s); the bot no longer messages you\n", res.Link.UserID, res.Link.TeamID)
			if res.LastMessageError != "" {
				fmt.Println("slack last message failed: " + visible(res.LastMessageError))
			}
			return nil
		})
	}
	return errors.New(named(slackUsage))
}

// printSlackStatus prints st from a server of serverVersion, whose host
// has the cloudfield-server command from v0.8.7-beta.15 on.
func printSlackStatus(w io.Writer, st protocol.SlackStatusResult, serverVersion string) error {
	if !st.Configured {
		server := "cloudfield-server"
		if selfupdate.Behind(serverVersion, "v0.8.7-beta.15") {
			server = "cloudfield-server"
		}
		_, _ = fmt.Fprintf(w, "This server has no Slack bot; an admin sets one up with: sudo %s slack setup (docs/slack.md)\n", server)
		return nil
	}
	state := "connected"
	if !st.Connected {
		state = "not connected: " + st.Error
	}
	_, _ = fmt.Fprintf(w, "Slack bot  %s in workspace %s, %s\n", cmp.Or(st.Bot, "(unknown yet)"), cmp.Or(st.Team, "(unknown yet)"), state)
	if st.Link == nil {
		_, _ = fmt.Fprintln(w, named("Your link  none; link your Slack account with: cloudfield slack link"))
		return nil
	}
	linked, err := time.Parse(time.RFC3339, st.Link.LinkedAt)
	if err != nil {
		return fmt.Errorf("slack.status: linked_at: %w", err)
	}
	_, _ = fmt.Fprintf(w, "Your link  Slack user %s, since %s\n", st.Link.UserID, linked.Local().Format(time.DateOnly))
	_, _ = fmt.Fprintln(w, named("Unlink it: cloudfield slack unlink"))
	return nil
}

func printSlackCode(w io.Writer, res protocol.SlackLinkResult, now time.Time) error {
	expires, err := time.Parse(time.RFC3339, res.ExpiresAt)
	if err != nil {
		return fmt.Errorf("slack.link: expires_at: %w", err)
	}
	to := "the server's Slack bot"
	if res.Bot != "" {
		to = res.Bot
	}
	if res.Team != "" {
		to += " in Slack workspace " + res.Team
	}
	_, _ = fmt.Fprintf(w, "Send this code to %s in a direct message:\n", to)
	_, _ = fmt.Fprintf(w, "  %s   one use, expires in %d minutes\n", res.Code, int(expires.Sub(now).Round(time.Minute)/time.Minute))
	return nil
}
