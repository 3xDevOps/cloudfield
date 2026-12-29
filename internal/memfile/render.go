// Package memfile renders a member's MEMORY.md, the index the Assistant
// loads at the start of every agent session, and the per-prompt block of
// changes since. It holds only the person's words, server sentences, ids,
// dates and the titles of entries the person or the server wrote, so
// loading it never lowers a context's level.
package memfile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// Byte budgets of MEMORY.md, in bytes of UTF-8 including each part's
// heading and its overflow line.
const (
	MaxBytes        = 16384
	RulesBudget     = 6144
	AuthorityBudget = 1024
	IndexBudget     = 9216
	// indexReserve is kept for the index heading and its overflow line
	// when rules borrow the index's bytes.
	indexReserve = 200
	// maxGrantLines is how many workspaces with a grant are named before
	// the rest fold into one line.
	maxGrantLines = 5
	useWindow     = 30 * 24 * time.Hour
)

// Mode is what the file may hold.
type Mode int

const (
	// ModeOn renders rules, authority and the index.
	ModeOn Mode = iota
	// ModeMemoryOff is the member's memory off or a temporary chat: rules
	// still load, the index does not.
	ModeMemoryOff
	// ModeSwitchOff is -assistant-memory switched off after it was on:
	// rules saved while on keep loading; preference rules load through the
	// preference notes instead.
	ModeSwitchOff
)

// Rule is one active rule as MEMORY.md shows it.
type Rule struct {
	ID       string
	Enforced bool
	// Held is a restriction kept after its words were forgotten.
	Held           bool
	FromPreference bool
	Words          string
	Workspace      domain.WorkspaceID
	SaidAt         time.Time
	UntilAt        time.Time
	UntilEvent     *memstore.UntilEvent
	Reason         string
	// ReasonBy is memstore.ByPerson when the person stated the reason.
	ReasonBy string
	// Path is the rule's entry, rules/<slug>.md; empty for a held rule.
	Path string
}

// Grant is a workspace where the member's grant holds a capability now.
type Grant struct {
	Workspace    domain.WorkspaceID
	Version      int
	Capabilities []string
	Until        time.Time
}

// Authority is what the server's records say the Assistant may do now.
type Authority struct {
	PausedSince   time.Time
	Grants        []Grant
	ApprovalRules int
	AutoApproval  bool
	WakeTurns     bool
}

// Input is everything one render reads, all of one member.
type Input struct {
	Mode      Mode
	BuiltAt   time.Time
	Rules     []Rule
	Authority Authority
	// Entries are the member's entries read for the standing audience.
	Entries []memstore.Entry
	// Workspaces are the workspaces the member belongs to now.
	Workspaces []domain.WorkspaceID
}

// File is a rendered MEMORY.md.
type File struct {
	Text string
	// Loaded and Unloaded are the ids of the rules part 1 holds and of
	// those it left out.
	Loaded, Unloaded []string
	Entries          int
}

const (
	indexHeading     = "## Index\n"
	rulesHeading     = "## Rules\n"
	authorityHeading = "## Authority now\n"
	memoryOffLine    = "Memory is off: the index is not loaded and the memory tools refuse; your rules still apply.\n"
	switchOffLine    = "Rules saved earlier still apply; the index and the memory tools are switched off on this server.\n"
)

// Render builds MEMORY.md from in. The result is at most MaxBytes.
func Render(in Input) File {
	head := "# Memory\n\nBuilt " + stamp(in.BuiltAt) + " by the server from your member's records. Read-only: change it with the cloudfield_my_memory_* tools; rules change only in Settings → Rules.\n\n"
	authority := renderAuthority(in.Authority) + "\n"
	rules := slices.DeleteFunc(slices.Clone(in.Rules), func(r Rule) bool {
		return !reaches(r, in.Workspaces) || in.Mode == ModeSwitchOff && r.FromPreference
	})
	loaded, left := FitRules(rules, MaxBytes-len(head)-len(authority)-indexReserve)
	f := File{Loaded: ids(loaded), Unloaded: ids(left)}
	text := head + rulesPart(loaded, len(left)) + "\n" + authority
	switch in.Mode {
	case ModeMemoryOff:
		text += memoryOffLine
	case ModeSwitchOff:
		text += switchOffLine
	default:
		var index string
		index, f.Entries = renderIndex(in, MaxBytes-len(text))
		text += index
	}
	f.Text = text
	return f
}

// FitRules is the one definition of which rules MEMORY.md loads: it
// orders rules (enforced oldest first, then judged rules not from a
// preference newest first, then rules from a preference newest first) and
// leaves rules out until the rules part, heading and overflow line
// included, fits room bytes. Enforced rules are left out first: the gate
// checks them in code whether or not they are read. Callers pass
// RulesBudget for the part's own budget.
func FitRules(rules []Rule, room int) (loaded, left []Rule) {
	ordered := orderRules(rules)
	out := make([]bool, len(ordered))
	var drop []int
	for i := len(ordered) - 1; i >= 0; i-- {
		if ordered[i].Enforced || ordered[i].Held {
			drop = append(drop, i)
		}
	}
	for i := len(ordered) - 1; i >= 0; i-- {
		if !ordered[i].Enforced && !ordered[i].Held {
			drop = append(drop, i)
		}
	}
	size := RulesBytes(ordered)
	for n := 0; ; n++ {
		over := size
		if n > 0 {
			over += len(rulesOverflow(n))
		}
		if over <= room || n == len(drop) {
			break
		}
		out[drop[n]] = true
		size -= len(ruleLine(ordered[drop[n]]))
	}
	for i, r := range ordered {
		if out[i] {
			left = append(left, r)
		} else {
			loaded = append(loaded, r)
		}
	}
	return loaded, left
}

// RulesBytes is the size of a rules part that loads every one of rules.
func RulesBytes(rules []Rule) int {
	size := len(rulesHeading)
	for _, r := range rules {
		size += len(ruleLine(r))
	}
	return size
}

func orderRules(rules []Rule) []Rule {
	group := func(r Rule) int {
		switch {
		case r.Enforced || r.Held:
			return 0
		case !r.FromPreference:
			return 1
		}
		return 2
	}
	out := slices.Clone(rules)
	slices.SortStableFunc(out, func(a, b Rule) int {
		if c := cmp.Compare(group(a), group(b)); c != 0 {
			return c
		}
		c := a.SaidAt.Compare(b.SaidAt)
		if group(a) != 0 {
			c = -c
		}
		if c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func rulesPart(loaded []Rule, left int) string {
	var b strings.Builder
	b.WriteString(rulesHeading)
	for _, r := range loaded {
		b.WriteString(ruleLine(r))
	}
	if left > 0 {
		b.WriteString(rulesOverflow(left))
	}
	return b.String()
}

func rulesOverflow(n int) string {
	return fmt.Sprintf("- %d more rules are not loaded here; they still apply. Ask the member to merge some in Settings → Rules.\n", n)
}

func ruleLine(r Rule) string {
	return "- " + strings.Join(ruleFields(r, true), " · ") + pathField(r) + "\n"
}

// ruleFields are a rule line's fields; a delta's rule line has no said date.
func ruleFields(r Rule, said bool) []string {
	effect := "judged"
	if r.Enforced || r.Held {
		effect = "enforced"
	}
	words := fmt.Sprintf("%q", r.Words)
	if r.Held {
		words = "Restriction kept"
	}
	fields := []string{effect, words, scope(r.Workspace)}
	if said {
		fields = append(fields, "said "+day(r.SaidAt))
	}
	if !r.UntilAt.IsZero() {
		fields = append(fields, "until "+day(r.UntilAt))
	} else if r.UntilEvent != nil {
		fields = append(fields, "until "+r.UntilEvent.String())
	}
	if r.Reason != "" && r.ReasonBy == memstore.ByPerson && !r.Held {
		fields = append(fields, fmt.Sprintf("because %q", r.Reason))
	}
	return fields
}

func pathField(r Rule) string {
	if r.Path == "" {
		return ""
	}
	return " · " + r.Path
}

func scope(ws domain.WorkspaceID) string {
	if ws == "" {
		return "all workspaces"
	}
	return "workspace " + string(ws)
}

func renderAuthority(a Authority) string {
	grants := slices.SortedFunc(slices.Values(a.Grants), func(x, y Grant) int { return cmp.Compare(x.Workspace, y.Workspace) })
	shown := min(len(grants), maxGrantLines)
	for {
		text := authorityText(a, grants, shown)
		if len(text) <= AuthorityBudget || shown == 0 {
			return text
		}
		shown--
	}
}

func authorityText(a Authority, grants []Grant, shown int) string {
	var b strings.Builder
	b.WriteString(authorityHeading)
	if !a.PausedSince.IsZero() {
		b.WriteString("- Paused since " + stamp(a.PausedSince) + ": nothing passes without a card.\n")
	}
	for _, g := range grants[:shown] {
		until := ""
		if !g.Until.IsZero() {
			until = " until " + stamp(g.Until)
		}
		fmt.Fprintf(&b, "- %s: grant v%d holds %s%s; every other change shows a card.\n", g.Workspace, g.Version, strings.Join(g.Capabilities, ", "), until)
	}
	if n := len(grants) - shown; n > 0 {
		fmt.Fprintf(&b, "- %d more workspaces with a grant: see Settings → Assistant\n", n)
	}
	b.WriteString("- Every other workspace: no grant; every change shows a card.\n")
	auto := "off"
	if a.AutoApproval {
		auto = "on"
	}
	fmt.Fprintf(&b, "- %d approval rules pass matching cards without asking. Auto-approval: %s.\n", a.ApprovalRules, auto)
	if a.WakeTurns {
		b.WriteString("- Wake turns prepare picks only; nothing is done alone.\n")
	}
	return b.String()
}

// renderIndex lists what fits in room bytes and counts the rest.
func renderIndex(in Input, room int) (string, int) {
	entries := indexed(in)
	var b strings.Builder
	b.WriteString(indexHeading)
	listed := 0
	for i, e := range entries {
		line := entryLine(e)
		rest := len(entries) - i - 1
		need := b.Len() + len(line)
		if rest > 0 {
			need += len(indexOverflow(rest))
		}
		if need > room {
			break
		}
		b.WriteString(line)
		listed++
	}
	if n := len(entries) - listed; n > 0 {
		b.WriteString(indexOverflow(n))
	}
	return b.String(), len(entries)
}

func indexOverflow(n int) string {
	return fmt.Sprintf("- %d more entries: search them with cloudfield_my_memory_search.\n", n)
}

// indexed are the entries part 3 names, in its order.
func indexed(in Input) []memstore.Entry {
	var out []memstore.Entry
	for _, e := range in.Entries {
		if Listed(e, in.Workspaces) {
			out = append(out, e)
		}
	}
	uses := func(e memstore.Entry) int {
		if in.BuiltAt.Sub(e.LastUsedAt) > useWindow {
			return 0
		}
		return e.UseCount
	}
	slices.SortFunc(out, func(a, b memstore.Entry) int {
		if c := cmp.Compare(uses(b), uses(a)); c != 0 {
			return c
		}
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// Listed says whether the index names e: an active entry outside rules/
// and private/, scoped to no workspace or to one the member belongs to.
func Listed(e memstore.Entry, workspaces []domain.WorkspaceID) bool {
	return e.State == memstore.StateActive && indexKind(e, workspaces)
}

// reaches holds for a rule on every workspace or on one the member
// belongs to now; the enforced gate keeps applying either way.
func reaches(r Rule, workspaces []domain.WorkspaceID) bool {
	return r.Workspace == "" || slices.Contains(workspaces, r.Workspace)
}

func indexKind(e memstore.Entry, workspaces []domain.WorkspaceID) bool {
	return e.Kind != memstore.KindRule && e.Kind != memstore.KindPrivate &&
		(e.WorkspaceID == "" || slices.Contains(workspaces, e.WorkspaceID))
}

func entryLine(e memstore.Entry) string {
	return "- " + EntryName(e) + " (" + day(e.UpdatedAt) + ")\n"
}

// EntryName is how MEMORY.md and the delta name an entry: path and title
// when the person or the server wrote its latest version, else its folder
// and id, so no model text reads as an instruction.
func EntryName(e memstore.Entry) string {
	if !PersonOrServer(e) {
		return e.Kind.Folder() + "/" + e.ID
	}
	return e.Path() + " · " + title(e)
}

// PersonOrServer says whether the latest version of e was written by the
// person or the server.
func PersonOrServer(e memstore.Entry) bool {
	return e.WrittenBy == memstore.ByPerson || e.WrittenBy == memstore.ByServer
}

// ListedTitle is the title MEMORY.md's index shows for e, empty when it
// shows none.
func ListedTitle(e memstore.Entry, workspaces []domain.WorkspaceID) string {
	if !Listed(e, workspaces) || !PersonOrServer(e) {
		return ""
	}
	if t := title(e); t != e.Path() {
		return t
	}
	return ""
}

// title is the entry's first Markdown heading, else its path.
func title(e memstore.Entry) string {
	for line := range strings.Lines(e.Body) {
		line = strings.TrimSpace(line)
		text := strings.TrimLeft(line, "#")
		if n := len(line) - len(text); n >= 1 && n <= 6 && strings.HasPrefix(text, " ") {
			if t := strings.TrimSpace(text); t != "" {
				return t
			}
		}
	}
	return e.Path()
}

func ids(rules []Rule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.ID)
	}
	return out
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }
func day(t time.Time) string   { return t.UTC().Format(time.DateOnly) }
