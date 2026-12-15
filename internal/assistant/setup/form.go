// Package setup writes the Assistant's setup questions: the form a member
// answers once when the assistant-carry-answers option is on, the levels
// it offers, and the rules its third question writes.
package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/memberrule"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscan"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// FormVersion is the version of the questions this server offers.
const FormVersion = 1

// The levels, from the least the Assistant does alone to the most.
const (
	LevelAsk     = "ask_everything"
	LevelRoutine = "answer_routine"
	LevelMoving  = "keep_moving"
	LevelCarry   = "carry"
)

// DefaultLevel applies when the form is first shown and stays until the
// member saves another.
const DefaultLevel = LevelCarry

var levelOrder = []string{LevelAsk, LevelRoutine, LevelMoving, LevelCarry}

// LevelNames are the names a person reads for each level.
var LevelNames = map[string]string{
	LevelCarry:   "Carry it end to end",
	LevelMoving:  "Keep work moving",
	LevelRoutine: "Answer the routine",
	LevelAsk:     "Ask me everything",
}

// Rank orders levels; an unknown level is -1.
func Rank(level string) int { return slices.Index(levelOrder, level) }

// Chip is one ready-made answer to the third question. A chip with globs
// is checked against each session's changed files; one without is judged.
type Chip struct {
	ID    string
	Label string
	Words string
	Globs []string
}

// TypedKey is the rule key of the member's own line.
const TypedKey = "typed"

// TypedMax is the most characters the member's own line may hold.
const TypedMax = 500

// Chips are the third question's chips, in the order shown.
var Chips = []Chip{
	{ID: "migrations", Label: "Database migrations", Words: "Ask me first about database migrations", Globs: []string{"**/migrations/**"}},
	{ID: "dependencies", Label: "Dependency upgrades", Words: "Ask me first about dependency upgrades", Globs: []string{
		"**/go.mod", "**/package.json", "**/*.lock", "**/package-lock.json", "**/pnpm-lock.yaml",
		"**/requirements*.txt", "**/pyproject.toml", "**/Cargo.toml"}},
	{ID: "ci", Label: "CI changes", Words: "Ask me first about CI changes", Globs: []string{
		".github/workflows/**", ".gitlab-ci.yml", ".circleci/**", ".buildkite/**", "Jenkinsfile", "azure-pipelines.yml"}},
	{ID: "public_api", Label: "Public API changes", Words: "Ask me first about public API changes"},
}

func chip(id string) (Chip, bool) {
	i := slices.IndexFunc(Chips, func(c Chip) bool { return c.ID == id })
	if i < 0 {
		return Chip{}, false
	}
	return Chips[i], true
}

// WorkspaceCap is a workspace the member works in whose team caps the
// Assistant below the top level.
type WorkspaceCap struct {
	Workspace string
	Level     string
	By        string
	At        time.Time
	Admins    []string
}

// Facts are what the form is written from.
type Facts struct {
	// Steps are the steps switched on, step 1 being carried answers.
	Steps []int
	// Workspaces is how many workspaces the member works in; Caps those of
	// them with a cap.
	Workspaces int
	Caps       []WorkspaceCap
	// AnswersPerDay is the daily answer limit for each session's work; 0
	// leaves its summary line out.
	AnswersPerDay int
	// PreSetupLive counts the member's live sessions started before setup.
	PreSetupLive int
	// NoRules leaves the third question out: no rule would be checked.
	NoRules bool
	// RulesReadOnly shows the third question as it is: rules are checked
	// but the server takes no new ones.
	RulesReadOnly bool
}

// Build writes the form for f. Offer, Prefill, LevelVersion, Record and
// AssistantOff are the caller's.
func Build(f Facts) protocol.SetupForm {
	form := protocol.SetupForm{
		FormVersion: FormVersion,
		Opening:     opening(f.Steps),
		Questions:   []protocol.SetupQuestion{levelQuestion(f)},
		Summary:     SummaryLines(f),
		Steps:       slices.Clone(f.Steps),
	}
	if !f.NoRules {
		form.Questions = append(form.Questions, askFirstQuestion(f.RulesReadOnly))
	}
	if form.Steps == nil {
		form.Steps = []int{}
	}
	form.Digest = Digest(form)
	return form
}

// Digest is the digest of what the form shows; a save against another
// digest writes nothing.
func Digest(f protocol.SetupForm) string {
	b, _ := json.Marshal(struct {
		V int
		O []string
		Q []protocol.SetupQuestion
		S []protocol.SetupLine
		T []int
	}{f.FormVersion, f.Opening, f.Questions, f.Summary, f.Steps})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Wording is the record's copy of the server's words the form showed.
func Wording(f protocol.SetupForm) []byte {
	b, _ := json.Marshal(struct {
		Opening   []string                 `json:"opening"`
		Questions []protocol.SetupQuestion `json:"questions"`
	}{f.Opening, f.Questions})
	return b
}

func on(steps []int, step int) bool { return slices.Contains(steps, step) }

func opening(steps []int) []string {
	if !on(steps, 1) {
		return []string{}
	}
	return []string{"I answer your sessions' routine questions and allow or deny a tool's one-time permission, then tell you what I did. " +
		"I always bring you anything your users will see, anything that can't be undone, new spending, and work that is stuck. " +
		"Teammates' work, sign-ins and access stay with you."}
}

func levelQuestion(f Facts) protocol.SetupQuestion {
	lines := map[string]string{
		LevelCarry:   "Answer routine questions now. Keep work moving, open pull requests and close finished sessions as each is switched on here.",
		LevelMoving:  "Answer routine questions now. Message, relaunch and open pull requests once that is switched on here.",
		LevelRoutine: "Answer your sessions' questions when a listed option fits; allow or deny a tool's permission once.",
		LevelAsk:     "Answer nothing myself. I prepare a pick for each question and bring it to you.",
	}
	q := protocol.SetupQuestion{ID: "q2", Kind: "level", Text: "How much should I do without asking?",
		Note: "When more is switched on here, I ask you once before I use it, the first time it would matter."}
	allowed := ""
	for _, l := range slices.Backward(levelOrder) {
		if c := optionCap(f, l); allowed == "" && (c == nil || !c.Disabled) {
			allowed = l
		}
	}
	for _, l := range slices.Backward(levelOrder) {
		o := protocol.SetupOption{ID: l, Label: LevelNames[l], Line: lines[l], Cap: optionCap(f, l)}
		switch {
		case o.Cap != nil && o.Cap.Disabled:
			// Still a choice: it is saved, and capped where the team's limit applies.
			o.Tag = "Team limit: " + LevelNames[allowed]
		case l == DefaultLevel:
			o.Tag = "Default"
		}
		q.Options = append(q.Options, o)
	}
	return q
}

func askFirstQuestion(readOnly bool) protocol.SetupQuestion {
	q := protocol.SetupQuestion{ID: "q3", Kind: "ask_first", Text: "Anything I should always ask you about first?", Tag: "Optional",
		Note:     "Migrations, dependencies and CI are checked against each session's changed files. Anything else I judge from what I read, and I can miss it.",
		Optional: true, Typed: true, Placeholder: "Something else, in your words"}
	if readOnly {
		q.ReadOnly, q.Note = true, "The Assistant's memory is off on this server, so these answers stay as they are."
	}
	for _, c := range Chips {
		q.Options = append(q.Options, protocol.SetupOption{ID: c.ID, Label: c.Label})
	}
	return q
}

// optionCap is the cap below level in the member's workspaces, nil when
// none caps it.
// capShown and capNameMax bound the names a cap writes into the form, so
// its stored wording stays small on a team of any size.
const (
	capShown   = 3
	capNameMax = 64
)

func capName(name string) string {
	if r := []rune(name); len(r) > capNameMax {
		return string(r[:capNameMax-1]) + "…"
	}
	return name
}

// capNames lists up to capShown names, then how many more there are.
func capNames(names []string) []string {
	out := make([]string, 0, min(len(names), capShown+1))
	for _, n := range names[:min(len(names), capShown)] {
		out = append(out, capName(n))
	}
	if more := len(names) - capShown; more > 0 {
		out = append(out, fmt.Sprintf("%d more", more))
	}
	return out
}

func joinNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func optionCap(f Facts, level string) *protocol.SetupCap {
	type group struct {
		level, by  string
		at         time.Time
		workspaces []string
	}
	var (
		groups     []*group
		workspaces []string
		admins     []string
	)
	for _, c := range f.Caps {
		if Rank(c.Level) >= Rank(level) {
			continue
		}
		workspaces = append(workspaces, c.Workspace)
		for _, a := range c.Admins {
			if !slices.Contains(admins, a) {
				admins = append(admins, a)
			}
		}
		i := slices.IndexFunc(groups, func(g *group) bool { return g.level == c.Level && g.by == c.By && g.at.Equal(c.At) })
		if i < 0 {
			groups = append(groups, &group{level: c.Level, by: c.By, at: c.At})
			i = len(groups) - 1
		}
		groups[i].workspaces = append(groups[i].workspaces, c.Workspace)
	}
	if len(groups) == 0 {
		return nil
	}
	c := &protocol.SetupCap{Disabled: f.Workspaces > 0 && len(workspaces) >= f.Workspaces,
		Workspaces: capNames(workspaces), Admins: capNames(admins)}
	var parts []string
	for _, g := range groups[:min(len(groups), capShown)] {
		part := fmt.Sprintf("up to %s in %s", LevelNames[g.level], joinNames(capNames(g.workspaces)))
		if c.Disabled {
			part += fmt.Sprintf(" (set by %s, %s)", capName(g.by), g.at.UTC().Format("2 Jan 2006"))
		}
		parts = append(parts, part)
	}
	if len(groups) > capShown {
		more := 0
		for _, g := range groups[capShown:] {
			more += len(g.workspaces)
		}
		parts = append(parts, fmt.Sprintf("less in %d more workspaces", more))
	}
	if c.Disabled {
		c.Reason = "Your team allows " + strings.Join(parts, "; ") + "."
	} else {
		c.Reason = "Your team allows " + strings.Join(parts, "; ") + "; I work at that there."
	}
	c.Request = fmt.Sprintf("Please let Assistants work at %s in %s (workspace settings → Assistants).", LevelNames[level], joinNames(capNames(workspaces)))
	return c
}

// Disabled reports whether level is above the team's limit in every
// workspace the member works in, so it is capped wherever it applies.
func Disabled(f protocol.SetupForm, level string) bool {
	for _, q := range f.Questions {
		for _, o := range q.Options {
			if q.Kind == "level" && o.ID == level {
				return o.Cap != nil && o.Cap.Disabled
			}
		}
	}
	return false
}

// Level is the level change a save applies: it accepts exactly the steps
// switched on now, so a step switched on later is in neither list.
func Level(level string, base int, steps []int, source, ref string) store.SetupLevel {
	return store.SetupLevel{Level: level, BaseVersion: base, Source: source, SourceRef: ref,
		Words:   "How much should I do without asking? " + LevelNames[level],
		StepsOn: slices.Clone(steps), Accept: slices.Clone(steps)}
}

// Rules checks a's chips and typed line and returns the rules they write.
func Rules(a protocol.SetupAnswers) ([]store.SetupRule, error) {
	if Rank(a.Level) < 0 {
		return nil, fmt.Errorf("unknown option %s for question q2", a.Level)
	}
	rules := []store.SetupRule{}
	for _, id := range a.Chips {
		c, ok := chip(id)
		if !ok {
			return nil, fmt.Errorf("unknown option %s for question q3", id)
		}
		if slices.ContainsFunc(rules, func(r store.SetupRule) bool { return r.Key == id }) {
			continue
		}
		if len(c.Globs) > 0 {
			if err := memberrule.Validate(protocol.MemberRulePredicate{PathGlob: c.Globs}); err != nil {
				return nil, fmt.Errorf("chip %s: %w", c.ID, err)
			}
		}
		rules = append(rules, store.SetupRule{Key: c.ID, Words: c.Words, SourceRef: fmt.Sprintf("setup:v%d:q3:%s", FormVersion, c.ID), PathGlobs: c.Globs})
	}
	if a.Typed != "" {
		typed := strings.TrimSpace(a.Typed)
		if n := utf8.RuneCountInString(typed); n < 1 || n > TypedMax {
			return nil, fmt.Errorf("the typed line must be 1 to %d characters", TypedMax)
		}
		if hits := secretscan.Scan("", []byte(typed)); len(hits) > 0 {
			return nil, fmt.Errorf("the typed line looks like a secret (gitleaks rule %s); rules never hold credentials", hits[0].Kind)
		}
		rules = append(rules, store.SetupRule{Key: TypedKey, Words: typed, SourceRef: fmt.Sprintf("setup:v%d:q3:typed", FormVersion)})
	}
	return rules, nil
}

// AgentsMax bounds the agents the form checks for carried sessions.
const AgentsMax = 5

// OrdinaryLine says why sessions with the agent called name start as
// ordinary sessions: r with its detail, or err when the check failed.
func OrdinaryLine(agent, name string, r reason.Reason, detail string, err error) protocol.SetupAgentLine {
	if err != nil {
		return protocol.SetupAgentLine{Agent: agent,
			Line: fmt.Sprintf("Could not check whether sessions with %s start as carried sessions: %v", name, err)}
	}
	return protocol.SetupAgentLine{Agent: agent, Reason: string(r), Detail: detail,
		Line: fmt.Sprintf("Sessions with %s start as ordinary sessions, with your GitHub login: %s.", name, r.Words())}
}
