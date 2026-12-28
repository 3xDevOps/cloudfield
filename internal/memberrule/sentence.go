package memberrule

import (
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Scope is where and until when a rule applies, as stored.
type Scope struct {
	Workspace  string
	WorkID     string
	UntilAt    *time.Time
	UntilEvent string
}

// Names are the display names of the workspaces and sessions a sentence
// names; an id with no name is shown as the id.
type Names struct {
	Workspaces map[string]string
	Sessions   map[string]string
}

func (n Names) workspace(id string) string { return orID(n.Workspaces, id) }
func (n Names) session(id string) string   { return orID(n.Sessions, id) }

func orID(names map[string]string, id string) string {
	if name := names[id]; name != "" {
		return name
	}
	return id
}

var actions = map[string]string{
	"answer.questions":   "answer your sessions' questions",
	"answer.permissions": "answer tool permission requests",
	"act.message":        "message sessions or post in rooms",
	"act.launch":         "launch or relaunch sessions",
	"act.steer":          "switch a session's mode",
	"act.close":          "stop, close or archive sessions",
	"act.pr_create":      "open pull requests",
	"merge.when":         "merge pull requests",
}

// Sentence is the server's statement of what an enforced rule makes the
// Assistant ask, written from the predicate and the stored scope alone. A
// judged rule (nil predicate) has none.
func Sentence(p *protocol.MemberRulePredicate, s Scope, n Names) string {
	if p == nil {
		return ""
	}
	action, ok := actions[p.Capability]
	if !ok {
		action = "act on sessions"
	}
	parts := []string{"I ask you first before I " + action}
	switch {
	case s.WorkID != "":
		parts = append(parts, "on "+n.session(s.WorkID)+" and its subsessions")
	case s.Workspace != "":
		parts = append(parts, "in "+n.workspace(s.Workspace))
	default:
		parts = append(parts, "in every workspace")
	}
	if p.Repo != "" {
		parts = append(parts, "that touch "+n.workspace(p.Repo))
	}
	if p.Branch != "" {
		parts = append(parts, "on branch "+p.Branch+" (the session's branch or the one it merges into)")
	}
	if len(p.PathGlob) > 0 {
		globs := make([]string, len(p.PathGlob))
		for i, g := range p.PathGlob {
			globs[i] = "`" + g + "`"
		}
		parts = append(parts, "whose changes touch "+strings.Join(globs, " or "))
	}
	out := strings.Join(parts, " ")
	if end := untilText(s, n); end != "" {
		out += ", " + end
	}
	return out + "."
}

// EndDate is how a rule's end reads: a date for a rule that lasts through
// a day, else the time in UTC.
func EndDate(t time.Time) string {
	t = t.UTC()
	if t.Hour() == 0 && t.Minute() == 0 {
		return t.AddDate(0, 0, -1).Format("Mon 2 Jan")
	}
	return t.Format("Mon 2 Jan 15:04") + " UTC"
}

func untilText(s Scope, n Names) string {
	if s.UntilAt != nil {
		return "until " + EndDate(*s.UntilAt)
	}
	kind, session, ok := strings.Cut(s.UntilEvent, ":")
	if !ok {
		return ""
	}
	switch kind {
	case protocol.MemberRuleUntilSessionEnded:
		return "until " + n.session(session) + " ends"
	case protocol.MemberRuleUntilSessionMerged:
		return "until " + n.session(session) + "'s work is merged"
	}
	return ""
}
