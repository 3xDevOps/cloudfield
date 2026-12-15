package protocol

// MemberRulePredicate is the typed part of an enforced rule: the facts of a
// call the server can check. Every field it names must hold for a call to
// match; an empty predicate matches every call in the rule's scope.
type MemberRulePredicate struct {
	Capability string   `json:"capability,omitempty"`
	Repo       string   `json:"repo,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	PathGlob   []string `json:"path_glob,omitempty"`
}

// MemberRuleScope is where a rule applies: one workspace or every one, and
// optionally one session tree, named by its root session.
type MemberRuleScope struct {
	Workspace   string `json:"workspace,omitempty"`
	SessionTree string `json:"session_tree,omitempty"`
}

// MemberRuleUntil ends a rule at a time or when a session ends or its work
// is merged; at most one of the two is set.
type MemberRuleUntil struct {
	At    string                `json:"at,omitempty"`
	Event *MemberRuleUntilEvent `json:"event,omitempty"`
}

type MemberRuleUntilEvent struct {
	Kind    string `json:"kind"`
	Session string `json:"session"`
}

const (
	MemberRuleUntilSessionEnded  = "session_ended"
	MemberRuleUntilSessionMerged = "session_merged"
)

const (
	MemberRuleNarrow = "narrow"
	MemberRuleWiden  = "widen"

	MemberRuleEnforced = "enforced"
	MemberRuleJudged   = "judged"
)
