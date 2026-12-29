package memfile

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// MaxDeltaBytes is the per-prompt block's budget, its tags included.
const MaxDeltaBytes = 2048

// What a change did, as the delta block names it.
const (
	ChangeAdded     = "added"
	ChangeUpdated   = "updated"
	ChangeRetired   = "retired"
	ChangeForgotten = "forgotten"
	ChangeRuleAdded = "rule added"
	ChangeRuleOff   = "rule off"
)

// Change is one change to the member's entries or rules since the context
// was last told. Entry is set for entry changes, Rule for rule changes;
// a forgotten change carries neither.
type Change struct {
	What  string
	At    time.Time
	Entry memstore.Entry
	Rule  Rule
}

// Delta is a rendered per-prompt block.
type Delta struct {
	Text string
	// Shown are the ids of rules whose words the block carries: they join
	// the context's loaded set.
	Shown []string
}

const (
	deltaOpen  = "<cloudfield-memory-changes>\n"
	deltaClose = "</cloudfield-memory-changes>"
)

// RenderDelta renders the changes a prompt carries, at most MaxDeltaBytes,
// counting what does not fit. With memory off it carries rule changes
// only; with the switch off, not those of rules from a preference.
func RenderDelta(changes []Change, mode Mode, workspaces []domain.WorkspaceID) Delta {
	type line struct{ text, rule string }
	var lines []line
	for _, c := range changes {
		text := deltaLine(c, mode, workspaces)
		if text == "" {
			continue
		}
		l := line{text: text}
		if c.What == ChangeRuleAdded && !c.Rule.Held {
			l.rule = c.Rule.ID
		}
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return Delta{}
	}
	var d Delta
	var b strings.Builder
	b.WriteString(deltaOpen)
	n := 0
	for i, l := range lines {
		need := b.Len() + len(l.text) + len(deltaClose)
		if rest := len(lines) - i - 1; rest > 0 {
			need += len(deltaOverflow(rest))
		}
		if need > MaxDeltaBytes {
			break
		}
		b.WriteString(l.text)
		if l.rule != "" {
			d.Shown = append(d.Shown, l.rule)
		}
		n++
	}
	if rest := len(lines) - n; rest > 0 {
		b.WriteString(deltaOverflow(rest))
	}
	b.WriteString(deltaClose)
	d.Text = b.String()
	return d
}

func deltaOverflow(n int) string {
	return fmt.Sprintf("- %d more changes: search memory; the full index loads at the next New conversation.\n", n)
}

func deltaLine(c Change, mode Mode, workspaces []domain.WorkspaceID) string {
	switch c.What {
	case ChangeForgotten:
		return "- forgotten: one entry; its words are gone\n"
	case ChangeRuleAdded, ChangeRuleOff:
		if mode == ModeSwitchOff && c.Rule.FromPreference || !reaches(c.Rule, workspaces) {
			return ""
		}
		if c.What == ChangeRuleOff {
			return "- rule off: " + ruleName(c.Rule) + "\n"
		}
		return "- rule added: " + strings.Join(ruleFields(c.Rule, false), " · ") + "\n"
	}
	e := c.Entry
	if mode != ModeOn || e.State == memstore.StateQuarantined || !indexKind(e, workspaces) {
		return ""
	}
	switch c.What {
	case ChangeAdded:
		return "- added " + EntryName(e) + " (" + day(c.At) + ")\n"
	case ChangeUpdated:
		return "- updated " + EntryName(e) + ", version " + strconv.Itoa(e.Version) + "\n"
	case ChangeRetired:
		return "- retired " + EntryName(e) + "\n"
	}
	return ""
}

func ruleName(r Rule) string {
	if r.Path == "" {
		return "rules/" + r.ID
	}
	return r.Path
}
