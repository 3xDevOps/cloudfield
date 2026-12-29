package events

import "github.com/cloudfield-ai/cloudfield/internal/domain"

// TypeRoomMention says a member's unseen mentions in session messages
// changed: one was made, seen, or went away with its message. It carries no
// text; a reader asks attention.list for them.
const TypeRoomMention Type = "room.mention"

type RoomMentionPayload struct {
	MemberID domain.MemberID `json:"member_id"`
}

func (RoomMentionPayload) EventType() Type { return TypeRoomMention }

// Recipient is the one member the change may be streamed to.
func (p RoomMentionPayload) Recipient() domain.MemberID { return p.MemberID }

func init() { registerPayload[RoomMentionPayload](TypeRoomMention) }
