package protocol

import (
	"encoding/json"
	"time"
)

const (
	MethodAssistantStatus  = "assistant.status"
	MethodAssistantStart   = "assistant.start"
	MethodAssistantPrompt  = "assistant.prompt"
	MethodAssistantCancel  = "assistant.cancel"
	MethodAssistantAnswer  = "assistant.answer"
	MethodAssistantConfirm = "assistant.confirm"
	MethodAssistantReset   = "assistant.reset"
	MethodAssistantHistory = "assistant.history"
	MethodAssistantItem    = "assistant.item"
	// MethodAssistantSettings reads the caller's assistant settings, or
	// changes them with a field set. The assistant's tool socket does not
	// serve it.
	MethodAssistantSettings = "assistant.settings"
	// MethodAssistantDocs is served only on the assistant tool socket.
	MethodAssistantDocs = "assistant.docs"
	// MethodAssistantView offers a navigation update as the caller's held
	// view context.
	MethodAssistantView = "assistant.view"
	// MethodAssistantViewContext is served only on the assistant tool socket.
	MethodAssistantViewContext = "assistant.view_context"
	// MethodAssistantRules lists the caller's approval rules, and
	// MethodAssistantRuleRevoke deletes one. Neither the assistant nor a
	// connector may call them; assistant.confirm with always creates one.
	MethodAssistantRules      = "assistant.rules"
	MethodAssistantRuleRevoke = "assistant.rules.revoke"
	// MethodAssistantAccount compares an agent's assistant sign-in with the
	// login in the caller's environment.
	MethodAssistantAccount = "assistant.account"
	// MethodAssistantQueueRemove removes one of the caller's queued prompts.
	// The assistant's tool socket does not serve it.
	MethodAssistantQueueRemove = "assistant.queue.remove"
)

// AssistantMemoryFlushTimeout bounds the Assistant's turn to save to memory
// that assistant.reset, and an agent switch, run before the conversation is
// replaced.
const AssistantMemoryFlushTimeout = 50 * time.Second

const (
	AssistantStateSetup = "setup"
	AssistantStateIdle  = "idle"
	// AssistantStateInstalling is a start installing the agent in the
	// assistant's container.
	AssistantStateInstalling = "installing"
	AssistantStateStarting   = "starting"
	AssistantStateRunning    = "running"
	AssistantStateFailed     = "failed"
)

type AssistantAgent struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Ready       bool   `json:"ready"`
	// Reason says why the agent is not ready, for example that its Enhanced
	// adapter is not installed or no login was found.
	Reason string `json:"reason,omitempty"`
}

type AssistantAccountParams struct {
	Agent string `json:"agent"`
}

const (
	// AssistantAccountUnrecorded means the server recorded no account for
	// the assistant's sign-in yet; it does at the next start.
	AssistantAccountUnrecorded = "unrecorded"
	AssistantAccountSame       = "same"
	AssistantAccountOther      = "other"
	// AssistantAccountExpired means the environment's access token is past
	// its expiry, so the vendor cannot be asked whose it is.
	AssistantAccountExpired = "expired"
	AssistantAccountError   = "error"
)

// AssistantAccount is information only: the environment's login is
// writable by every session, so it gates nothing.
type AssistantAccount struct {
	Agent string `json:"agent"`
	State string `json:"state"`
	// Environment names the environment's account when State is other.
	Environment string `json:"environment,omitempty"`
	// Email is the environment account's email, when the vendor names one.
	Email string `json:"email,omitempty"`
	Error string `json:"error,omitempty"`
}

type AssistantEnvironmentResult struct {
	Status  string `json:"status"`
	Failure string `json:"failure,omitempty"`
}

type AssistantConfirmation struct {
	ID        string          `json:"id"`
	Method    string          `json:"method"`
	Summary   string          `json:"summary"`
	Params    json.RawMessage `json:"params"`
	CreatedAt time.Time       `json:"created_at"`
	ExpiresAt time.Time       `json:"expires_at"`
	// OtherMember means the run the call acts on belongs to another
	// member, named by OtherOwner. Such a call shows a card even with
	// auto-approval on.
	OtherMember bool   `json:"other_member,omitempty"`
	OtherOwner  string `json:"other_owner,omitempty"`
	// Shown is when the row the summary shows was last updated, for a call
	// that must act on that version only. It never leaves the server.
	Shown time.Time `json:"-"`
	// Reason is the assistant's one line on why it launches, and Task a
	// template launch's task as its params render it. Both are for the
	// card only; the call sends neither.
	Reason string `json:"reason,omitempty"`
	Task   string `json:"task,omitempty"`
	// Defaults compares a launch with the member's saved launch defaults,
	// as the server read them for the card. It is shown on the card and
	// decides nothing.
	Defaults *AssistantDefaultsUse `json:"defaults,omitempty"`
	// Rule is the approval rule approving this card with always would
	// save, when the card may become one.
	Rule *AssistantRuleOffer `json:"rule,omitempty"`
	// NotAlone is why the member's Assistant level did not pass this call
	// alone, in the member's words; the card and its push show it.
	NotAlone string `json:"not_alone,omitempty"`
	// AskedBy is the member's rule that made this call a card. The card
	// stores the rule id only; the words are read when it is served.
	AskedBy *AssistantAskedBy `json:"asked_by,omitempty"`
	// State is one of the AssistantCard states; a card is listed while it
	// is pending, approved or running. The latest Environment result also
	// stays until the member's next prompt or reset. DecidedAt is when
	// the card left pending.
	State     string    `json:"state,omitempty"`
	DecidedAt time.Time `json:"decided_at,omitzero"`
	// EnvironmentResult records a refused edit or a completed install job.
	EnvironmentResult *AssistantEnvironmentResult `json:"environment_result,omitempty"`
	// Origin is where the prompt of the turn that raised the card came from.
	Origin AssistantOrigin `json:"origin,omitzero"`
	// Private means the card saves, forgets or sends a saved preference, so
	// a notification shows only what kind of action it is.
	Private bool `json:"private,omitempty"`
	// Held is why no rule, grant or auto-approval passed the call: the hold
	// since turning the Assistant off.
	Held string `json:"held,omitempty"`
	// LevelNote is why what the conversation has read makes the call ask
	// first, so that no rule, grant or auto-approval passes it.
	LevelNote string `json:"level_note,omitempty"`
	// Daily is the card of an action behind the assistant-actions option,
	// which shows its whole input.
	Daily *DailyCard `json:"daily,omitempty"`
	// DailyDigest is DailyDigest(Daily), which assistant.confirm returns to
	// approve the card. It is not stored.
	DailyDigest string `json:"daily_digest,omitempty"`
	// PrivateRead is the card's reason when the conversation that made the
	// call had read a private note. Such a card is decided only in a
	// Cloudfield client, and its notification never shows the call's text.
	PrivateRead string `json:"private_read,omitempty"`
	// ConnectorHidden means that when the card was raised its conversation
	// had read the member's memory or a private note, or the card showed a
	// rule's words or a title the memory index lists. A connector is not
	// shown its text and cannot decide it.
	ConnectorHidden bool `json:"connector_hidden,omitempty"`
}

// States of an assistant approval card. Approved is the decision; running
// is the claim taken before the call runs, so it runs at most once.
const (
	AssistantCardPending   = "pending"
	AssistantCardApproved  = "approved"
	AssistantCardDeclined  = "declined"
	AssistantCardExpired   = "expired"
	AssistantCardWithdrawn = "withdrawn"
	AssistantCardRunning   = "running"
	AssistantCardSucceeded = "succeeded"
	AssistantCardFailed    = "failed"
)

// Doors of an assistant turn's origin. A Cloudfield client names its own door
// for display; it decides nothing.
const (
	AssistantDoorDashboard = "dashboard"
	AssistantDoorPhone     = "phone"
	AssistantDoorDesktop   = "desktop"
	AssistantDoorConnector = "connector"
	// AssistantDoorWake is a turn the Assistant started on its own; only
	// the server names it.
	AssistantDoorWake = "wake"
)

// AssistantOrigin is where a turn's prompt came from, stamped by the server
// from the transport that carried it. Only the connector route sets the
// connector door.
type AssistantOrigin struct {
	Door string `json:"door"`
	// Client and ConnectorID name the connector of a connector turn.
	Client      string `json:"client,omitempty"`
	ConnectorID string `json:"connector_id,omitempty"`
}

// AssistantRuleOffer is the rule a card offers: the key the server built
// from the card's params and its wording of it. Suggested marks a card
// whose kind the member approved by hand three times in a row.
type AssistantRuleOffer struct {
	Key       AssistantRuleKey `json:"key"`
	Wording   string           `json:"wording"`
	Suggested bool             `json:"suggested,omitempty"`
}

// AssistantRuleKey is what an approval rule matches: a card passes when its
// method and every field equal the rule's.
type AssistantRuleKey struct {
	Method          string `json:"method"`
	WorkspaceID     string `json:"workspace_id,omitempty"`
	Agent           string `json:"agent,omitempty"`
	AccountMemberID string `json:"account_member_id,omitempty"`
	Mode            string `json:"mode,omitempty"`
	Model           string `json:"model,omitempty"`
	Effort          string `json:"effort,omitempty"`
	Permission      string `json:"permission,omitempty"`
	NoFallback      bool   `json:"no_fallback,omitempty"`
}

// AssistantRule is one of a member's approval rules. Wording is what the
// member clicked and Summary the card it came from. Inactive, when set, is
// why the rule no longer passes cards.
type AssistantRule struct {
	ID         string    `json:"id"`
	Method     string    `json:"method"`
	Wording    string    `json:"wording"`
	Summary    string    `json:"summary"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
	Uses       int       `json:"uses"`
	Inactive   string    `json:"inactive,omitempty"`
}

type AssistantRulesResult struct {
	Rules []AssistantRule `json:"rules"`
}

type AssistantRuleRevokeParams struct {
	ID string `json:"id"`
}

// AssistantDefaultsUse names the launch fields set as the member saved
// them, and each saved choice the launch replaces, with what it asks for
// instead.
type AssistantDefaultsUse struct {
	Applied []string               `json:"applied,omitempty"`
	Skipped []AssistantDefaultSkip `json:"skipped,omitempty"`
}

type AssistantDefaultSkip struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type AssistantStatus struct {
	State         string                  `json:"state"`
	Agent         string                  `json:"agent,omitempty"`
	Agents        []AssistantAgent        `json:"agents"`
	Error         string                  `json:"error,omitempty"`
	Confirmations []AssistantConfirmation `json:"confirmations"`
	// Queue is the current conversation's prompts: those waiting and
	// running, then the latest 50 that ended.
	Queue []AssistantQueueEntry `json:"queue"`
	// AskedAgain maps each of the conversation's cards the member asked
	// again for to when.
	AskedAgain  map[string]time.Time `json:"asked_again,omitempty"`
	AutoApprove bool                 `json:"auto_approve"`
	ShareView   bool                 `json:"share_view"`
	// PreferencesEnabled lets the assistant read and save the member's
	// preferences; Temporary keeps this conversation from using them.
	PreferencesEnabled bool `json:"preferences_enabled"`
	Temporary          bool `json:"temporary"`
	// SuggestAutoApprove means the member approved enough cards by hand
	// that the dashboard may suggest turning auto-approval on.
	SuggestAutoApprove bool `json:"suggest_auto_approve"`
	// ApprovalChosen means the member chose whether the assistant asks
	// before acting: they set auto_approve, or answered the suggestion.
	ApprovalChosen bool `json:"approval_chosen"`
	// SignInRecorded means a sign-in for the assistant was started or
	// recorded for some agent. The dashboard starts one on its own only
	// while none was: a sign-in deletes the agent's earlier one.
	SignInRecorded bool `json:"sign_in_recorded"`
	// UseAssistant is false once the member turned the assistant off.
	UseAssistant bool `json:"use_assistant"`
	// OneOff is set while a session the server started with no person
	// present runs; a prompt sent meanwhile waits behind it.
	OneOff *AssistantOneOff `json:"one_off,omitempty"`
	// Disk is the last measure of the Assistant's directory; nil before the
	// first one or with the assistant-sandbox option off.
	Disk *AssistantDisk `json:"disk,omitempty"`
	// History says whether this server keeps conversation history.
	History *AssistantHistoryInfo `json:"history,omitempty"`
	// Resume is what the hold keeps from passing, set while it stands and
	// the Assistant is on.
	Resume *AssistantResume `json:"resume,omitempty"`
	// Wake is what the turns the Assistant starts on its own did and why
	// none starts; nil with the server's assistant-wake option off.
	Wake *AssistantWakeStatus `json:"wake,omitempty"`
}

// AssistantOneOff is a running one-off session: its kind, such as "wake",
// when it started, and the latest it ends.
type AssistantOneOff struct {
	Kind      string    `json:"kind"`
	StartedAt time.Time `json:"started_at"`
	EndsBy    time.Time `json:"ends_by"`
}

// AssistantDisk is a measure of a member's Assistant directory. Bytes, the
// conversation files and history, is held to LimitBytes; TotalBytes, the
// whole directory, counts in the member's disk use. Uncounted means the
// files were too many or nested too deep to measure, so the sizes are
// partial and new turns are refused.
type AssistantDisk struct {
	Bytes      int64              `json:"bytes"`
	TotalBytes int64              `json:"total_bytes"`
	LimitBytes int64              `json:"limit_bytes"`
	Uncounted  bool               `json:"uncounted,omitempty"`
	Parts      AssistantDiskParts `json:"parts"`
	MeasuredAt string             `json:"measured_at"`
}

type AssistantDiskParts struct {
	Home        int64 `json:"home"`
	History     int64 `json:"history"`
	Install     int64 `json:"install"`
	VMDatabases int64 `json:"vm_databases"`
	Other       int64 `json:"other"`
}

// Answers to the suggestion to turn auto-approval on.
const (
	// AssistantSuggestionLater snoozes it: 7 days the first time, 30 the
	// second; the third counts as never.
	AssistantSuggestionLater = "later"
	AssistantSuggestionNever = "never"
)

// AssistantSettingsParams changes each field that is set; none reads.
type AssistantSettingsParams struct {
	AutoApprove *bool `json:"auto_approve,omitempty"`
	ShareView   *bool `json:"share_view,omitempty"`
	// PreferencesEnabled turns the assistant's use of preferences on or
	// off for every conversation.
	PreferencesEnabled *bool `json:"preferences_enabled,omitempty"`
	// Temporary sets whether the current conversation is temporary: it
	// neither reads nor saves preferences. A new conversation clears it.
	Temporary *bool `json:"temporary,omitempty"`
	// Suggestion answers the suggestion to turn auto-approval on.
	Suggestion string `json:"suggestion,omitempty"`
	// Model sets the model the assistant uses when its agent is
	// ModelAgent: one agent.models lists for it, or "" for the agent's
	// default.
	Model      *string `json:"model,omitempty"`
	ModelAgent string  `json:"model_agent,omitempty"`
	// UseAssistant turns the assistant on or off for the member. Off, it
	// refuses to start or take prompts, and turning it off stops it.
	UseAssistant *bool `json:"use_assistant,omitempty"`
	// MemoryHistory, only true, keeps versions of rules and entries from
	// before memory on Edit; it cannot be turned back off.
	MemoryHistory *bool `json:"memory_history,omitempty"`
}

type AssistantSettings struct {
	// AutoApprove runs confirmed tools without a card, as if approved.
	AutoApprove        bool `json:"auto_approve"`
	SuggestAutoApprove bool `json:"suggest_auto_approve"`
	// SuggestionOff means the suggestion will not show again.
	SuggestionOff bool `json:"suggestion_off"`
	// ShareView sends the assistant the member's dashboard view context.
	ShareView          bool `json:"share_view"`
	PreferencesEnabled bool `json:"preferences_enabled"`
	Temporary          bool `json:"temporary"`
	ApprovalChosen     bool `json:"approval_chosen"`
	// Model is the model the assistant uses when its agent is ModelAgent;
	// empty is the agent's default.
	Model      string `json:"model,omitempty"`
	ModelAgent string `json:"model_agent,omitempty"`
	// UseAssistant is false once the member turned the assistant off.
	UseAssistant bool `json:"use_assistant"`
	// MemoryHistory is set once the member keeps versions of rules and
	// entries from before memory.
	MemoryHistory bool `json:"memory_history,omitempty"`
}

type AssistantStartParams struct {
	Agent string `json:"agent,omitempty"`
}

type AssistantResetParams struct {
	// UnreadableOnly starts a new conversation only while the current one
	// cannot be read.
	UnreadableOnly bool `json:"unreadable_only,omitempty"`
}

// AssistantResetResult is the status after assistant.reset. Kept is true
// when UnreadableOnly found the conversation readable and reset nothing.
type AssistantResetResult struct {
	AssistantStatus
	Kept bool `json:"kept,omitempty"`
}

type AssistantPromptParams struct {
	Text           string                `json:"text"`
	IdempotencyKey string                `json:"idempotency_key"`
	ViewContext    *AssistantViewContext `json:"view_context,omitempty"`
	// Door is the Cloudfield client's name for itself, AssistantDoorPhone or
	// AssistantDoorDesktop, shown on the prompt; anything else is the
	// dashboard. It decides nothing.
	Door string `json:"door,omitempty"`
	// AskAgain is the id of the member's daily card that expired or can no
	// longer run that this prompt asks again for; the server marks the card
	// with the prompt, once.
	AskAgain string `json:"ask_again,omitempty"`
}

// AssistantPromptResult is the queue entry a prompt became.
type AssistantPromptResult struct {
	Entry AssistantQueueEntry `json:"entry"`
}

type AssistantQueueRemoveParams struct {
	EntryID string `json:"entry_id"`
}

// States of an assistant queue entry. Interrupted is a turn the server
// lost to a restart; it is not run again.
const (
	AssistantQueueQueued      = "queued"
	AssistantQueueRunning     = "running"
	AssistantQueueDone        = "done"
	AssistantQueueFailed      = "failed"
	AssistantQueueInterrupted = "interrupted"
	AssistantQueueRemoved     = "removed"
)

// AssistantQueueEntry is one prompt in a member's assistant queue; its id
// names the turn it runs.
type AssistantQueueEntry struct {
	ID     string          `json:"id"`
	State  string          `json:"state"`
	Text   string          `json:"text"`
	Origin AssistantOrigin `json:"origin"`
	Error  string          `json:"error,omitempty"`
	// MessageID is the id of the prompt's message in the transcript once its
	// turn ended.
	MessageID string    `json:"message_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type AssistantViewParams struct {
	ViewContext *AssistantViewContext `json:"view_context,omitempty"`
}

// AssistantViewContext is what the member's dashboard shows: ids and view
// names only, never titles, file contents, drafts or terminal text. Its ids
// are hints for the assistant's member-scoped tools, never permissions. A
// prompt with the page removed has no route; Attachments are what the member
// pointed the message at.
type AssistantViewContext struct {
	Version     int                       `json:"version"`
	CapturedAt  time.Time                 `json:"captured_at"`
	Route       AssistantViewEntry        `json:"route,omitzero"`
	OpenFile    *AssistantViewFile        `json:"open_file,omitempty"`
	Recent      []AssistantViewEntry      `json:"recent,omitempty"`
	Attachments []AssistantViewAttachment `json:"attachments,omitempty"`
}

// AssistantViewAttachment names one thing a prompt is about. Kind is
// workspace, run, pr, check or failure; the other fields say
// which.
type AssistantViewAttachment struct {
	Kind        string `json:"kind"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	PR          int    `json:"pr,omitempty"`
	Repository  string `json:"repository,omitempty"`
	Check       string `json:"check,omitempty"`
	Failure     string `json:"failure,omitempty"`
	Seq         int64  `json:"seq,omitempty"`
}

type AssistantViewEntry struct {
	Name        string    `json:"name"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	RunID       string    `json:"run_id,omitempty"`
	Subagent    string    `json:"subagent,omitempty"`
	View        string    `json:"view,omitempty"`
	At          time.Time `json:"at,omitzero"`
}

type AssistantViewFile struct {
	Kind        string `json:"kind"`
	Path        string `json:"path"`
	RunID       string `json:"run_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// AssistantViewContextResult is the member's held view context, shared by
// all their dashboards. A sent prompt's view always becomes it. A navigation
// update captured before the held view is dropped while that view is under
// 10 seconds old; otherwise the last one received wins.
type AssistantViewContextResult struct {
	ViewContext *AssistantViewContext `json:"view_context"`
	// Source is "prompt" when the member's last prompt carried the view,
	// "navigation" when a later page change replaced it.
	Source string `json:"source,omitempty"`
	// AgeSeconds counts from when the server received it.
	AgeSeconds int64 `json:"age_seconds,omitempty"`
	// Connected is true while a dashboard streams the member's assistant
	// conversation, the only time it sends view updates.
	Connected bool `json:"connected"`
}

type AssistantAnswerParams struct {
	RequestID string         `json:"request_id"`
	OptionID  string         `json:"option_id"`
	Values    map[string]any `json:"values,omitempty"`
}

type AssistantConfirmParams struct {
	ConfirmationID string `json:"confirmation_id"`
	Approve        bool   `json:"approve"`
	// Always approves the card and saves the rule it offers.
	Always bool `json:"always,omitempty"`
	// DailyDigest is the daily_digest of the card drawn, which approving a
	// card with a daily payload needs.
	DailyDigest string `json:"daily_digest,omitempty"`
}

// AssistantConfirmResult names the rule an always answer saved.
type AssistantConfirmResult struct {
	Rule *AssistantRule `json:"rule,omitempty"`
}

// Kinds on a conversation read are the DrawScreen names the client draws;
// with -assistant-screens on, a screen item of any other kind reaches it as
// a notice with the same seq.
type AssistantHistoryParams struct {
	BeforeSeq int64    `json:"before_seq,omitempty"`
	Limit     int      `json:"limit,omitempty"`
	Kinds     []string `json:"kinds,omitempty"`
}

type AssistantItemParams struct {
	Seq   int64    `json:"seq"`
	Kinds []string `json:"kinds,omitempty"`
}

type AssistantDocsParams struct {
	Topic string `json:"topic,omitempty"`
}

type AssistantDocsResult struct {
	Topics []string `json:"topics,omitempty"`
	Text   string   `json:"text,omitempty"`
}

// AssistantStreamRequest is the /ws/assistant header.
type AssistantStreamRequest struct {
	AfterSeq int64 `json:"after_seq"`
	// Epoch is the epoch of the last ack the viewer holds. A different
	// conversation than the viewer's replays from the start.
	Epoch int64    `json:"epoch,omitempty"`
	Kinds []string `json:"kinds,omitempty"`
}

// AssistantFrame is one stream frame after the ACPStreamResponse ack: an
// ACPFrame, or the whole status, sent right after the ack and whenever the
// state or the pending confirmations change.
type AssistantFrame struct {
	ACPFrame
	Status *AssistantStatus `json:"status,omitempty"`
}

// SubsystemAssistant streams the caller's own assistant session.
const SubsystemAssistant = "cloudfield-assistant"

// Outcomes of an assistant action. Approved and auto-approved are written
// before the call runs; succeeded or failed follows under the same action
// id. A declined, expired or withdrawn card, or a failure to read or count
// the approval, is the action's only record.
const (
	AssistantActionApproved     = "approved"
	AssistantActionAutoApproved = "auto_approved"
	AssistantActionDeclined     = "declined"
	AssistantActionExpired      = "expired"
	AssistantActionWithdrawn    = "withdrawn"
	AssistantActionFailed       = "failed"
	AssistantActionSucceeded    = "succeeded"
)

// AssistantAction is one record of an action the assistant took or asked to
// take, carried by a notice item of the member's transcript. Records with
// the same ID describe one action; the latest replaces the earlier.
type AssistantAction struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	// Summary is the line the member approved, or would have.
	Summary string                `json:"summary"`
	Target  AssistantActionTarget `json:"target"`
	Outcome string                `json:"outcome"`
	// Approval is how the call was allowed to run: "card" when the member
	// approved it, "auto" by auto-approval, "rule" by the approval rule
	// RuleID, empty for a reversible call that needs none.
	Approval string `json:"approval,omitempty"`
	RuleID   string `json:"rule_id,omitempty"`
	// ConfirmationID is the card's id, when the action showed one.
	ConfirmationID string `json:"confirmation_id,omitempty"`
	// IdempotencyKey is the call's, when its method takes one, so a client
	// can tell apart two calls with the same method and target.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	OtherOwner     string `json:"other_owner,omitempty"`
	// Error is the failure's text: the server's error, or why the approval
	// could not be read or counted.
	Error string `json:"error,omitempty"`
	// Result names what the action created, such as a launched run.
	Result     *AssistantActionTarget `json:"result,omitempty"`
	CreatedAt  time.Time              `json:"created_at"`
	DecidedAt  time.Time              `json:"decided_at,omitzero"`
	FinishedAt time.Time              `json:"finished_at,omitzero"`
	// Daily is the card's daily payload, shown with how it ended. Again
	// means a fact of the card changed, so a new card could run.
	Daily *DailyCard `json:"daily,omitempty"`
	Again bool       `json:"again,omitempty"`
}

type AssistantActionTarget struct {
	WorkspaceID string       `json:"workspace_id,omitempty"`
	RunID       string       `json:"run_id,omitempty"`
	WatchID     string       `json:"watch_id,omitempty"`
	Watch       *WatchTarget `json:"watch,omitempty"`
	// PreferenceID is the preference the assistant saved or forgot.
	PreferenceID string `json:"preference_id,omitempty"`
}
