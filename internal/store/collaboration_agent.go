package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func (d *DB) MarkRoomMessageAgentQueued(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, errors.New("store: mark room message queued: id is required")
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET agent_delivery = ?, updated_at = ?
		WHERE id = ? AND state = ? AND agent_delivery = ''`, AgentQueued, now, id, RoomMessageSent)
	if err != nil {
		return false, fmt.Errorf("store: mark room message %s queued: %w", id, err)
	}
	return affected(res)
}

// A session can settle the steer before the room records the send, while the
// row is still the claim's uncertain state; both orders end in the same row.
func (d *DB) SettleRoomMessageAgentDelivery(ctx context.Context, id string, failure *RoomMessageFailure) (bool, error) {
	if id == "" {
		return false, errors.New("store: settle room message delivery: id is required")
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	var res sql.Result
	if failure == nil {
		res, err = d.db.ExecContext(ctx, `UPDATE room_messages SET agent_delivery = ?, updated_at = ?
			WHERE id = ? AND state IN (?, ?) AND agent_delivery IN ('', ?)`,
			AgentDelivered, now, id, RoomMessageSent, RoomMessageUncertain, AgentQueued)
	} else {
		failureJSON, marshalErr := marshalCollaborationJSON(failure, "")
		if marshalErr != nil {
			return false, fmt.Errorf("store: settle room message delivery failure: %w", marshalErr)
		}
		res, err = d.db.ExecContext(ctx, `UPDATE room_messages SET state = ?, failure = ?, updated_at = ?
			WHERE id = ? AND state IN (?, ?) AND agent_delivery IN ('', ?)`,
			RoomMessageNotSent, nullableJSON(failureJSON), now, id, RoomMessageSent, RoomMessageUncertain, AgentQueued)
	}
	if err != nil {
		return false, fmt.Errorf("store: settle room message %s delivery: %w", id, err)
	}
	return affected(res)
}

// MarkRoomMessageAgentUncertain records a steer that left the agent's queue
// for a write to the agent whose outcome is unknown. It returns false once
// the steer is no longer queued.
func (d *DB) MarkRoomMessageAgentUncertain(ctx context.Context, id string, failure *RoomMessageFailure) (bool, error) {
	if id == "" {
		return false, errors.New("store: mark room message uncertain: id is required")
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	failureJSON, err := marshalCollaborationJSON(failure, "")
	if err != nil {
		return false, fmt.Errorf("store: mark room message uncertain: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET state = ?, agent_delivery = '', failure = ?, updated_at = ?
		WHERE id = ? AND state = ? AND agent_delivery = ?`,
		RoomMessageUncertain, nullableJSON(failureJSON), now, id, RoomMessageSent, AgentQueued)
	if err != nil {
		return false, fmt.Errorf("store: mark room message %s uncertain: %w", id, err)
	}
	return affected(res)
}

// Agent sessions end with the server process, so a steer still queued at
// startup can never reach its agent.
func (d *DB) DropAgentQueuedRoomMessages(ctx context.Context, failure *RoomMessageFailure) ([]string, error) {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	failureJSON, err := marshalCollaborationJSON(failure, "")
	if err != nil {
		return nil, fmt.Errorf("store: drop queued room messages: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `UPDATE room_messages SET state = ?, failure = ?, updated_at = ?
		WHERE state = ? AND agent_delivery = ? RETURNING id`,
		RoomMessageNotSent, nullableJSON(failureJSON), now, RoomMessageSent, AgentQueued)
	if err != nil {
		return nil, fmt.Errorf("store: drop queued room messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: drop queued room messages: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: drop queued room messages: %w", err)
	}
	return ids, nil
}

// ListAgentQueuedRoomMessages lists the steers that were queued behind an
// agent turn before before, oldest first.
func (d *DB) ListAgentQueuedRoomMessages(ctx context.Context, before time.Time) ([]*RoomMessage, error) {
	beforeN, err := encodeTime(before)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+roomMessageCols+` FROM room_messages
		WHERE state = ? AND agent_delivery = ? AND updated_at < ? ORDER BY created_at, rowid`,
		RoomMessageSent, AgentQueued, beforeN)
	if err != nil {
		return nil, fmt.Errorf("store: list queued room messages: %w", err)
	}
	return collect(rows, scanRoomMessage)
}

func (d *DB) MarkRoomMessageAwaiting(ctx context.Context, id, cause string) (bool, error) {
	if id == "" {
		return false, errors.New("store: mark room message awaiting: id is required")
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET agent_delivery = ?, cause = ?, updated_at = ?
		WHERE id = ? AND state = ? AND agent_delivery IN ('', ?)`, AgentQueued, cause, now, id, RoomMessageSent, AgentQueued)
	if err != nil {
		return false, fmt.Errorf("store: mark room message %s awaiting: %w", id, err)
	}
	return affected(res)
}

func (d *DB) HoldRoomMessageAgain(ctx context.Context, id, cause string) error {
	if id == "" {
		return errors.New("store: hold room message again: id is required")
	}
	if _, err := d.db.ExecContext(ctx, `UPDATE room_messages SET cause = ? WHERE id = ? AND state = ? AND agent_delivery = ?`,
		cause, id, RoomMessageSent, AgentQueued); err != nil {
		return fmt.Errorf("store: hold room message %s again: %w", id, err)
	}
	return nil
}

func (d *DB) ListAwaitingRoomMessages(ctx context.Context, run domain.RunID) ([]*RoomMessage, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+roomMessageCols+` FROM room_messages
		WHERE run_id = ? AND state = ? AND agent_delivery = ? AND cause <> '' ORDER BY created_at, rowid`,
		run, RoomMessageSent, AgentQueued)
	if err != nil {
		return nil, fmt.Errorf("store: list the messages %s holds: %w", run, err)
	}
	return collect(rows, scanRoomMessage)
}

// TakeBackRoomMessage leaves agent_delivery as it was: every reader of a
// queued message also requires the state sent.
func (d *DB) TakeBackRoomMessage(ctx context.Context, id string, by domain.MemberID, at time.Time) error {
	if id == "" || by == "" {
		return errors.New("store: take back room message: id and member are required")
	}
	decidedAt, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: take back room message %s: %w", id, err)
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return fmt.Errorf("store: take back room message %s: %w", id, err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET state = ?, decided_by = ?, decided_at = ?, updated_at = ?
		WHERE id = ? AND actor_id = ? AND state = ? AND agent_delivery = ? AND cause <> ''`,
		RoomMessageCancelled, by, decidedAt, now, id, by, RoomMessageSent, AgentQueued)
	if err != nil {
		return fmt.Errorf("store: take back room message %s: %w", id, err)
	}
	taken, err := affected(res)
	if err != nil || taken {
		return err
	}
	m, err := d.GetRoomMessage(ctx, id)
	if err != nil {
		return err
	}
	if m.ActorID != by {
		return fmt.Errorf("store: take back room message %s: only its author may: %w", id, ErrConflict)
	}
	return fmt.Errorf("store: take back room message %s: it no longer waits for the agent: %w", id, ErrConflict)
}

// CancelWithheldRoomMessages leaves agent_delivery as it was, as
// TakeBackRoomMessage does. A message the agent took, whose delivery is not
// recorded yet, is not among ids.
func (d *DB) CancelWithheldRoomMessages(ctx context.Context, run domain.RunID, ids []string, by domain.MemberID, at time.Time) ([]*RoomMessage, error) {
	if run == "" || by == "" {
		return nil, errors.New("store: cancel withheld room messages: session and member are required")
	}
	decidedAt, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: cancel withheld room messages: %w", err)
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("store: cancel withheld room messages: %w", err)
	}
	failureJSON, err := marshalCollaborationJSON(&ProtectedFailure, "")
	if err != nil {
		return nil, fmt.Errorf("store: cancel withheld room messages: %w", err)
	}
	var cancelled []*RoomMessage
	for _, id := range ids {
		res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET state = ?, decided_by = ?, decided_at = ?, failure = ?, updated_at = ?
			WHERE id = ? AND run_id = ? AND state = ? AND agent_delivery = ?`,
			RoomMessageCancelled, by, decidedAt, nullableJSON(failureJSON), now, id, run, RoomMessageSent, AgentQueued)
		if err != nil {
			return cancelled, fmt.Errorf("store: cancel withheld room message %s: %w", id, err)
		}
		changed, err := affected(res)
		if err != nil {
			return cancelled, err
		}
		if !changed {
			continue
		}
		m, err := d.GetRoomMessage(ctx, id)
		if err != nil {
			return cancelled, err
		}
		cancelled = append(cancelled, m)
	}
	return cancelled, nil
}

func affected(res sql.Result) (bool, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: rows affected: %w", err)
	}
	return n > 0, nil
}
