package protocol

import "time"

const (
	MethodAssistantConversations = "assistant.conversations"
	MethodAssistantHistoryDelete = "assistant.history.delete"
	AssistantHistoryVersion      = 1
	// AssistantConversationsMaxLimit caps one page of assistant.conversations.
	AssistantConversationsMaxLimit = 50
)

// Why a conversation began, on its divider.
const (
	AssistantConversationFirst       = "first"
	AssistantConversationNew         = "new"
	AssistantConversationAgentSwitch = "agent_switch"
	AssistantConversationDeleted     = "deleted"
)

// Conversation states and who removed one.
const (
	AssistantConversationOpen    = "open"
	AssistantConversationClosed  = "closed"
	AssistantConversationRemoved = "removed"

	AssistantRemovedByRetention = "retention"
	AssistantRemovedByPerson    = "person"
	AssistantRemovedByTemporary = "temporary"
)

// AssistantConversationMark is set on the reset item that opens a
// conversation; the dashboard draws it as the divider.
type AssistantConversationMark struct {
	V          int    `json:"v"`
	Generation int64  `json:"generation"`
	Agent      string `json:"agent"`
	// Reason is new, agent_switch, deleted (Delete history ran) or first.
	Reason string `json:"reason"`
	// Removed is temporary when the conversation before this one was
	// temporary and was deleted when it ended.
	Removed string `json:"removed,omitempty"`
}

// AssistantConversation is one of a member's conversations. It holds no
// text but Preview.
type AssistantConversation struct {
	V          int       `json:"v"`
	Generation int64     `json:"generation"`
	Agent      string    `json:"agent"`
	FirstSeq   int64     `json:"first_seq"`
	LastSeq    int64     `json:"last_seq,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at,omitzero"`
	// End is new, agent_switch or deleted once it ended.
	End       string `json:"end,omitempty"`
	State     string `json:"state"`
	RemovedBy string `json:"removed_by,omitempty"`
	Temporary bool   `json:"temporary,omitempty"`
	Items     int64  `json:"items"`
	Bytes     int64  `json:"bytes"`
	// Level is the context level of the conversation now: person, server,
	// own, team or outside; outside when it has no record.
	Level string `json:"level"`
	// Preview is the first 80 bytes of its first prompt.
	Preview string `json:"preview,omitempty"`
}

type AssistantConversationsParams struct {
	V                int   `json:"v"`
	BeforeGeneration int64 `json:"before_generation,omitempty"`
	Limit            int   `json:"limit,omitempty"`
}

type AssistantConversationsResult struct {
	V             int                     `json:"v"`
	Conversations []AssistantConversation `json:"conversations"`
	More          bool                    `json:"more"`
}

type AssistantHistoryDeleteParams struct {
	V int `json:"v"`
	// Through is the last seq the person saw in the confirmation; the delete
	// covers everything, and Through only names what the confirmation counted.
	Through int64 `json:"through"`
}

type AssistantHistoryDeleteResult struct {
	V             int             `json:"v"`
	Conversations int             `json:"conversations"`
	Bytes         int64           `json:"bytes"`
	Status        AssistantStatus `json:"status"`
}

// AssistantHistoryInfo tells a client whether this server keeps the
// member's conversation history, and how much of it there is.
type AssistantHistoryInfo struct {
	V             int       `json:"v"`
	On            bool      `json:"on"`
	Conversations int       `json:"conversations"`
	Bytes         int64     `json:"bytes"`
	OldestAt      time.Time `json:"oldest_at,omitzero"`
}
