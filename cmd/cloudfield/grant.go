package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const grantUsage = "cloudfield grant show [--workspace <name>]\n" +
	"cloudfield grant set --workspace <name> --allow <capability>[,...] [--expires <RFC3339|duration>]\n" +
	"cloudfield grant revoke --workspace <name>\n" +
	"cloudfield grant ceiling [--workspace <name>] [--set <capability>[,...] | --level <level>]\n" +
	"cloudfield grant pause [--workspace <name> | --server]\n" +
	"cloudfield grant resume [--workspace <name> | --server]"

func init() {
	register(command{
		name:  "grant",
		short: "set what your Assistant may do without asking, per workspace, and Pause it",
		usage: grantUsage,
		example: "cloudfield grant set --workspace app --allow observe,answer.questions --expires 72h\n" +
			"cloudfield grant show --workspace app\n" +
			"cloudfield grant pause",
		guides: map[string]string{"grant": "docs/assistant.md#grants-and-pause"},
		run:    runGrant,
	})
}

func runGrant(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: " + strings.ReplaceAll(grantUsage, "\n", "\n       ")))
	}
	switch args[0] {
	case "show":
		return grantShow(args[1:])
	case "set":
		return grantSet(args[1:])
	case "revoke":
		return grantRevoke(args[1:])
	case "ceiling":
		return grantCeiling(args[1:])
	case "pause", "resume":
		return grantPause(args[0], args[1:])
	default:
		return fmt.Errorf("unknown grant command %q", args[0])
	}
}

func grantShow(args []string) error {
	fs := newFlagSet("grant show")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(named("usage: cloudfield grant show [--workspace <name>]"))
	}
	return withControl(func(c *protocol.Client) error {
		ws, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		var got protocol.GrantGetResult
		if err := c.Call(protocol.MethodGrantGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &got); err != nil {
			return err
		}
		fmt.Printf("workspace  %s\n", ws)
		if got.Grant == nil {
			fmt.Println("grant      none")
		} else {
			fmt.Printf("grant      %s\n", describeGrant(*got.Grant))
		}
		if got.Grant != nil && got.Grant.Level != "" {
			var level protocol.AssistantLevelGetResult
			var rpc *protocol.Error
			if err := c.Call(protocol.MethodAssistantLevelGet, protocol.AssistantLevelGetParams{Limit: 1}, &level); errors.As(err, &rpc) && rpc.Code == protocol.CodeUnavailable {
				fmt.Printf("level      %s\n", rpc.Message)
			} else if err != nil {
				return err
			} else if line := describeLevel(level, ws); line != "" {
				fmt.Printf("level      %s\n", line)
			}
		}
		fmt.Printf("ceiling    %s\n", describeCeiling(got.Ceiling))
		var ceiling protocol.CeilingResult
		if err := c.Call(protocol.MethodCeilingGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &ceiling); err != nil {
			return err
		}
		for _, p := range []*protocol.DelegateScopePause{ceiling.Pause, ceiling.ServerPause} {
			if p != nil {
				fmt.Printf("paused     %s\n", describeScopePause(*p))
			}
		}
		if got.Pause == nil {
			fmt.Println("my pause   off")
		} else {
			fmt.Printf(named("my pause   on since %s, from %s; every grant is stopped until cloudfield grant resume\n"),
				got.Pause.PausedAt.Local().Format(time.DateTime), got.Pause.Via)
		}
		return nil
	})
}

func grantSet(args []string) error {
	const usage = "usage: cloudfield grant set --workspace <name> --allow <capability>[,...] [--expires <RFC3339|duration>]"
	fs := newFlagSet("grant set")
	workspace := fs.String("workspace", "", "workspace ID or name")
	allow := fs.String("allow", "", "comma-separated capabilities, such as observe,answer.questions")
	expires := fs.String("expires", "", "when the grant ends: an RFC3339 time or a duration such as 72h (default: never)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *workspace == "" || *allow == "" {
		return errors.New(named(usage))
	}
	var until *time.Time
	if *expires != "" {
		t, err := parseExpiry(*expires, time.Now())
		if err != nil {
			return err
		}
		until = &t
	}
	return withControl(func(c *protocol.Client) error {
		ws, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		var got protocol.GrantGetResult
		if err := c.Call(protocol.MethodGrantGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &got); err != nil {
			return err
		}
		p := protocol.GrantSetParams{WorkspaceID: ws, Capabilities: splitCapabilities(*allow), ExpiresAt: until}
		if got.Grant != nil {
			p.BaseVersion = got.Grant.Version
		}
		var res protocol.GrantResult
		if err := c.Call(protocol.MethodGrantSet, p, &res); err != nil {
			return err
		}
		fmt.Printf("grant in %s: %s\n", ws, describeGrant(res.Grant))
		return nil
	})
}

func grantRevoke(args []string) error {
	fs := newFlagSet("grant revoke")
	workspace := fs.String("workspace", "", "workspace ID or name")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *workspace == "" {
		return errors.New(named("usage: cloudfield grant revoke --workspace <name>"))
	}
	return withControl(func(c *protocol.Client) error {
		ws, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		var res protocol.GrantResult
		if err := c.Call(protocol.MethodGrantRevoke, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &res); err != nil {
			return err
		}
		fmt.Printf("grant in %s: %s\n", ws, describeGrant(res.Grant))
		return nil
	})
}

func grantCeiling(args []string) error {
	fs := newFlagSet("grant ceiling")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	set := fs.String("set", "", "comma-separated capabilities any grant in the workspace may hold; workspace admins only")
	level := fs.String("level", "", "cap every Assistant in the workspace at a level: ask_everything, answer_routine, keep_moving or carry; "+
		"workspace admins only")
	given := map[string]bool{}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(named("usage: cloudfield grant ceiling [--workspace <name>] [--set <capability>[,...] | --level <level>]"))
	}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["set"] && given["level"] {
		return errors.New("give --set or --level, not both")
	}
	change := given["set"] || given["level"]
	return withControl(func(c *protocol.Client) error {
		ws, err := resolveWorkspace(c, *workspace)
		if err != nil {
			return err
		}
		var res protocol.CeilingResult
		if err := c.Call(protocol.MethodCeilingGet, protocol.GrantWorkspaceParams{WorkspaceID: ws}, &res); err != nil {
			return err
		}
		if change {
			p := protocol.CeilingSetParams{WorkspaceID: ws, Level: *level, BaseVersion: res.Ceiling.Version}
			if given["set"] {
				p.Capabilities = splitCapabilities(*set)
			}
			if err := c.Call(protocol.MethodCeilingSet, p, &res); err != nil {
				return err
			}
		}
		fmt.Printf("ceiling in %s: %s\n", ws, describeCeiling(res.Ceiling))
		return nil
	})
}

func grantPause(verb string, args []string) error {
	fs := newFlagSet("grant " + verb)
	workspace := fs.String("workspace", "", "every Assistant in this workspace; workspace admins only")
	server := fs.Bool("server", false, "every Assistant on the server; super admins only")
	err := fs.Parse(args)
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if err != nil || fs.NArg() != 0 || given["workspace"] && (*workspace == "" || *server) {
		return fmt.Errorf(named("usage: cloudfield grant %s [--workspace <name> | --server]"), verb)
	}
	return withControl(func(c *protocol.Client) error {
		if !given["workspace"] && !*server {
			return delegatePause(c, os.Stdout, verb == "pause")
		}
		p := protocol.DelegateScopeParams{Server: *server}
		if *workspace != "" {
			ws, err := resolveWorkspace(c, *workspace)
			if err != nil {
				return err
			}
			p.WorkspaceID = ws
		}
		return scopePause(c, os.Stdout, p, verb == "pause")
	})
}

func scopePause(c *protocol.Client, w io.Writer, p protocol.DelegateScopeParams, pause bool) error {
	if pause {
		var res protocol.DelegateScopePauseResult
		if err := c.Call(protocol.MethodDelegateScopePause, p, &res); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, "paused %s: nothing is done alone until it is resumed\n", describeScopePause(res.Pause))
		return err
	}
	var res protocol.DelegateResumeResult
	if err := c.Call(protocol.MethodDelegateScopeResume, p, &res); err != nil {
		return err
	}
	msg := "resumed: the Assistants' grants apply again"
	if !res.Resumed {
		msg = "not paused"
	}
	_, err := fmt.Fprintln(w, msg)
	return err
}

func delegatePause(c *protocol.Client, w io.Writer, pause bool) error {
	if pause {
		var res protocol.DelegatePauseResult
		if err := c.Call(protocol.MethodDelegatePause, struct{}{}, &res); err != nil {
			return err
		}
		_, err := fmt.Fprintf(w, named("paused since %s: every grant is stopped until cloudfield grant resume\n"), res.Pause.PausedAt.Local().Format(time.DateTime))
		return err
	}
	var res protocol.DelegateResumeResult
	if err := c.Call(protocol.MethodDelegateResume, struct{}{}, &res); err != nil {
		return err
	}
	msg := "resumed: your grants apply again"
	if !res.Resumed {
		msg = "not paused"
	}
	_, err := fmt.Fprintln(w, msg)
	return err
}

// parseExpiry reads an RFC3339 time or a duration from now.
func parseExpiry(v string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return time.Time{}, fmt.Errorf("--expires %q: want an RFC3339 time such as 2026-12-31T18:00:00Z or a duration such as 72h", v)
	}
	return now.Add(d), nil
}

func splitCapabilities(v string) []string {
	caps := []string{}
	for c := range strings.SplitSeq(v, ",") {
		if c = strings.TrimSpace(c); c != "" {
			caps = append(caps, c)
		}
	}
	return caps
}

func describeGrant(g protocol.Grant) string {
	if g.Revoked {
		return fmt.Sprintf("v%d revoked", g.Version)
	}
	s := fmt.Sprintf("v%d %s", g.Version, strings.Join(g.Capabilities, ", "))
	if g.ExpiresAt != nil {
		s += ", expires " + g.ExpiresAt.Local().Format(time.DateTime)
	}
	return s
}

func describeCeiling(c protocol.GrantCeiling) string {
	caps := strings.Join(c.Capabilities, ", ")
	if caps == "" {
		caps = "nothing"
	}
	if c.Version == 0 {
		return fmt.Sprintf("v0 (default) %s", caps)
	}
	if c.Level != "" {
		return fmt.Sprintf("v%d %s (by %s %s) %s", c.Version, c.Level, c.WrittenBy, c.UpdatedAt.Local().Format(time.DateOnly), caps)
	}
	return fmt.Sprintf("v%d %s", c.Version, caps)
}

func describeScopePause(p protocol.DelegateScopePause) string {
	where := "server"
	if !p.Server {
		where = "workspace " + p.WorkspaceID
	}
	return fmt.Sprintf("%s since %s by %s via %s", where, p.PausedAt.Local().Format("2006-01-02 15:04"), p.PausedBy, p.Via)
}

// describeLevel is the member's level, where it was last set, and what
// holds in workspace ws.
func describeLevel(l protocol.AssistantLevelGetResult, ws string) string {
	if l.Level == nil {
		return ""
	}
	s := fmt.Sprintf("%s (v%d", l.Level.Level, l.Level.Version)
	if len(l.Changes) > 0 && l.Changes[0].Version == l.Level.Version {
		source, _, _ := strings.Cut(l.Changes[0].SourceRef, ":")
		s += ", " + source + " " + l.Changes[0].At.Local().Format(time.DateOnly)
	}
	s += ")"
	for _, row := range l.Workspaces {
		if row.WorkspaceID != ws || row.Effective == "" {
			continue
		}
		switch row.Effective {
		case "capabilities":
			s += "; the grant here is set by capabilities"
		case l.Level.Level, "paused":
			s += " effective " + row.Effective
		default:
			s += " effective " + row.Effective + " (capped)"
		}
	}
	return s
}
