package memory

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// LaunchBrief gives a session its workspace and personal pins and note
// counts. Recent sessions are only included on explicit request.
func (s *Service) LaunchBrief(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, self domain.RunID) (string, error) {
	return s.buildBrief(ctx, workspace, member, carry.Viewer{Member: member, Run: self}, false, nil)
}

// Brief is the full team memory brief requested by a session: the
// titles of the workspace's pins and member's own, the runs other than
// self that finished in the last 48 hours, and where to look for more,
// framed by coordhooks.MemoryRule. Every line is a pin or built by the
// server, so no unpinned agent text, report prose or run title reaches it.
// It fits in protocol.MemoryBriefMaxBytes by dropping older run lines, and
// is empty when there is nothing to say. reader is who reads it: it holds
// only the sessions both member and reader reach.
func (s *Service) Brief(ctx context.Context, workspace domain.WorkspaceID, member, reader domain.MemberID, self domain.RunID) (string, error) {
	return s.buildBrief(ctx, workspace, member, carry.Viewer{Member: reader, Run: self}, true, nil)
}

// DescribeBrief returns the member's brief as reader reads it and the
// parts that survived its byte limit.
func (s *Service) DescribeBrief(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, reader carry.Viewer) (protocol.MemoryBriefResult, error) {
	var parts protocol.MemoryBriefContext
	text, err := s.buildBrief(ctx, workspace, member, reader, true, &parts)
	return protocol.MemoryBriefResult{Text: text, Context: &parts}, err
}

func (s *Service) buildBrief(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, reader carry.Viewer, recent bool, parts *protocol.MemoryBriefContext) (string, error) {
	self := reader.Run
	const method = protocol.MethodMemoryBrief
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return "", fail(method, err)
	}
	reach, err := s.reach(ctx, member, reader.Member)
	if err != nil {
		return "", fail(method, err)
	}
	now := time.Now()
	query := store.MemoryBriefQuery{Workspace: workspace, Workspaces: reach, Member: member, Self: self, Since: now.Add(-protocol.MemoryBriefWindow)}
	if recent {
		query.Runs = protocol.MemoryBriefMaxRuns + 1 // self may be among them
	}
	in, err := s.cfg.Store.ReadMemoryBrief(ctx, query)
	if err != nil {
		return "", fail(method, err)
	}
	var runs []string
	if recent && len(in.Runs) > 0 {
		hidden := s.hideTasks(ctx, reader, in.Runs)
		for _, r := range in.Runs {
			if r.ID != self && len(runs) < protocol.MemoryBriefMaxRuns {
				runs = append(runs, runLine(r, hidden[r.ID], now))
			}
		}
	}
	if len(in.Pinned) == 0 && len(runs) == 0 && in.Notes == 0 {
		return "", nil
	}
	pins := make([]string, 0, len(in.Pinned))
	for _, m := range in.Pinned {
		whose := memberName(m.PinnedByName, string(m.PinnedBy))
		if m.Scope == store.MemoryScopeMember {
			whose = "yours"
		}
		pins = append(pins, fmt.Sprintf("- %s %s (%s): %s", m.ID, m.Kind, whose, inline(m.Title, 0)))
	}
	b := brief{pins: pins, runs: runs}
	b.head, b.tail = frame(ws.Name, in.LiveRuns, in.Notes, in.AgentNotes)
	// Pins within their budgets leave room for at least one run line, so
	// pins are dropped only when rows bypassed the budgets.
	for len(b.String()) > protocol.MemoryBriefMaxBytes && len(b.runs)+len(b.pins) > 0 {
		if len(b.runs) > 0 {
			b.runs = b.runs[:len(b.runs)-1]
			continue
		}
		b.pins = b.pins[:len(b.pins)-1]
		b.hidden++
	}
	if parts != nil {
		for _, m := range in.Pinned[:len(b.pins)] {
			parts.Pins = append(parts.Pins, protocol.MemoryBriefPin{ID: m.ID, Title: inline(m.Title, 0), Scope: string(m.Scope)})
		}
		for _, line := range b.runs {
			parts.Recent = append(parts.Recent, strings.TrimPrefix(line, "- "))
		}
	}
	return b.String(), nil
}

// frame is the brief's opening and closing lines. The workspace name is
// cut and unquoted so the whole frame stays within the 512 bytes the pin
// budgets leave beside the run lines.
func frame(workspace string, live, notes, agentNotes int) (string, string) {
	head := `<team-memory workspace="` + inline(strings.ReplaceAll(workspace, `"`, "'"), protocol.MemoryBriefTaskBytes) +
		"\">\n" + coordhooks.MemoryRule + "\n"
	tail := fmt.Sprintf("%s: aether-internal status. %s (%s): aether-internal memory search <words>\n</team-memory>",
		count(live, "live session"), count(notes, "team note"), count(agentNotes, "unpinned agent note"))
	return head, tail
}

type brief struct {
	head, tail string
	pins, runs []string
	hidden     int
}

func (b brief) String() string {
	var out strings.Builder
	out.WriteString(b.head)
	if len(b.pins) > 0 || b.hidden > 0 {
		out.WriteString("Pinned:\n")
		for _, line := range b.pins {
			out.WriteString(line + "\n")
		}
		if b.hidden > 0 {
			out.WriteString("- " + count(b.hidden, "more pinned note") + " did not fit\n")
		}
	}
	if len(b.runs) > 0 {
		fmt.Fprintf(&out, "Recent sessions (%dh):\n", int(protocol.MemoryBriefWindow.Hours()))
		for _, line := range b.runs {
			out.WriteString(line + "\n")
		}
	}
	out.WriteString(b.tail)
	return out.String()
}

// hideTasks puts in place of each run's task its parent session wrote
// that reader does not read the line that says who does, and reports
// which; it empties each branch reader does not read (carry.Reads Branch).
func (s *Service) hideTasks(ctx context.Context, reader carry.Viewer, runs []*store.MemoryBriefRun) map[domain.RunID]bool {
	reads := s.carried.Reads(reader)
	hidden := make(map[domain.RunID]bool, len(runs))
	for _, r := range runs {
		r.Task, hidden[r.ID] = reads.Task(ctx, r.Parent, r.Task)
		r.Branch, _ = reads.Branch(ctx, r.ID, r.Branch, r.BranchSource)
	}
	return hidden
}

// runLine says who ran what and how it ended, from server-owned fields
// and the first line of the task a member typed; a hidden task is the
// whole line in its place.
func runLine(r *store.MemoryBriefRun, hidden bool, now time.Time) string {
	outcome := string(r.Outcome)
	if outcome == "" {
		outcome = string(r.Status)
	}
	line := fmt.Sprintf("- %s %s %s", memberName(r.MemberName, "unknown"), r.Harness, outcome)
	if r.Branch != "" {
		line += " `" + r.Branch + "`"
	}
	if r.PRNumber > 0 {
		line += " PR #" + strconv.Itoa(r.PRNumber)
		if r.PRState != "" {
			line += " " + r.PRState
		}
	}
	line += ", " + age(now.Sub(r.FinishedAt))
	if hidden {
		return line + ": " + strconv.Quote(r.Task)
	}
	if task := inline(r.Task, protocol.MemoryBriefTaskBytes); task != "" {
		line += ": " + strconv.Quote(task)
	}
	return line
}

// memberName is display, or fallback without one, cut so a pin's line
// stays within store.MemoryPinLineOverhead plus its title.
func memberName(display, fallback string) string {
	return inline(name(display, fallback), store.MemoryPinNameBytes)
}

func age(d time.Duration) string {
	if d < time.Hour {
		return strconv.Itoa(max(1, int(d.Minutes()))) + "m"
	}
	return strconv.Itoa(int(d.Hours())) + "h"
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// inline puts text on one line without control characters, which would
// reach a member's terminal and the launch argv, defuses the brief's tag
// and, when maxBytes is positive, cuts it to that many bytes on a rune
// boundary.
func inline(text string, maxBytes int) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = frameTag.ReplaceAllStringFunc(strings.Join(strings.Fields(text), " "), func(tag string) string {
		return strings.Replace(tag, "-", " ", 1)
	})
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
