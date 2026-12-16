// Package agentstatus normalizes native CLI execution and correlated input requests.
package agentstatus

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// State describes execution, independently of outstanding input requests.
type State string

const (
	Working State = "working"
	// Idle retains the existing wire value; it does not imply a human wait.
	Idle State = "waiting"
)

func ParseState(s string) (State, bool) {
	switch State(s) {
	case Working:
		return Working, true
	case Idle:
		return Idle, true
	}
	return "", false
}

const (
	ReasonIdle      = "agent idle"
	ReasonResumed   = "agent resumed"
	ReasonFailed    = "agent failed"
	ReasonCancelled = "turn cancelled"
	// ReasonBackground is a working run's reason while its agent works with
	// no prompt open (web/src/lib/status.ts).
	ReasonBackground = "working in background"
	// ReasonReporterPrefix starts a reason that is a reporter's own text.
	ReasonReporterPrefix = "agent: "
)

// TurnEnd is how the turn an Idle report ends finished.
type TurnEnd string

const (
	TurnDone      TurnEnd = "done"
	TurnFailed    TurnEnd = "failed"
	TurnCancelled TurnEnd = "cancelled"
)

func ParseTurnEnd(s string) (TurnEnd, bool) {
	switch TurnEnd(s) {
	case "", TurnDone, TurnFailed, TurnCancelled:
		return TurnEnd(s), true
	}
	return "", false
}

// legacyReasons are the reasons reporters staged before turn_end and tasks
// existed send for what those now say. A session keeps the reporter it was
// provisioned with across a server upgrade.
var legacyReasons = map[string]TurnEnd{
	ReasonIdle:      TurnDone,
	ReasonFailed:    TurnFailed,
	ReasonCancelled: TurnCancelled,
}

// Legacy is the turn end of an Idle report, or the background tasks of a
// Working one, that reason says in a staged reporter's exact wording.
func Legacy(state State, reason string) (TurnEnd, int) {
	switch state {
	case Idle:
		return legacyReasons[reason], 0
	case Working:
		count, _, _ := strings.Cut(strings.TrimPrefix(reason, ReasonBackground+": "), " ")
		if tasks, err := strconv.Atoi(count); err == nil && tasks > 0 && reason == BackgroundReason(tasks) {
			return "", tasks
		}
	}
	return "", 0
}

// StateReason is the reason the scheduler keeps for a reported state: the one
// turnEnd or tasks decide, or the one a staged reporter's exact wording
// decides (Legacy). A usage-limit report keeps the vendor's message. Any
// other text is the reporter's own and only shown, marked so that no reader
// takes it for a reason the server wrote.
func StateReason(state State, turnEnd TurnEnd, tasks int, usageLimit bool, text string) string {
	if turnEnd == "" && tasks <= 0 {
		turnEnd, tasks = Legacy(state, text)
	}
	switch {
	case state == Idle && turnEnd == TurnDone:
		return ReasonIdle
	case state == Idle && turnEnd == TurnFailed:
		return ReasonFailed
	case state == Idle && turnEnd == TurnCancelled:
		return ReasonCancelled
	case state == Working && tasks > 0:
		return BackgroundReason(tasks)
	case state == Idle && usageLimit && IsUsageLimitMessage(text):
		return text
	case state == "" || text == "":
		return ""
	}
	return ReasonReporterPrefix + text
}

// BackgroundReason is ReasonBackground with ": 1 task" or ": N tasks"
// appended while the agent waits for background tasks.
func BackgroundReason(tasks int) string {
	switch tasks {
	case 0:
		return ReasonBackground
	case 1:
		return ReasonBackground + ": 1 task"
	}
	return fmt.Sprintf("%s: %d tasks", ReasonBackground, tasks)
}

// HeldTask classifies a Claude Code background task by its type: held says
// the agent waits for it, agent that it is one of the agent's own subagents,
// workflows or teammates rather than a tool such as a monitor. A shell, such
// as a dev server, may never end, so nothing waits for it.
func HeldTask(typ string) (held, agent bool) {
	if typ == "local_bash" {
		return false, false
	}
	return true, strings.Contains(typ, "agent") || strings.Contains(typ, "workflow") || strings.Contains(typ, "teammate")
}

// An input-only report preserves the last execution state. SessionID is the
// agent's top-level session, not a subagent's. UsageLimit marks a turn that
// stopped on the account's subscription usage limit; Reason is then the
// agent's own message for it.
//
// A reporter says how a turn ended with TurnEnd and how many background
// tasks it waits for with Tasks; the server turns those into the Reason the
// scheduler reads (StateReason).
type Report struct {
	State        State                   `json:"state,omitempty"`
	Reason       string                  `json:"reason,omitempty"`
	TurnEnd      TurnEnd                 `json:"turn_end,omitempty"`
	Tasks        int                     `json:"tasks,omitempty"`
	InputUpdates []domain.RunInputUpdate `json:"input_updates,omitempty"`
	SessionID    string                  `json:"session_id,omitempty"`
	UsageLimit   bool                    `json:"usage_limit,omitempty"`
	// Tools says the background tasks a Working report waits for are all
	// tools, none of them the agent's own subagents or workflows.
	Tools bool `json:"tools,omitempty"`
	// Subagent marks a subagent's activity: it keeps the run from stalling
	// and says nothing about the main agent's turn.
	Subagent bool `json:"subagent,omitempty"`
	// TurnStart marks a Working report sent as a prompt starts a turn, also
	// one that arrives while the agent already works.
	TurnStart bool `json:"turn_start,omitempty"`
	// PromptTurns says the reporter never sets TurnStart for a turn a mail
	// wake starts (protocol.RunReportParams).
	PromptTurns bool `json:"prompt_turns,omitempty"`
	// StartedAt is when the turn a Working report starts began, when the
	// reporter knows it and the report can arrive after the agent acted.
	StartedAt time.Time `json:"-"`
	// Stop marks the Idle report of a main agent's stop that a hook may
	// hold back, once: not one already continuing for a stop hook.
	Stop bool `json:"stop,omitempty"`
	// LastMessage is the agent's last message of the turn an Idle report
	// ends, for a subsession's parent.
	LastMessage string `json:"-"`
	// SessionEnd marks the Idle report of a session's end. It ends no turn:
	// Esc cuts one off with no stop.
	SessionEnd bool `json:"-"`
	// Interrupted marks the Idle report of a turn that was cut off, which is
	// not forwarded to a subsession's parent.
	Interrupted bool `json:"-"`
}

const ReporterCommand = coordtransport.BinaryPath
const ClaudeSettingsName = "claude-settings.json"

//go:embed claude-settings.json
var ClaudeSettings []byte

const OpenCodePluginName = "opencode-status.js"

//go:embed opencode-status.js
var OpenCodePlugin []byte

const OpenCodeV2PluginName = "opencode-status-v2.js"

//go:embed opencode-status-v2.js
var OpenCodeV2Plugin []byte

type claudeHook struct {
	Event           string `json:"hook_event_name"`
	SessionID       string `json:"session_id"`
	AgentID         string `json:"agent_id"`
	Tool            string `json:"tool_name"`
	ToolUseID       string `json:"tool_use_id"`
	ElicitationID   string `json:"elicitation_id"`
	IsInterrupt     bool   `json:"is_interrupt"`
	StopHookActive  bool   `json:"stop_hook_active"`
	BackgroundTasks []struct {
		Type string `json:"type"`
	} `json:"background_tasks"`
	// Error is StopFailure's. LastAssistantMessage is the API error Claude
	// Code showed on a StopFailure, read only for a usage limit, and the
	// agent's last message on a Stop.
	Error                string `json:"error"`
	LastAssistantMessage string `json:"last_assistant_message"`
	// Prompt is UserPromptSubmit's, read only to tell a mail wake's text
	// from a prompt.
	Prompt string `json:"prompt"`
}

// FromClaudeHook reads identifiers only, never tool inputs, answers or
// transcripts, plus the usage-limit message of a StopFailure and the last
// message of a Stop, which the reporter sends only from a subsession, and
// whether a submitted prompt is a mail wake's, which it never sends.
// PermissionRequest explicitly lacks tool_use_id; Notification is advisory.
// Neither can establish a correlated request using the command-hook contract.
func FromClaudeHook(stdin []byte) (Report, bool) {
	var hook claudeHook
	if err := json.Unmarshal(stdin, &hook); err != nil {
		return Report{}, false
	}
	report, ok := fromClaudeHook(hook)
	if ok {
		report.SessionID, report.PromptTurns = hook.SessionID, true
	}
	return report, ok
}

func fromClaudeHook(hook claudeHook) (Report, bool) {
	session := hook.SessionID
	if session != "" && hook.AgentID != "" {
		// JSON tuple encoding avoids collisions between parent and child IDs.
		scope, _ := json.Marshal([2]string{session, hook.AgentID})
		session = string(scope)
	}
	input := func(operation, kind, id string) (Report, bool) {
		if session == "" || id == "" {
			return Report{}, false
		}
		return Report{InputUpdates: []domain.RunInputUpdate{{
			Operation: operation, SessionID: session, Kind: kind, ID: id,
		}}}, true
	}
	// A subagent's hooks say nothing about the main agent's turn: one that
	// runs in the background works on after the turn that started it ended.
	working := Report{State: Working}
	if hook.AgentID != "" {
		working = Report{Subagent: true}
	}
	switch hook.Event {
	case "UserPromptSubmit":
		return Report{State: Working, TurnStart: !protocol.HasCoordInboxContext(hook.Prompt)}, true
	case "SubagentStart":
		return Report{Subagent: true}, true
	case "PreToolUse":
		if hook.Tool == "AskUserQuestion" {
			return input("open", "question", hook.ToolUseID)
		}
		return working, true
	case "PostToolUse", "PostToolUseFailure", "PermissionDenied":
		report := working
		if hook.IsInterrupt {
			report.State = ""
		}
		if hook.Tool == "AskUserQuestion" {
			closed, _ := input("close", "question", hook.ToolUseID)
			report.InputUpdates = closed.InputUpdates
		}
		return report, report.State != "" || report.Subagent || len(report.InputUpdates) != 0
	case "Elicitation":
		return input("open", "form", hook.ElicitationID)
	case "ElicitationResult":
		return input("close", "form", hook.ElicitationID)
	case "Stop", "StopFailure", "SubagentStop":
		if hook.AgentID != "" || hook.Event == "SubagentStop" {
			return Report{}, false
		}
		held, agents := 0, 0
		for _, task := range hook.BackgroundTasks {
			h, agent := HeldTask(task.Type)
			if h {
				held++
			}
			if agent {
				agents++
			}
		}
		if held > 0 {
			return Report{State: Working, Tasks: held, Tools: agents == 0}, true
		}
		// A dialog blocks the turn it opens in and no held task means no
		// subagent runs, so none is open: this closes a request whose own
		// close was never reported.
		closed := []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}
		if hook.Event == "Stop" {
			return Report{State: Idle, TurnEnd: TurnDone, InputUpdates: closed, Stop: !hook.StopHookActive, LastMessage: hook.LastAssistantMessage}, true
		}
		// "rate_limit" also covers transient 429s; only the vendor's
		// usage-limit wording marks the account's limit.
		if hook.Error == "rate_limit" && IsUsageLimitMessage(hook.LastAssistantMessage) {
			return Report{State: Idle, Reason: hook.LastAssistantMessage, InputUpdates: closed, UsageLimit: true}, true
		}
		return Report{State: Idle, TurnEnd: TurnFailed, InputUpdates: closed}, true
	case "SessionEnd":
		if hook.SessionID == "" {
			return Report{}, false
		}
		if hook.AgentID != "" {
			return Report{InputUpdates: []domain.RunInputUpdate{{Operation: "clear", SessionID: session}}}, true
		}
		return Report{State: Idle, TurnEnd: TurnDone, SessionEnd: true, InputUpdates: []domain.RunInputUpdate{{
			Operation: "replace", Requests: []domain.RunInputRequest{},
		}}}, true
	}
	return Report{}, false
}

const PiExtensionName = "status.ts"

//go:embed status.ts
var PiExtension []byte

// usageLimitPrefixes is USAGE_LIMIT_ERROR_PREFIXES as exported by
// @anthropic-ai/claude-agent-sdk in sdk.d.ts: Claude Code starts every
// subscription usage-limit message with one of these.
var usageLimitPrefixes = [...]string{
	"You've hit your",
	"You've reached your",
	"You're out of usage credits",
	"Your org is out of usage · add funds to continue",
	"Your org is out of usage · contact your admin",
	"Your seat type doesn't include usage credits",
	"Your seat type doesn't include usage",
	"Your usage allocation has been disabled by your admin",
	"Your group's usage limit is set to $0",
	"Fable 5 requires usage credits",
	"You're out of extra usage",
	"Your seat type doesn't include extra usage",
}

// depletionPrefixes are the usage-limit messages that mean a spent balance,
// not a restriction an administrator or a plan set.
var depletionPrefixes = [...]string{
	"You've hit your",
	"You've reached your",
	"You're out of usage credits",
	"You're out of extra usage",
	"Your org is out of usage",
}

// IsDepletionMessage reports whether text is a usage-limit message for a
// spent balance, which another login of the same account may still have.
func IsDepletionMessage(text string) bool {
	text = strings.TrimPrefix(text, "Internal error: ")
	for _, p := range depletionPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// IsUsageLimitMessage reports whether text is Claude Code's wording for a
// subscription usage limit.
func IsUsageLimitMessage(text string) bool {
	for _, p := range usageLimitPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}
