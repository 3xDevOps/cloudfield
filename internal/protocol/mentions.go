package protocol

import "github.com/cloudfield-ai/cloudfield/internal/store"

const (
	// MethodRunRoomMentionable lists the members a message of the caller's
	// in the session may mention. It needs View.
	MethodRunRoomMentionable = "run.room.mentionable"
	// MethodRunRoomMentionSeen marks the caller's own mentions in the named
	// messages seen. Only a person's own client may call it. An id with no
	// unseen mention of the caller's is ignored.
	MethodRunRoomMentionSeen = "run.room.mention_seen"

	// MentionSeenMaxMessages bounds the ids of one run.room.mention_seen.
	MentionSeenMaxMessages = 100

	// AttentionMaxMentions bounds the mentions of one attention.list, the
	// newest ones: each carries its message's whole text.
	AttentionMaxMentions = 100
)

// RoomMention is the member a range of a message's body names. The range
// counts UTF-16 code units, and the body holds the name without an "@".
type RoomMention = store.RoomMention

type RunRoomMentionableParams struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
}

type RunRoomMentionableResult struct {
	MemberIDs []string `json:"member_ids"`
}

type RunRoomMentionSeenParams struct {
	MessageIDs []string `json:"message_ids"`
}

// AttentionMention is a message that mentions the caller and that they have
// not seen.
type AttentionMention struct {
	MessageID string `json:"message_id"`
	// FirstMessageID is the message the mention was made in, when MessageID
	// took it over from one that was not sent.
	FirstMessageID string          `json:"first_message_id,omitempty"`
	Kind           RoomMessageKind `json:"kind"`
	RunID          string          `json:"run_id"`
	WorkspaceID    string          `json:"workspace_id"`
	Title          string          `json:"title"`
	Harness        string          `json:"harness"`
	// From is the member who wrote the message.
	From string `json:"from"`
	Body string `json:"body"`
	// Mentions are every mention of the message, the caller's among them.
	Mentions []RoomMention `json:"mentions"`
	Since    string        `json:"since"`
	// Ended is set when the session has ended.
	Ended bool `json:"ended"`
}
