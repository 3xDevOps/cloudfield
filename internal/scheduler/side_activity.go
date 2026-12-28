package scheduler

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// Activity has its own budget so a verbose command cannot displace the task.
// The log is read newest first. Plan and task lists replace earlier lists;
// only output is a delta on successive snapshots of the same tool call.
type sideActivity struct {
	Turn       string     `json:"latest_turn,omitempty"`
	Plan       []string   `json:"plan,omitempty"`
	Background []string   `json:"background,omitempty"`
	Tools      []sideTool `json:"recent_tools,omitempty"`
	Report     string     `json:"latest_report,omitempty"`
}

type sideTool struct {
	Title    string   `json:"title"`
	Status   string   `json:"status"`
	ExitCode *int     `json:"exit_code,omitempty"`
	Subagent bool     `json:"subagent,omitempty"`
	Paths    []string `json:"paths,omitempty"`
	Changes  string   `json:"changes,omitempty"`
	Output   string   `json:"output,omitempty"`

	turn   int64
	id     string
	parent string
	omit   bool
}

func (a *sideActivity) add(item acphost.Item) {
	switch item.Kind {
	case acphost.KindTurnStart, acphost.KindTurnEnd:
		if a.Turn == "" {
			a.Turn = "running"
			if item.Kind == acphost.KindTurnEnd {
				a.Turn = "ended"
			}
		}
	case acphost.KindPlan:
		if a.Plan == nil && item.PlanParentID == "" {
			a.Plan = []string{}
			for _, step := range item.Plan[:min(32, len(item.Plan))] {
				a.Plan = append(a.Plan, truncateRunes(secretscreen.Text(step.Status+": "+step.Content), 200))
			}
		}
	case acphost.KindBackground:
		if a.Background == nil {
			a.Background = []string{}
			for _, task := range item.Tasks[:min(16, len(item.Tasks))] {
				a.Background = append(a.Background, truncateRunes(secretscreen.Text(task.Type+": "+task.Description), 200))
			}
		}
	case acphost.KindToolCall:
		if c := item.ToolCall; c != nil {
			a.tool(item.Turn, c)
		}
	}
}

func (a *sideActivity) tool(turn int64, c *acphost.ToolCall) {
	// A call still open at turn end can finish in a later turn. A settled
	// call in an earlier turn is a different use of the same ID.
	i := -1
	for j, held := range slices.Backward(a.Tools) {
		if held.id == c.ID && held.parent == c.ParentID {
			if held.turn == turn || c.Status != "completed" && c.Status != "failed" {
				i = j
			}
			break
		}
	}
	latest := i == -1
	if latest {
		if len(a.Tools) == 20 {
			return
		}
		i = len(a.Tools)
		a.Tools = append(a.Tools, sideTool{turn: turn, id: c.ID, parent: c.ParentID})
	}
	t := &a.Tools[i]
	t.turn = turn
	if t.omit {
		return
	}
	// If any snapshot identifies a credential file, omit the entire call.
	if slices.ContainsFunc(c.Locations, func(l acphost.Location) bool { return secretscreen.CredentialFile(l.Path) }) ||
		slices.ContainsFunc(c.Diffs, func(d acphost.Diff) bool { return secretscreen.CredentialFile(d.Path) }) {
		t.omit = true
		return
	}
	if c.Output != "" && len(t.Output) < 2048 {
		t.Output = c.Output + t.Output
	}
	if !latest {
		return
	}
	t.Title = truncateRunes(secretscreen.Text(cmp.Or(c.Title, c.ToolName, c.ToolKind)), 256)
	t.Status = truncateRunes(secretscreen.Text(c.Status), 32)
	t.ExitCode = c.ExitCode
	t.Subagent = c.ParentID != "" || c.Subagent != nil
	for _, loc := range c.Locations[:min(4, len(c.Locations))] {
		t.Paths = append(t.Paths, truncateRunes(secretscreen.Text(loc.Path), 200))
	}
	for _, d := range c.Diffs {
		if len(t.Changes) >= 1024 {
			break
		}
		// Diff prefixes break multiline secret detection. Drop the patch
		// rather than just masking a password field's first line.
		if secretscreen.Shaped(d.Patch) {
			t.Changes += d.Path + " [patch withheld]\n"
		} else {
			t.Changes += fmt.Sprintf("%s\n%s\n", d.Path, d.Patch)
		}
	}
	t.Changes = truncateRunes(secretscreen.Text(t.Changes), 1024)
	if c.OutputBytes == 0 && c.Output == "" && c.ToolKind != "read" {
		for _, block := range c.Content {
			if block.Type == "text" && len(t.Output) < 2048 {
				if t.Output != "" {
					t.Output += "\n"
				}
				t.Output += block.Text
			}
		}
	}
}

func (a *sideActivity) finish() {
	a.Tools = slices.DeleteFunc(a.Tools, func(t sideTool) bool { return t.omit })
	slices.Reverse(a.Tools)
	for i := range a.Tools {
		t := &a.Tools[i]
		// Screen after joining deltas, before taking the tail with the result.
		text := secretscreen.Text(t.Output)
		if len(text) > 1024 {
			text = "…" + strings.ToValidUTF8(text[len(text)-1024:], "")
		}
		t.Output = text
	}
}
