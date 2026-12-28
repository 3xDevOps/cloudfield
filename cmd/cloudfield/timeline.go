package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// timelinePageSize is how much history one request asks for; the command
// pages until the server reports no more.
const timelinePageSize = 200

func init() {
	register(command{
		name:    "timeline",
		short:   "show a workspace's history, filterable and exportable as JSONL",
		usage:   "cloudfield timeline [<session-id>] [--workspace <name>] [--member <member>] [--type <types>] [--limit <n>] [--jsonl]",
		example: "cloudfield timeline run-d6ay38tj8j --limit 50",
		flags:   true,
		run:     runTimeline,
	})
}

func runTimeline(args []string) error {
	fs := newFlagSet("timeline")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace, or the session's with --run)")
	run := fs.String("run", "", "only events for this session")
	member := fs.String("member", "", "only events by this member (ID or display name)")
	types := fs.String("type", "", "comma-separated event types, e.g. run.status,workspace.timeline")
	limit := fs.Int("limit", 200, "stop after this many entries (0 for the whole history)")
	jsonl := fs.Bool("jsonl", false, "write one JSON event per line instead of a table")
	var positional []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional, args = args[:1], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	positional = append(positional, fs.Args()...)
	switch {
	case len(positional) > 1, len(positional) == 1 && *run != "":
		return errors.New(named("usage: cloudfield timeline [<session-id>] [flags]; name the session once, as an argument or with --run"))
	case len(positional) == 1:
		*run = positional[0]
	}
	return withControl(func(c *protocol.Client) error {
		wsID, err := timelineWorkspace(c, *workspace, *run)
		if err != nil {
			return err
		}
		params := protocol.WorkspaceTimelineParams{
			WorkspaceID: wsID,
			RunID:       *run,
			Types:       splitTypes(*types),
		}
		if *member != "" {
			m, merr := resolveMember(c, *member)
			if merr != nil {
				return merr
			}
			params.MemberID = m.ID
		}
		if *jsonl {
			enc := json.NewEncoder(os.Stdout)
			return eachTimelinePage(c, params, *limit, func(page []protocol.Event) error {
				for _, ev := range page {
					if encErr := enc.Encode(ev); encErr != nil {
						return fmt.Errorf("write jsonl: %w", encErr)
					}
				}
				return nil
			})
		}
		byID, err := memberDirectory(c)
		if err != nil {
			return err
		}
		return printTimeline(c, params, *limit, byID)
	})
}

func timelineWorkspace(c *protocol.Client, workspace, runID string) (string, error) {
	if workspace != "" || runID == "" {
		return resolveWorkspace(c, workspace)
	}
	r, err := getRun(c, runID)
	if err != nil {
		return "", err
	}
	return r.WorkspaceID, nil
}

func splitTypes(list string) []string {
	var out []string
	for _, t := range strings.Split(list, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// eachTimelinePage walks the history a page at a time, stopping when the
// server reports no more, when want entries have been visited (want zero
// means the whole history), or when visit fails.
func eachTimelinePage(c *protocol.Client, params protocol.WorkspaceTimelineParams, want int, visit func([]protocol.Event) error) error {
	seen := 0
	for {
		params.Limit = timelinePageSize
		if want > 0 && want-seen < timelinePageSize {
			params.Limit = want - seen
		}
		var res protocol.WorkspaceTimelineResult
		if err := c.Call(protocol.MethodWorkspaceTimeline, params, &res); err != nil {
			return err
		}
		if err := visit(res.Events); err != nil {
			return err
		}
		seen += len(res.Events)
		before := params.AfterSeq
		params.AfterSeq = res.NextSeq
		if !res.More || res.NextSeq <= before || (want > 0 && seen >= want) {
			return nil
		}
	}
}

func printTimeline(c *protocol.Client, params protocol.WorkspaceTimelineParams, want int, byID map[string]protocol.Member) error {
	color := term.IsTerminal(int(os.Stdout.Fd()))
	name := func(id string) string {
		m, ok := byID[id]
		if !ok {
			return id
		}
		if color {
			return attribution.Sprint(m.Color, m.DisplayName)
		}
		return m.DisplayName
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SEQ\tTIME\tACTOR\tRUN\tTYPE\tDETAIL")
	err := eachTimelinePage(c, params, want, func(page []protocol.Event) error {
		for _, ev := range page {
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n",
				ev.Seq, shortTime(ev.Time), timelineActor(ev, name), ev.RunID, ev.Type, printable(timelineDetail(ev, name)))
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tw.Flush()
}

// printable neutralizes control characters so agent-authored text cannot
// drive the operator's terminal or break a table. That includes C1
// (U+0080-U+009F), which some terminals act on when it arrives as UTF-8.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func shortTime(stamp string) string {
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return stamp
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// timelineActor names who sent a room message, or the steer that delivered
// one, with domain.Sender's words. The via is chosen before printable
// rewrites it. A resolution is the resolver's act and a mail wake notice no
// person's, so neither has a via.
func timelineActor(ev protocol.Event, name func(string) string) string {
	if ev.ActorID == "" {
		return ""
	}
	actor := name(ev.ActorID)
	var via string
	if p, err := events.DecodePayload(events.Type(ev.Type), ev.Payload); err == nil {
		switch v := p.(type) {
		case events.RoomMessagePayload:
			if v.Resolution == "" && string(v.ActorID) == ev.ActorID {
				via = v.Via
			}
		case events.TimelinePayload:
			if v.Kind == events.TimelineSteer {
				via = v.Via
			}
		}
	}
	switch via {
	case "", domain.ViaAgentMail, domain.ViaAssistant:
		return domain.Sender(actor, via)
	}
	return domain.ConnectorSender(actor, printable(via))
}

// timelineDetail renders one entry's payload as a single line. Payload
// types the CLI does not know - a newer server's - fall back to their raw
// JSON rather than being dropped.
func timelineDetail(ev protocol.Event, name func(string) string) string {
	p, err := events.DecodePayload(events.Type(ev.Type), ev.Payload)
	if err != nil {
		return string(ev.Payload)
	}
	switch v := p.(type) {
	case events.RunStatusPayload:
		detail := string(v.To)
		if v.From != "" {
			detail = string(v.From) + " -> " + detail
		}
		if v.Reason != "" {
			detail += " (" + v.Reason + ")"
		}
		if v.Activity != "" {
			detail += " · " + string(v.Activity)
			if v.Cause != "" {
				detail += " by " + string(v.Cause)
			}
		}
		if v.Warning != "" {
			detail += " · warning: " + v.Warning
		}
		return detail
	case events.TimelinePayload:
		detail := string(v.Kind)
		switch {
		case v.Kind == events.TimelineReport && v.WaitingFor != "":
			detail = v.Outcome + " for " + v.WaitingFor + ": " + firstLine(v.Summary)
		case v.Kind == events.TimelineReport:
			detail = v.Outcome + ": " + firstLine(v.Summary)
		case v.Kind == events.TimelineHandoff && v.Message != "":
			detail += " to " + name(v.Message)
		case v.Message != "":
			detail += ": " + firstLine(v.Message)
		}
		return detail
	case events.CoordMessagePayload:
		return fmt.Sprintf("%s -> %s · %s", v.FromRunID, v.ToRunID, v.Kind)
	case events.CoordMessageAckedPayload:
		return fmt.Sprintf("%s acknowledged %s", v.ToRunID, v.MessageID)
	case events.PresencePayload:
		return string(v.State)
	case events.RunCostPayload:
		if !v.Metered {
			return "unmetered"
		}
		return fmt.Sprintf("%d in / %d out tokens, $%.4f", v.InputTokens, v.OutputTokens, v.CostUSD)
	case events.RunDiffPayload:
		if v.NotCurrent != nil {
			line := "diff not current since " + v.NotCurrent.Since.Local().Format("2006-01-02 15:04:05") + ": " + firstLine(v.NotCurrent.Error)
			if v.NotCurrent.Reported != "" {
				line += "; reported by the session: " + v.NotCurrent.Reported
			}
			return line
		}
	}
	return string(ev.Payload)
}

// firstLine keeps multi-line text from breaking a table row.
func firstLine(s string) string {
	line, _, cut := strings.Cut(s, "\n")
	if cut {
		line += " ..."
	}
	return line
}
