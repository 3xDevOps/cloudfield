package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// RoomMention names a member in a room message: Length characters of its
// body from Start are the member's name as the sender picked it, counted in
// UTF-16 code units as JavaScript counts a string.
type RoomMention struct {
	MemberID domain.MemberID `json:"member_id"`
	Start    int             `json:"start"`
	Length   int             `json:"length"`
}

// RoomMentionStore keeps which members room messages mention, and which of
// those mentions their member has seen.
type RoomMentionStore interface {
	// ListUnseenMentions returns the newest limit messages in runs that
	// mention member and that they have not seen, oldest first, without the
	// notes since completed or deleted and the messages their author took
	// back. It checks no access.
	ListUnseenMentions(ctx context.Context, member domain.MemberID, runs []domain.RunID, limit int) ([]*RoomMessage, error)
	// UnseenMentionRuns returns the runs that hold those messages.
	UnseenMentionRuns(ctx context.Context, member domain.MemberID) ([]domain.RunID, error)
	// SeeMentions marks member's mentions in messages seen, and reports
	// whether any was not.
	SeeMentions(ctx context.Context, member domain.MemberID, messages []string, at time.Time) (bool, error)
}

// unseenMention takes a member, RoomMessageCancelled and AgentQueued. It
// tells a message its author took back from one another cancellation ended
// by agent_delivery, which only TakeBackRoomMessage keeps.
const unseenMention = `id IN (SELECT message_id FROM room_mentions WHERE member_id = ? AND seen_at IS NULL)
	AND resolution = '' AND NOT (state = ? AND agent_delivery = ?)`

func (d *DB) ListUnseenMentions(ctx context.Context, member domain.MemberID, runs []domain.RunID, limit int) ([]*RoomMessage, error) {
	within, err := json.Marshal(runs)
	if err != nil {
		return nil, fmt.Errorf("store: list unseen mentions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+roomMessageSelect+` FROM room_messages
		WHERE `+unseenMention+` AND run_id IN (SELECT value FROM json_each(?))
		ORDER BY created_at DESC, rowid DESC LIMIT ?`, member, RoomMessageCancelled, AgentQueued, string(within), limit)
	if err != nil {
		return nil, fmt.Errorf("store: list unseen mentions of %s: %w", member, err)
	}
	messages, err := collect(rows, scanRoomMessage)
	slices.Reverse(messages)
	return messages, err
}

func (d *DB) UnseenMentionRuns(ctx context.Context, member domain.MemberID) ([]domain.RunID, error) {
	ids, err := d.runIDs(ctx, `SELECT DISTINCT run_id FROM room_messages WHERE `+unseenMention, member, RoomMessageCancelled, AgentQueued)
	if err != nil {
		return nil, fmt.Errorf("store: list sessions with unseen mentions of %s: %w", member, err)
	}
	return ids, nil
}

func (d *DB) SeeMentions(ctx context.Context, member domain.MemberID, messages []string, at time.Time) (bool, error) {
	ids, err := json.Marshal(messages)
	if err != nil {
		return false, fmt.Errorf("store: see mentions: %w", err)
	}
	seenAt, err := encodeTime(at)
	if err != nil {
		return false, fmt.Errorf("store: see mentions: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE room_mentions SET seen_at = ?
		WHERE member_id = ? AND seen_at IS NULL AND message_id IN (SELECT value FROM json_each(?))`, seenAt, member, string(ids))
	if err != nil {
		return false, fmt.Errorf("store: see mentions of %s: %w", member, err)
	}
	return affected(res)
}
