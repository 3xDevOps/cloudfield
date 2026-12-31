package harness

import (
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Capabilities is what an agent can do in each launch mode beyond starting.
// Whether it has an Enhanced mode at all follows from its ACP command
// (EnhancedSupport). docs/harnesses.md's capability table is rendered from
// these; TestCapabilityTable prints it.
type Capabilities struct {
	// Status is what a Standard run reports of its turns. Enhanced runs
	// report every turn over ACP.
	Status Reporter
	// Hooks is how a Standard run learns that mail is waiting.
	Hooks Hooks
	// IdleWake: mail starts a turn in an idle Standard session instead of
	// waiting for the next hook boundary.
	IdleWake bool
	// TypedWake: the idle wake is one line the server types into the
	// agent's terminal and submits, for a CLI with no hook or API that
	// starts a turn.
	TypedWake bool
	// Steer: a Standard run's terminal is attached to the agent's app-server,
	// through which the server learns of its turns and hands it mail and
	// messages, as a new turn when idle and as a steer mid-turn. The
	// scheduler drives Codex's app-server only.
	Steer bool
	// EnhancedDefault makes setup recommend Enhanced and start on it before
	// the agent's ACP server is installed.
	EnhancedDefault bool
	// BackgroundACP: a Background run uses the agent's ACP server once it is
	// installed. Claude's Background runs stay on its command line: its
	// adapter runs on the Claude Agent SDK, whose terms favour API keys.
	BackgroundACP bool
	// ModeSwitch: a running session moves between Standard and Enhanced. It
	// needs an ACP server and a terminal that share one session store, and is
	// set only once the live switch test (ACP_LIVE=1, switch_live_test.go)
	// passes in both directions.
	ModeSwitch bool
	// BackgroundTasks: an Enhanced run follows the agent's background tasks
	// and the turns it starts on its own when one ends. Only Claude's adapter
	// reports them, so setting it also sends that adapter's session meta.
	BackgroundTasks bool
	// ChildUpdates: an Enhanced run asks opencode acp for its child sessions'
	// statuses, stays working while a subagent runs and follows the turn the
	// agent starts on its own when one ends. OpenCode 2 sends them; OpenCode
	// 1 ignores the request.
	ChildUpdates bool
	// HiddenSubagents: an Enhanced session does not declare ACP subagent
	// sessions, so the agent shows its subagents as ordinary tool calls.
	HiddenSubagents bool
	// Unwind: the agent's ACP server, or CopyArgs, copies a conversation up to
	// one of its messages, so an Enhanced session can go back to an earlier
	// one.
	Unwind bool
	// Sleep: an idle Enhanced session's container may be stopped and started
	// again on its next use, the agent restoring its conversation. Set only
	// once a test shows the conversation surviving a container restart.
	Sleep bool
	// Reopens: once an Enhanced session's sandbox is removed, the agent in a
	// new one goes on with the recorded conversation from the member's home
	// and the session's state disk. The timed release takes only such an
	// agent's sandbox, and not that of a session whose conversation reaches
	// neither (scheduler.onlyInSandbox). Set only for an agent with a case
	// in TestIntegrationReleasedAgentsReopenTheirConversation.
	Reopens bool
	// Pictures: the agent passes an MCP tool's image content to its model,
	// so the assistant shows it a capture as a picture.
	Pictures bool
}

type Hooks int

const (
	// HooksNone: the agent reads mail only when it runs cloudfield-internal inbox.
	HooksNone Hooks = iota
	// HooksByHand: Cloudfield ships the hooks, and the member installs them.
	HooksByHand
	// HooksManaged: a coordinated Standard launch loads them.
	HooksManaged
)

// WakeRefusal is why a run of agent in mode that waits for mail would sit
// idle with unread mail, or nil. Only shipped agents declare
// capabilities; a custom agent's own command decides when it reads mail.
func WakeRefusal(agent string, mode domain.LaunchMode) error {
	p, shipped := profiles[agent]
	if !shipped || agent == "custom" || mode != domain.LaunchTUI || p.Capabilities.IdleWake {
		return nil
	}
	return fmt.Errorf("%s in Standard mode has no idle wake, and it has no Enhanced mode; as a subsession it runs only in Background, and a session that waits for mail needs another agent", agent)
}
