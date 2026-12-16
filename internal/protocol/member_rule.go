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
	// Line is the card's line naming what made the call wait, written when
	// the card is served.
	Line string `json:"line,omitempty"`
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
	MethodMemberRulesDismiss  = "assistant.memory.rules.dismiss"
	MethodMemberRulesRequest  = "assistant.memory.rules.request"
)

// MemberRule is one of the member's rules as the Rules page shows it. A
// held rule has no words: it is a restriction kept after its words were
// forgotten, shown by its sentence.
type MemberRule struct {
	ID          string `json:"id"`
	Words       string `json:"words"`
	Held        bool   `json:"held"`
	Direction   string `json:"direction"`
	Enforcement string `json:"enforcement"`
	// Sentence is the server's statement of an enforced rule or a hold,
	// written from its predicate.
	Sentence      string `json:"sentence,omitempty"`
	WorkspaceID   string `json:"workspace_id,omitempty"`
	WorkspaceName string `json:"workspace_name,omitempty"`
	// Unreached is set when the rule is scoped to a workspace the member
	// no longer reaches; its name is then left out.
	Unreached bool `json:"unreached,omitempty"`
	// WorkID is a root session: the rule covers that session tree only.
	WorkID   string     `json:"work_id,omitempty"`
	WorkName string     `json:"work_name,omitempty"`
	UntilAt  *time.Time `json:"until_at,omitempty"`
	// UntilEvent is session_ended:<id> or session_merged:<id>.
	UntilEvent    string     `json:"until_event,omitempty"`
	SaidAt        time.Time  `json:"said_at"`
	Source        string     `json:"source"`
	Reason        string     `json:"reason,omitempty"`
	ReasonBy      string     `json:"reason_by,omitempty"`
	AppliedCount  int        `json:"applied_count"`
	LastAppliedAt *time.Time `json:"last_applied_at,omitempty"`
	State         string     `json:"state"`
	EndedReason   string     `json:"ended_reason"`
	// Lapsed is a rule retired because its end passed.
	Lapsed     bool       `json:"lapsed"`
	ReviewedAt *time.Time `json:"reviewed_at,omitempty"`
	// HeldAt is when a held rule's words were forgotten.
	HeldAt         *time.Time `json:"held_at,omitempty"`
	FromPreference bool       `json:"from_preference"`
	KeepsHistory   bool       `json:"keeps_history"`
	// Versions counts the rule's supersede chain, itself included.
	Versions int `json:"versions"`
	// EntryID, EntryVersion and EntryPath name the rule's rules/ entry,
	// which Forget of the rule's words takes; a held rule has none.
	EntryID      string    `json:"entry_id,omitempty"`
	EntryVersion int       `json:"entry_version,omitempty"`
	EntryPath    string    `json:"entry_path,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	ChangedAt    time.Time `json:"changed_at"`
	// Overrides are the ids of the approval rules this enforced narrowing
	// asks before, though they would pass the call.
	Overrides []string `json:"overrides,omitempty"`
	// Waiting is what waits on the member because of this rule.
	Waiting *MemberRuleWaiting `json:"waiting,omitempty"`
}

// MemberRuleWaiting is every call that waits on the member because of one
// rule, and since when the oldest has waited.
type MemberRuleWaiting struct {
	Count    int                     `json:"count"`
	OldestAt time.Time               `json:"oldest_at"`
	Items    []MemberRuleWaitingItem `json:"items"`
}

// MemberRuleWaitingItem is one waiting call; Kind is card, and ID the
// card's.
type MemberRuleWaitingItem struct {
	Kind        string    `json:"kind"`
	ID          string    `json:"id"`
	RunID       string    `json:"run_id,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	Since       time.Time `json:"since"`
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
	// Chain is the rule's supersede chain both ways, oldest first, the rule
	// itself included.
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

// RulesDismissParams dismisses a rule request still waiting for Save rule;
// its words and reason are cleared.
type RulesDismissParams struct {
	RequestID string `json:"request_id"`
}

type RulesDismissResult struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
}

// RulesRequestParams reads a rule request the Assistant raised for the
// caller.
type RulesRequestParams struct {
	RequestID string `json:"request_id"`
}

// RulesRequestResult is a rule request as its chip shows it. Only a request
// waiting for Save rule has words, reason, sentence and the payload hash
// Save rule sends back; a cleared one has none.
type RulesRequestResult struct {
	RequestID   string `json:"request_id"`
	State       string `json:"state"`
	Words       string `json:"words,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Sentence    string `json:"sentence,omitempty"`
	Enforcement string `json:"enforcement,omitempty"`
	PayloadHash string `json:"payload_hash,omitempty"`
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

type MemberRuleResult struct {
	Rule MemberRule `json:"rule"`
}

type RulesUndoResult struct {
	Rule     MemberRule  `json:"rule"`
	Restored *MemberRule `json:"restored,omitempty"`
}
