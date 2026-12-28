package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	// MentionOrigins maps the id of each message in runs that
	// ListUnseenMentions lists with no limit to the message the mention was
	// made in: another one once a message sent again took the mention over.
	MentionOrigins(ctx context.Context, member domain.MemberID, runs []domain.RunID) (map[string]string, error)
	// SeeMentions marks member's mentions in messages seen, and reports
	// whether any was not.
	SeeMentions(ctx context.Context, member domain.MemberID, messages []string, at time.Time) (bool, error)
}

// unseenMention takes a member, RoomMessageCancelled and AgentQueued. It
// tells a message its author took back from one another cancellation ended
// by agent_delivery, which only TakeBackRoomMessage keeps.
const unseenMention = `id IN (SELECT message_id FROM room_mentions WHERE member_id = ? AND seen_at IS NULL)
	AND resolution = '' AND NOT (state = ? AND agent_delivery = ?)`

// roomMentionsJSON is the mentions of the room_messages row id, as
// json.Marshal writes a []RoomMention in body order.
const roomMentionsJSON = `(SELECT json_group_array(json_object('member_id', member_id, 'start', start, 'length', length) ORDER BY start)
	FROM room_mentions WHERE message_id = id)`

// saveMentions stores the mentions of m, whose new row is id. A steer that
// repeats its author's last one, which was not sent, takes over that message's
// mentions, seen or not: who it mentions was told already.
func saveMentions(ctx context.Context, tx *sql.Tx, id string, m *RoomMessage) error {
	if len(m.Mentions) == 0 {
		return nil
	}
	if m.Kind == RoomMessageSteerRequest {
		mentions, err := json.Marshal(m.Mentions)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE room_mentions SET message_id = ? WHERE message_id = (
			SELECT id FROM (SELECT id, state, body FROM room_messages WHERE run_id = ? AND kind = ? AND actor_id = ? AND via = '' AND id != ?
				ORDER BY created_at DESC, rowid DESC LIMIT 1)
			WHERE state = ? AND body = ? AND `+roomMentionsJSON+` = ?)`, id, m.RunID, m.Kind, m.ActorID, id, RoomMessageNotSent, m.Body, string(mentions))
		if err != nil {
			return err
		}
		if taken, err := affected(res); err != nil || taken {
			return err
		}
	}
	for _, mention := range m.Mentions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO room_mentions (message_id, first_message_id, member_id, start, length) VALUES (?, ?, ?, ?, ?)`,
			id, id, mention.MemberID, mention.Start, mention.Length); err != nil {
			return mapConstraint(err, ErrNotFound)
		}
	}
	return nil
}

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

func (d *DB) MentionOrigins(ctx context.Context, member domain.MemberID, runs []domain.RunID) (map[string]string, error) {
	within, err := json.Marshal(runs)
	if err != nil {
		return nil, fmt.Errorf("store: list the origins of mentions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT message_id, first_message_id FROM room_mentions WHERE member_id = ? AND message_id IN (
		SELECT id FROM room_messages WHERE `+unseenMention+` AND run_id IN (SELECT value FROM json_each(?)))`,
		member, member, RoomMessageCancelled, AgentQueued, string(within))
	if err != nil {
		return nil, fmt.Errorf("store: list the origins of mentions of %s: %w", member, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	out := map[string]string{}
	for rows.Next() {
		var message, first string
		if err := rows.Scan(&message, &first); err != nil {
			return nil, fmt.Errorf("store: list the origins of mentions of %s: %w", member, err)
		}
		out[message] = first
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list the origins of mentions of %s: %w", member, err)
	}
	return out, nil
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
