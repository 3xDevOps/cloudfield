package protocol

import (
	"encoding/json"
	"time"
)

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

// AssistantAskedBy names what made a call that would have passed a card.
type AssistantAskedBy struct {
	RuleID string `json:"rule_id,omitempty"`
	// Overflow is a judged rule left out of what the Assistant loads, which
	// holds every call in its scope.
	Overflow bool `json:"overflow,omitempty"`
	// Error is why the member's rules, or the session's changed files a path
	// rule needs, could not be read.
	Error string `json:"error,omitempty"`
	// PathRead marks Error as the changed files' read.
	PathRead bool `json:"path_read,omitempty"`
	// Words and Held are filled from the rule when the card is served.
	Words string `json:"words,omitempty"`
	Held  bool   `json:"held,omitempty"`
}

// The Rules page's methods act on the caller's own rules only. Neither the
// Assistant nor a connector may call them.
const (
	MethodMemberRulesList     = "assistant.memory.rules.list"
	MethodMemberRulesRead     = "assistant.memory.rules.read"
	MethodMemberRulesAdd      = "assistant.memory.rules.add"
	MethodMemberRulesEdit     = "assistant.memory.rules.edit"
	MethodMemberRulesSetState = "assistant.memory.rules.set_state"
	MethodMemberRulesUndo     = "assistant.memory.rules.undo"
	MethodMemberRulesLiftHold = "assistant.memory.rules.lift_hold"
	MethodMemberRulesRemove   = "assistant.memory.rules.remove"
)

// MemberRule is one of the member's rules as the Rules page shows it. A
// held rule has no words: it is a restriction kept after its words were
// forgotten.
type MemberRule struct {
	ID            string                `json:"id"`
	Words         string                `json:"words,omitempty"`
	Sentence      string                `json:"sentence,omitempty"`
	Enforcement   string                `json:"enforcement"`
	Predicate     *MemberRulePredicate  `json:"predicate,omitempty"`
	Scope         MemberRuleScope       `json:"scope"`
	UntilAt       *time.Time            `json:"until_at,omitempty"`
	UntilEvent    *MemberRuleUntilEvent `json:"until_event,omitempty"`
	SaidAt        time.Time             `json:"said_at"`
	Reason        string                `json:"reason,omitempty"`
	ReasonBy      string                `json:"reason_by,omitempty"`
	Source        string                `json:"source"`
	State         string                `json:"state"`
	EndedReason   string                `json:"ended_reason,omitempty"`
	Held          bool                  `json:"held,omitempty"`
	Lapsed        bool                  `json:"lapsed,omitempty"`
	Supersedes    string                `json:"supersedes,omitempty"`
	AppliedCount  int                   `json:"applied_count"`
	LastAppliedAt *time.Time            `json:"last_applied_at,omitempty"`
	CreatedAt     time.Time             `json:"created_at"`
	ChangedAt     time.Time             `json:"changed_at"`
}

type MemberRuleEvent struct {
	Kind   string    `json:"kind"`
	At     time.Time `json:"at"`
	Via    string    `json:"via"`
	Device string    `json:"device,omitempty"`
}

type RulesListParams struct {
	// View is active (the default), ended or all.
	View        string `json:"view,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// RulesBudget is how much of the rules part of MEMORY.md the member's
// rules fill; LeftIDs are the rules it leaves out.
type RulesBudget struct {
	Bytes   int      `json:"bytes"`
	Limit   int      `json:"limit"`
	LeftIDs []string `json:"left_ids"`
}

type RulesListResult struct {
	Rules  []MemberRule `json:"rules"`
	Budget RulesBudget  `json:"budget"`
}

type MemberRuleIDParams struct {
	ID string `json:"id"`
}

type RulesReadResult struct {
	Rule MemberRule `json:"rule"`
	// Chain is every rule this one replaced by Edit and every rule that
	// replaced it, oldest first.
	Chain  []MemberRule      `json:"chain"`
	Events []MemberRuleEvent `json:"events"`
}

// RulesAddParams adds a judged narrowing from the words a person typed.
type RulesAddParams struct {
	RequestID   string           `json:"request_id,omitempty"`
	PayloadHash string           `json:"payload_hash,omitempty"`
	Words       string           `json:"words,omitempty"`
	Reason      string           `json:"reason,omitempty"`
	Scope       *MemberRuleScope `json:"scope,omitempty"`
	Until       *MemberRuleUntil `json:"until,omitempty"`
	Merges      []string         `json:"merges,omitempty"`
}

// RulesEditParams replaces a rule's words, reason, end or scope. A null
// until clears the end and a null scope is every workspace; an absent one
// keeps the rule's. The predicate is kept unless Judged drops it.
type RulesEditParams struct {
	ID                string          `json:"id"`
	ExpectedChangedAt time.Time       `json:"expected_changed_at"`
	Words             *string         `json:"words,omitempty"`
	Reason            *string         `json:"reason,omitempty"`
	Until             json.RawMessage `json:"until,omitempty"`
	Scope             json.RawMessage `json:"scope,omitempty"`
	NearestOf         string          `json:"nearest_of,omitempty"`
	Judged            bool            `json:"judged,omitempty"`
}

type RulesSetStateParams struct {
	ID                string    `json:"id"`
	ExpectedChangedAt time.Time `json:"expected_changed_at"`
	State             string    `json:"state"`
}

type RulesUndoResult struct {
	Rule     MemberRule  `json:"rule"`
	Restored *MemberRule `json:"restored,omitempty"`
}
