package protocol

import (
	"encoding/json"
	"time"
)

const (
	// MethodAttentionList lists what needs the caller: the dashboard's Needs
	// you rows. It needs View.
	MethodAttentionList = "attention.list"
	// MethodAttentionRequest reads one request attention.list lists for
	// the caller, its text whole. It needs View.
	MethodAttentionRequest = "attention.request"
	// MethodRunInputRespond answers an enhanced run's pending permission
	// request or question without a control lease. It needs Steer, and is
	// refused while another member holds the run's control.
	MethodRunInputRespond = "run.input.respond"

	// The data.reason of the CodeConflict run.input.respond, run.interrupt
	// and run.option.set return while another member holds the run's
	// control.
	ErrorReasonControlHeld = "control_held"

	RunInputRespondAnswered        = "answered"
	RunInputRespondAlreadyAnswered = "already_answered"
)

// Attention item kinds, in the order a run is checked: a run is listed
// under the first kind that holds for it.
const (
	AttentionKindPermission    = "permission"
	AttentionKindQuestion      = "question"
	AttentionKindQueuedMessage = "queued-message"
	AttentionKindRoomQuestion  = "room-question"
	// AttentionKindConversation is a session whose agent did not restore
	// its conversation: run.conversation retries the restore or starts a
	// new one.
	AttentionKindConversation = "conversation"
	AttentionKindDisconnected = "disconnected"
	// AttentionKindMachineGone is an open session whose machine a person
	// removed: run.start_elsewhere starts it again on the main server.
	AttentionKindMachineGone = "machine-gone"
	AttentionKindBlocked     = "blocked"
	AttentionKindNeedsInput  = "needs-input"
	AttentionKindReady       = "ready"
	AttentionKindFailed      = "failed"
	// AttentionKindEnded is a session the server ended, failed with no
	// report from its agent or interrupted, that no member has opened since.
	AttentionKindEnded = "ended"
	// AttentionKindCheckoutKept is an ended session whose checkout the
	// server keeps for work its branch lacks: run.resume takes it up, and
	// run.discard deletes it. It stands in for the session's ended or ready
	// row.
	AttentionKindCheckoutKept = "checkout-kept"
	// AttentionKindCheckoutRefused is an open session whose diff stopped
	// being current because the server refused an object of its checkout;
	// the reason says what to do in the session.
	AttentionKindCheckoutRefused = "checkout-refused"
	// AttentionKindAsk is a question a session asked its owner
	// (question.answer), listed by question, beside the session's own row.
	// Only workspaces with the questions setting on list it.
	AttentionKindAsk = "ask"
	// AttentionKindAssistantCard is a card of an action behind the
	// assistant-actions option waiting for its member, listed to that
	// member only; Card names it, and opening it is the way to decide it.
	AttentionKindAssistantCard = "assistant_card"
)

// AttentionListParams narrows the list to one workspace; empty lists every
// workspace. DefaultedSince (RFC 3339) lists in Defaulted the defaults
// taken after it; empty is the last AttentionDefaultedFor.
type AttentionListParams struct {
	WorkspaceID    string `json:"workspace_id,omitempty"`
	DefaultedSince string `json:"defaulted_since,omitempty"`
	// Shown marks a read whose rows aether_needs_attention returns to the
	// Assistant; its tool socket keeps their question versions as read.
	// The server ignores it.
	Shown bool `json:"shown,omitempty"`
}

// AttentionListResult.Defaulted lists the ask items of the caller's
// sessions, live or ended, whose question took its default while nobody
// answered; they ask nothing, so they are not in Items.
type AttentionListResult struct {
	Items     []AttentionItem `json:"items"`
	Defaulted []AttentionItem `json:"defaulted,omitempty"`
	// Mentions are the caller's newest unseen mentions, at most
	// AttentionMaxMentions and oldest first, on a person's own read alone. They are no items: a client that waits on Items keeps
	// ignoring them.
	Mentions []AttentionMention `json:"mentions,omitempty"`
	// ReadAt is the server time the read began (RFC 3339), set when a
	// workspace read has the questions setting on: a caller that showed
	// this result has seen every default up to it.
	ReadAt string `json:"read_at,omitempty"`
}

// AttentionRequestParams name a session and the id of its request.
type AttentionRequestParams struct {
	RunID    string `json:"run_id"`
	AnswerID string `json:"answer_id"`
}

// AttentionRequestResult is the request's item kind, its text and how
// many options answer it.
type AttentionRequestResult struct {
	RunID    string `json:"run_id"`
	AnswerID string `json:"answer_id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Options  int    `json:"options"`
}

// AttentionDefaultedFor is how far back Defaulted reaches without
// DefaultedSince.
const AttentionDefaultedFor = 24 * time.Hour

// AttentionItem is one run that needs the caller. Reason is worded as the
// dashboard's Needs you row. Since is RFC 3339, empty when unknown. The
// field matching Kind carries what answering needs: Request for permission
// and question, Message for room-question and
// queued-message, Question for ask. Stalled names the fact behind a stalled session's item
// (domain.Stall). On a checkout-kept item, Kept are the checkouts the server
// keeps of the run's subsessions, the oldest subsession first.
type AttentionItem struct {
	Kind        string             `json:"kind"`
	RunID       string             `json:"run_id"`
	WorkspaceID string             `json:"workspace_id"`
	Title       string             `json:"title"`
	Harness     string             `json:"harness"`
	Reason      string             `json:"reason"`
	Since       string             `json:"since,omitempty"`
	Stalled     string             `json:"stalled,omitempty"`
	Request     *AttentionRequest  `json:"request,omitempty"`
	Message     *AttentionMessage  `json:"message,omitempty"`
	Question    *AttentionQuestion `json:"question,omitempty"`
	Hold        *AttentionHold     `json:"hold,omitempty"`
	Card        *AttentionCard     `json:"card,omitempty"`
	Kept        []AttentionKept    `json:"kept,omitempty"`
}

// AttentionKept is a checkout the server keeps of subsession RunID, for the
// Reason its record's publish_refusals give: run.resume of RunID takes it
// up and run.discard deletes it. Repository is the name of the checkout's
// repository, as RunRepo.Name, empty for a run of one repository.
type AttentionKept struct {
	RunID      string `json:"run_id"`
	Title      string `json:"title"`
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch"`
	Reason     string `json:"reason"`
}

// AttentionHold is the push of the caller's own item while it waits on
// what their Assistant may answer, and after. State is holding or
// released. Until, while holding, is the latest the push goes, in RFC
// 3339. Waited is the seconds from when the need arose to its release,
// Why the release in server words, and Error the error a wake ended
// with, as it was after credential redaction.
type AttentionHold struct {
	State  string `json:"state"`
	Until  string `json:"until,omitempty"`
	Waited int    `json:"waited,omitempty"`
	Why    string `json:"why,omitempty"`
	Error  string `json:"error,omitempty"`
}

// AttentionCard is an assistant_card item's card, opened at
// /?assistant=1&card=<ID> until ExpiresAt (RFC 3339).
type AttentionCard struct {
	ID        string `json:"id"`
	ExpiresAt string `json:"expires_at"`
	// NotAlone is the card's AssistantConfirmation.NotAlone.
	NotAlone string `json:"not_alone,omitempty"`
}

// AttentionQuestion is an ask item's question, answered with
// question.answer by option id or, for a person, in words. State is open,
// or defaulted for one that took its default while nobody answered.
// Answers says the caller may answer it now, as question.answer admits
// them: a defaulted one takes a late answer only while its session is
// live. Ended says the session ended; ToParent that an answer then
// reaches its live parent session, as nothing else would read it.
// Version is what question.answer's version names. On a question with
// pictures, CurrentRevision is the asking session's checkout HEAD from
// the newest read the server kept, and CurrentDirty whether that checkout
// had uncommitted changes; an answer records them only when it sends them
// back as shown_checkout. Both are unset while the server has not seen it.
type AttentionQuestion struct {
	ID              string                `json:"id"`
	Version         int                   `json:"version"`
	Group           *QuestionGroup        `json:"group,omitempty"`
	CurrentRevision string                `json:"current_revision,omitempty"`
	CurrentDirty    bool                  `json:"current_dirty,omitempty"`
	Text            string                `json:"text"`
	Source          string                `json:"source"`
	Options         []CoordQuestionOption `json:"options,omitempty"`
	Pick            string                `json:"pick,omitempty"`
	Reason          string                `json:"reason,omitempty"`
	Default         string                `json:"default,omitempty"`
	Deadline        string                `json:"deadline,omitempty"`
	Urgency         string                `json:"urgency"`
	InPerson        bool                  `json:"in_person,omitempty"`
	State           string                `json:"state"`
	Ended           bool                  `json:"ended,omitempty"`
	ToParent        bool                  `json:"to_parent,omitempty"`
	Answers         bool                  `json:"answers,omitempty"`
	// Recommends is the option, or "none", the caller's own Assistant
	// recommended at this version while the question is open. It is set
	// only for the member's own apps and their Assistant.
	Recommends string `json:"recommends,omitempty"`
	// PicturesRequested is set once new pictures were asked for this
	// version.
	PicturesRequested *QuestionPicturesRequested `json:"pictures_requested,omitempty"`
	// NotAlone is the AssistantConfirmation.NotAlone of the viewer's own
	// waiting card that answers this question, which the question's row
	// stands for.
	NotAlone string `json:"not_alone,omitempty"`
}

// AttentionRequest is an enhanced run's pending request, answered with
// run.input.respond. A standard run's request is answered in its terminal
// and has no Options.
type AttentionRequest struct {
	ID      string            `json:"id"`
	Kind    string            `json:"kind"`
	Title   string            `json:"title,omitempty"`
	Options []AttentionOption `json:"options,omitempty"`
	// Schema is the form a question's accept option fills, as values.
	Schema json.RawMessage `json:"schema,omitempty"`
	// URL is the page a link request asks the person to open; it is set
	// only on a link request, which is otherwise a question.
	URL string `json:"url,omitempty"`
	// ToolKind is the ACP kind of the tool call a permission request is
	// about, such as execute or switch_mode.
	ToolKind string `json:"tool_kind,omitempty"`
	// Carry marks a carried session's request to its person: its options
	// are its answers, given by the member it is for whoever controls the
	// session.
	Carry bool `json:"carry,omitempty"`
	// CarryKind is a carried session's request's kind: force_push, merge,
	// publish, protected, github_login or unconfined_start.
	CarryKind string `json:"carry_kind,omitempty"`
	// CarryQuestion, CarryReason and CarryFailed are a start request's
	// title in parts, sent only to a person's own read: the question, why
	// the session cannot start carried, and the error of the start its
	// owner allowed before, empty when none failed. CarryFailed is text
	// from git or a tool, shown as text.
	CarryQuestion string `json:"carry_question,omitempty"`
	CarryReason   string `json:"carry_reason,omitempty"`
	CarryFailed   string `json:"carry_failed,omitempty"`
}

// AttentionOption.Kind is the ACP permission option kind: allow_once,
// allow_always, reject_once or reject_always; empty for a question.
type AttentionOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"`
}

// AttentionMessage is a room question to the run's owner (answered with a
// run.room.post reply), or a queued message its controller decides with
// run.room.decide. From is the sender's member id, and Via is RoomMessage.Via:
// under "agent mail" the server wrote the message for the run's owner.
type AttentionMessage struct {
	ID   string `json:"id"`
	Body string `json:"body"`
	From string `json:"from,omitempty"`
	Via  string `json:"via,omitempty"`
}

// RunInputRespondParams is RunInputAnswerParams without the lease.
type RunInputRespondParams struct {
	RunID     string         `json:"run_id"`
	RequestID string         `json:"request_id"`
	OptionID  string         `json:"option_id"`
	Values    map[string]any `json:"values,omitempty"`
	Always    string         `json:"always,omitempty"`
	Client    string         `json:"client,omitempty"`
}

// RunInputRespondResult.Status is RunInputRespondAnswered, or
// RunInputRespondAlreadyAnswered when an earlier answer won.
type RunInputRespondResult struct {
	Status string `json:"status"`
}
