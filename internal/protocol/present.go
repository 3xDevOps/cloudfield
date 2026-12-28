package protocol

import "encoding/json"

// MethodAssistantPresent is offered only on the Assistant's tool socket: no
// person client, connector or session can call it.
const MethodAssistantPresent = "assistant.present"

const PresentVersion = 1

// PresentTool is the tool that shows the member a screen. MCPServer is the
// MCP server name a harness config points at.
const (
	PresentTool = "cloudfield_present"
	MCPServer   = "cloudfield"
)

const (
	PresentRecommend = "recommend"
	PresentDecide    = "decide"
	PresentOrder     = "order"
	PresentRule      = "rule"
	PresentOpen      = "open"
)

// States of a request. Withdrawn, closed and dismissed are reached after a
// request was stored; a request is never sent in them.
const (
	PresentShown     = "shown"
	PresentParked    = "parked"
	PresentRefused   = "refused"
	PresentWithdrawn = "withdrawn"
	PresentClosed    = "closed"
	PresentDismissed = "dismissed"
)

const (
	PresentMaxKeyBytes    = 128
	PresentMaxReasonBytes = 512
	PresentMaxBodyBytes   = 16 << 10
	PresentMaxPerHour     = 20
)

// PresentMaxOrderItems is how many questions one order lists;
// PresentMaxLabelBytes bounds an open button's label.
const (
	PresentMaxOrderItems = 8
	PresentMaxLabelBytes = 64
)

// Limit names a refusal can carry.
const (
	PresentLimitPerHour    = "per_hour"
	PresentLimitOrderItems = "order_items"
	PresentLimitLabelBytes = "label_bytes"
)

// PresentNone is the option a recommend names to recommend none of them.
const PresentNone = "none"

// PresentParams is the one request the Assistant sends to show the person a
// screen. Audience, priority and allowed actions are derived by the server;
// a request naming any field not listed here is refused.
type PresentParams struct {
	V       int             `json:"v"`
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	Subject PresentSubject  `json:"subject"`
	Reason  string          `json:"reason"`
	Body    json.RawMessage `json:"body"`
}

// PresentSubject is what the screen is about. Questions and pull requests
// are named in the body.
type PresentSubject struct {
	Workspace string `json:"workspace"`
	Run       string `json:"run,omitempty"`
}

type PresentResult struct {
	RequestID string             `json:"request_id"`
	State     string             `json:"state"`
	Reason    string             `json:"reason,omitempty"`
	Limit     string             `json:"limit,omitempty"`
	Rule      *PresentRuleResult `json:"rule,omitempty"`
}

// PresentRuleBody is the body of a rule request: the person's exact words,
// and the predicate the server enforces when it can type one. Nearest is
// only offered when Predicate is absent.
type PresentRuleBody struct {
	Words     string               `json:"words"`
	Reason    *PresentRuleReason   `json:"reason,omitempty"`
	Direction string               `json:"direction,omitempty"`
	Predicate *MemberRulePredicate `json:"predicate,omitempty"`
	Nearest   *MemberRulePredicate `json:"nearest,omitempty"`
	Scope     MemberRuleScope      `json:"scope"`
	Until     *MemberRuleUntil     `json:"until,omitempty"`
}

// PresentRuleReason is why the rule was asked for: a quote of the same
// message or a summary; exactly one is set.
type PresentRuleReason struct {
	Quote   string `json:"quote,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// PresentRuleResult is what the rule saver decided. State is shown (saved),
// parked (waits for the person's Save rule; from the saver, Reason is its
// ParkedBy value) or refused (Reason says why).
type PresentRuleResult struct {
	State       string `json:"state"`
	RuleID      string `json:"rule_id,omitempty"`
	Enforcement string `json:"enforcement,omitempty"`
	Sentence    string `json:"sentence,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// PresentRecommendBody recommends Option, an option id or PresentNone, on
// a session's question at Version.
type PresentRecommendBody struct {
	Question string `json:"question"`
	Version  int    `json:"version"`
	Option   string `json:"option"`
}

// PresentOrderBody lists open questions in the order to answer them.
type PresentOrderBody struct {
	Items []PresentOrderItem `json:"items"`
}

type PresentOrderItem struct {
	Question string `json:"question"`
	Version  int    `json:"version"`
	Line     string `json:"line"`
}

// PresentOpenBody is a button that opens Target. An empty Label leaves the
// app its own label for the target.
type PresentOpenBody struct {
	Target PresentTarget `json:"target"`
	Label  string        `json:"label,omitempty"`
}

// PresentTarget is the closed list of places a button opens: a session in
// one of its views, its pull request, a page of the app, or a question.
type PresentTarget struct {
	Kind      string `json:"kind"`
	Run       string `json:"run,omitempty"`
	View      string `json:"view,omitempty"`
	Page      string `json:"page,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Question  string `json:"question,omitempty"`
}

// Kinds of PresentTarget.
const (
	TargetSession  = "session"
	TargetPR       = "pr"
	TargetPage     = "page"
	TargetQuestion = "question"
)

// PresentViews are the session views a target opens; PresentPages the
// pages.
var (
	PresentViews = []string{"session", "trace", "terminal", "changes", "files", "browser"}
	PresentPages = []string{"needs-you", "memory", "settings", "insights", "templates", "workspace"}
)

// ScreenKind values of a screen item drawn in M1.
const (
	ScreenRuleKind   = "rule"
	ScreenMemoryKind = "memory"
)

// Screen is the payload of a screen conversation item: a screen the app
// draws from server records. A later item with the same RequestID replaces
// the state shown. Reason is the Assistant's words; Refusal is the server's.
type Screen struct {
	RequestID   string        `json:"request_id,omitempty"`
	Kind        string        `json:"kind"`
	State       string        `json:"state"`
	WorkspaceID string        `json:"workspace_id"`
	Reason      string        `json:"reason,omitempty"`
	Refusal     string        `json:"refusal,omitempty"`
	RuleID      string        `json:"rule_id,omitempty"`
	Rule        *ScreenRule   `json:"rule,omitempty"`
	Memory      *ScreenMemory `json:"memory,omitempty"`
	// QuestionIDs are the questions of a recommend (one) or an order, Lines
	// the order's line for each, Option the option recommended and Version
	// the question's version it was recommended at.
	QuestionIDs []string `json:"question_ids,omitempty"`
	Lines       []string `json:"lines,omitempty"`
	Option      string   `json:"option,omitempty"`
	Version     int      `json:"version,omitempty"`
	// Target is what an open button opens, Label its label, and URL the
	// pull request link the server read for a pr target.
	Target *PresentTarget `json:"target,omitempty"`
	Label  string         `json:"label,omitempty"`
	URL    string         `json:"url,omitempty"`
	// Replaces marks an item that replaces the state an earlier item with
	// the same RequestID showed.
	Replaces bool `json:"replaces,omitempty"`
}

// ScreenRule is what the rule chip shows: a saved rule's words and the
// server's sentence. A parked request's chip carries only the context
// level that parked it and why; its words, reason and sentence are read
// with MethodMemberRulesRequest.
type ScreenRule struct {
	Words       string `json:"words,omitempty"`
	Sentence    string `json:"sentence,omitempty"`
	Enforcement string `json:"enforcement,omitempty"`
	Level       string `json:"level,omitempty"`
	// ParkedBy is why a parked request waits for Save rule: ParkedByLevel
	// (Level says what the conversation read), ParkedByTemporary or
	// ParkedByMemoryOff.
	ParkedBy string `json:"parked_by,omitempty"`
}

// Why a rule request is parked.
const (
	ParkedByLevel     = "level"
	ParkedByTemporary = "temporary"
	ParkedByMemoryOff = "memory_off"
)

// ScreenMemory is one memory write or retire by the Assistant. Undo names
// EntryID and Version, never the path alone.
type ScreenMemory struct {
	EntryID string `json:"entry_id"`
	Path    string `json:"path"`
	Version int    `json:"version"`
	State   string `json:"state"`
}
