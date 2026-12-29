package protocol

import "encoding/json"

// Methods on an enhanced run's agent session. Answer, cancel and set_option
// need Steer and the run's control lease; history and item need View.
const (
	MethodRunInputAnswer  = "run.input.answer"
	MethodRunACPCancel    = "run.acp.cancel"
	MethodRunACPSetOption = "run.acp.set_option"
	MethodRunACPHistory   = "run.acp.history"
	MethodRunACPItem      = "run.acp.item"

	// ACPHistoryMaxLimit caps one run.acp.history page.
	ACPHistoryMaxLimit = 1000

	// ErrorReasonAlreadyAnswered is the data.reason of the CodeConflict
	// run.input.answer and question.answer return when another answer won.
	ErrorReasonAlreadyAnswered = "already_answered"
	// The reasons below name an error whose message is a sentence written
	// for a person: a client shows it with no label of its own.
	//
	// ErrorReasonConversationUnreadable is the reason of the refused
	// assistant stream, assistant.history and assistant.item when the
	// member's conversation cannot be read: only a new conversation helps.
	ErrorReasonConversationUnreadable = "conversation_unreadable"
	// ErrorReasonNewConversationUnfinished is the data.reason of
	// assistant.reset when New conversation over an unreadable conversation
	// did not finish.
	ErrorReasonNewConversationUnfinished = "new_conversation_unfinished"

	// MethodRunModeSwitch moves a live run between Standard (tui) and
	// Enhanced (acp). It needs Steer and, while anyone holds the run's
	// control, that lease.
	MethodRunModeSwitch = "run.mode.switch"
	// The data.reason of the CodeInvalidState run.mode.switch returns for an
	// agent that cannot switch, a run whose agent has not reported its
	// session yet, and a switch to Enhanced without the agent's ACP server.
	ErrorReasonNotSwitchable       = "not_switchable"
	ErrorReasonSessionNotReported  = "session_not_reported"
	ErrorReasonAdapterNotInstalled = "adapter_not_installed"

	FeatureHarnessSwitch   = "harness-switch"
	MethodRunHarnessSwitch = "run.harness.switch"

	// MethodRunUnwind takes an Enhanced run's conversation back to before one
	// of its messages, or undoes that. It needs Steer and, while anyone
	// holds the run's control, that lease.
	MethodRunUnwind = "run.unwind"

	// MethodRunInterrupt stops the turn a run's agent is in, for a caller
	// with no ACP stream: RunIDParams. It needs Steer, and is refused while
	// another member holds the run's control.
	MethodRunInterrupt = "run.interrupt"

	// MethodRunOptionSet changes an enhanced run's model, its effort or
	// both, for a caller with no ACP stream and so no option ids. It needs
	// Steer, and is refused while another member holds the run's control.
	MethodRunOptionSet = "run.option.set"
)

// RunModeSwitchParams.Mode is "tui" or "acp". The lease may be empty while
// nobody holds the run's control. The result is a RunResult.
type RunModeSwitchParams struct {
	RunID string `json:"run_id"`
	Mode  string `json:"mode"`
	ACPLease
}

// RunHarnessSwitchParams starts a new Enhanced conversation in the same
// sandbox. CarryContext sends a brief with the next message, only by request.
// The lease may be empty while nobody holds control. The result is a RunResult.
type RunHarnessSwitchParams struct {
	RunID        string `json:"run_id"`
	Harness      string `json:"harness"`
	CarryContext bool   `json:"carry_context,omitempty"`
	ACPLease
}

// RunUnwindParams.Seq is the item of the message to go back to before or,
// with Undo, of the unwind to take back. RestoreFiles also puts the files back
// as they were at that message; an undo always takes that back too. The lease may be empty while nobody
// holds the run's control. The result is a RunResult.
type RunUnwindParams struct {
	RunID        string `json:"run_id"`
	Seq          int64  `json:"seq"`
	Undo         bool   `json:"undo,omitempty"`
	RestoreFiles bool   `json:"restore_files,omitempty"`
	ACPLease
}

// ACPLease is the control lease proof every enhanced-run input carries.
type ACPLease struct {
	ControlSessionID  string `json:"control_session_id"`
	ControlGeneration uint64 `json:"control_generation"`
}

// RunInputAnswerParams answers a pending permission request or question
// with one of its option ids.
type RunInputAnswerParams struct {
	RunID     string `json:"run_id"`
	RequestID string `json:"request_id"`
	OptionID  string `json:"option_id"`
	// Values is the form answer for an accepted question.
	Values map[string]any `json:"values,omitempty"`
	// Always, with a permission request's allow_once option, also turns
	// auto-allow on: AlwaysSession for this session, AlwaysMember for the
	// caller's setting, which only a dashboard (Client ClientDashboard)
	// may choose and only on a session the caller launched and owns.
	Always string `json:"always,omitempty"`
	Client string `json:"client,omitempty"`
	ACPLease
}

// RunACPCancelParams stops the agent's running turn.
type RunACPCancelParams struct {
	RunID string `json:"run_id"`
	ACPLease
}

// RunACPSetOptionParams sets a config option; Value is a value id string or
// a boolean.
type RunACPSetOptionParams struct {
	RunID    string          `json:"run_id"`
	OptionID string          `json:"option_id"`
	Value    json.RawMessage `json:"value"`
	ACPLease
}

// RunOptionSetParams names at least one of Model and Effort, each a value
// the run's agent offers; an empty one is left as it is.
type RunOptionSetParams struct {
	RunID  string `json:"run_id"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// RunOptionSetResult is the run's model and effort after the change, as its
// agent reports them: an agent can take a value under another name.
type RunOptionSetResult struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// RunACPHistoryParams pages backwards: BeforeSeq zero reads from the newest
// item.
type RunACPHistoryParams struct {
	RunID     string `json:"run_id"`
	BeforeSeq int64  `json:"before_seq,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// RunACPHistoryResult is one page, oldest first, as stream frames.
type RunACPHistoryResult struct {
	// V is 2 on the Assistant's history.
	V               int        `json:"v,omitempty"`
	Frames          []ACPFrame `json:"frames"`
	OldestSeq       int64      `json:"oldest_seq"`
	TruncatedBefore bool       `json:"truncated_before,omitempty"`
	// Conversations are the Assistant conversations the page's items belong
	// to, and a removed one directly before them.
	Conversations []AssistantConversation `json:"conversations,omitempty"`
}

type RunACPItemParams struct {
	RunID string `json:"run_id"`
	Seq   int64  `json:"seq"`
}

type RunACPItemResult struct {
	Item json.RawMessage `json:"item"`
	// Level is an Assistant item's context level, as its history frame
	// carries it.
	Level string `json:"level,omitempty"`
}
