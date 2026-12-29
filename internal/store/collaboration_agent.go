package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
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
	// A message reads taken or delivered before the agent accepts it, so a
	// refusal still settles it as not sent, no longer handed to the agent.
	// One the agent accepted reads taken until the write handing it over
	// records its end.
	var res sql.Result
	if failure == nil {
		res, err = d.db.ExecContext(ctx, `UPDATE room_messages SET agent_delivery = CASE agent_delivery WHEN ? THEN ? ELSE ? END, updated_at = ?
			WHERE id = ? AND state IN (?, ?) AND agent_delivery IN ('', ?, ?, ?)`,
			AgentTaken, AgentTaken, AgentDelivered, now, id, RoomMessageSent, RoomMessageUncertain, AgentQueued, AgentTaken, AgentDelivered)
	} else {
		failureJSON, marshalErr := marshalCollaborationJSON(failure, "")
		if marshalErr != nil {
			return false, fmt.Errorf("store: settle room message delivery failure: %w", marshalErr)
		}
		res, err = d.db.ExecContext(ctx, `UPDATE room_messages SET state = ?, agent_delivery = '', failure = ?, updated_at = ?
			WHERE id = ? AND state IN (?, ?) AND agent_delivery IN ('', ?, ?, ?)`,
			RoomMessageNotSent, nullableJSON(failureJSON), now, id, RoomMessageSent, RoomMessageUncertain, AgentQueued, AgentTaken, AgentDelivered)
	}
	if err != nil {
		return false, fmt.Errorf("store: settle room message %s delivery: %w", id, err)
	}
	return affected(res)
}

// MarkRoomMessageAgentUncertain records a steer that left the agent's queue
// for a write to the agent whose outcome is unknown. It returns false once
// the steer is no longer queued. One taken or delivered keeps that record,
// so it still reads as handed to the agent.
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
	res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET state = ?, agent_delivery = CASE agent_delivery WHEN ? THEN '' ELSE agent_delivery END, failure = ?, updated_at = ?
		WHERE id = ? AND state = ? AND agent_delivery IN (?, ?, ?)`,
		RoomMessageUncertain, AgentQueued, nullableJSON(failureJSON), now, id, RoomMessageSent, AgentQueued, AgentTaken, AgentDelivered)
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

// UnconfirmRoomMessages records each message an earlier server process took
// for its agent before before, but did not record written to it, as
// uncertain with failure: the write may not have happened.
func (d *DB) UnconfirmRoomMessages(ctx context.Context, before time.Time, failure *RoomMessageFailure) ([]string, error) {
	beforeN, err := encodeTime(before)
	if err != nil {
		return nil, err
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	failureJSON, err := marshalCollaborationJSON(failure, "")
	if err != nil {
		return nil, fmt.Errorf("store: unconfirm room messages: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `UPDATE room_messages SET state = ?, agent_delivery = '', failure = ?, updated_at = ?
		WHERE state IN (?, ?) AND agent_delivery = ? AND updated_at < ? RETURNING id`,
		RoomMessageUncertain, nullableJSON(failureJSON), now, RoomMessageSent, RoomMessageUncertain, AgentTaken, beforeN)
	if err != nil {
		return nil, fmt.Errorf("store: unconfirm room messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: unconfirm room messages: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: unconfirm room messages: %w", err)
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
	rows, err := d.db.QueryContext(ctx, `SELECT `+roomMessageSelect+` FROM room_messages
		WHERE state = ? AND agent_delivery = ? AND updated_at < ? ORDER BY created_at, rowid`,
		RoomMessageSent, AgentQueued, beforeN)
	if err != nil {
		return nil, fmt.Errorf("store: list queued room messages: %w", err)
	}
	return collect(rows, scanRoomMessage)
}

// MarkRoomMessageWaiting records message id as sent at and waiting for the
// agent, with the cause its session holds it for, in one write. Only a claim
// nothing has settled yet, uncertain with no failure and no delivery, or a
// message already waiting is recorded so; it reports false for any other.
func (d *DB) MarkRoomMessageWaiting(ctx context.Context, id string, at time.Time, cause string) (bool, error) {
	if id == "" {
		return false, errors.New("store: mark room message waiting: id is required")
	}
	atN, err := encodeTime(at)
	if err != nil {
		return false, err
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	res, err := d.db.ExecContext(ctx, `UPDATE room_messages SET
		delivered_at = CASE state WHEN ? THEN delivered_at ELSE ? END,
		state = ?, agent_delivery = ?, cause = ?, updated_at = ?
		WHERE id = ? AND (state = ? AND agent_delivery = ?
			OR state = ? AND agent_delivery = '' AND failure IS NULL)`,
		RoomMessageSent, atN,
		RoomMessageSent, AgentQueued, cause, now,
		id, RoomMessageSent, AgentQueued, RoomMessageUncertain)
	if err != nil {
		return false, fmt.Errorf("store: mark room message %s waiting: %w", id, err)
	}
	return affected(res)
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
	rows, err := d.db.QueryContext(ctx, `SELECT `+roomMessageSelect+` FROM room_messages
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

// SteerFailure is what the sender of a message reads when actor may not
// steer target: ProtectedFailure for a protected session, and steer_denied
// with the rule otherwise. It is nil when actor may.
func SteerFailure(actor permissions.Actor, target permissions.Target) *RoomMessageFailure {
	denied := permissions.Check(permissions.Steer, actor, target)
	switch {
	case denied == nil:
		return nil
	case target.Protected:
		protected := ProtectedFailure
		return &protected
	}
	return &RoomMessageFailure{Code: "steer_denied", Message: denied.Error()}
}

// SteerRefusedError is a message the take refused because its sender may
// not steer its session now; Failure is what the sender reads.
type SteerRefusedError struct {
	Failure RoomMessageFailure
}

func (e *SteerRefusedError) Error() string { return e.Failure.Message }

// takeFailure is why message id may not reach its session's agent now:
// SteerFailure on its sender and session as stored now, under the
// workspace's steering policy, or access_revoked once the sender is no
// member. It is nil when the message may.
func takeFailure(ctx context.Context, tx *sql.Tx, id string) (*RoomMessageFailure, error) {
	var (
		protected   bool
		steerOthers string
		sender      domain.MemberID
		runID       domain.RunID
	)
	err := tx.QueryRowContext(ctx, `SELECT r.protected, w.steer_others, m.actor_id, m.run_id
		FROM room_messages m JOIN visible_runs r ON r.id = m.run_id JOIN workspaces w ON w.id = r.workspace_id
		WHERE m.id = ?`, id).Scan(&protected, &steerOthers, &sender, &runID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	}
	run, err := protectionTarget(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	actor, err := steerActor(ctx, tx, sender)
	if err != nil {
		return nil, err
	}
	if actor == nil {
		return &RoomMessageFailure{Code: "access_revoked", Message: ErrNotFound.Error()}, nil
	}
	target := permissions.RunTarget(run, steerOthers)
	target.Protected = protected
	return SteerFailure(*actor, target), nil
}

// protectionTarget reads the workspaces and owner of run id, all
// maySteerProtected needs.
func protectionTarget(ctx context.Context, tx *sql.Tx, id domain.RunID) (*domain.Run, error) {
	run := &domain.Run{ID: id}
	if err := tx.QueryRowContext(ctx, `SELECT workspace_id, member_id FROM visible_runs WHERE id = ?`, id).Scan(&run.WorkspaceID, &run.MemberID); err != nil {
		return nil, fmt.Errorf("read session %s: %w", id, err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id FROM run_repos WHERE run_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, fmt.Errorf("read the repositories of session %s: %w", id, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var repo domain.RunRepo
		if err := rows.Scan(&repo.WorkspaceID); err != nil {
			return nil, fmt.Errorf("read the repositories of session %s: %w", id, err)
		}
		run.Extras = append(run.Extras, repo)
	}
	return run, rows.Err()
}

// maySteerProtected reports whether member may steer run while it is
// protected, by permissions.Steer on the member as stored now: as the
// session's owner with the collaborator role, or as an admin.
func maySteerProtected(ctx context.Context, tx *sql.Tx, member domain.MemberID, run *domain.Run) (bool, error) {
	actor, err := steerActor(ctx, tx, member)
	if actor == nil || err != nil {
		return false, err
	}
	target := permissions.RunTarget(run, "")
	target.Protected = true
	return permissions.Check(permissions.Steer, *actor, target) == nil, nil
}

// steerActor is member as stored now, with their role and workspaces; nil
// once they are no member.
func steerActor(ctx context.Context, tx *sql.Tx, member domain.MemberID) (*permissions.Actor, error) {
	actor := &permissions.Actor{ID: member}
	err := tx.QueryRowContext(ctx, `SELECT role FROM members WHERE id = ? AND pending = 0 AND merged_into = ''`, member).Scan(&actor.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if actor.Access, err = memberWorkspaces(ctx, tx, member); err != nil {
		return nil, err
	}
	return actor, nil
}

// TakeRoomMessage records that message id is handed to its session's agent
// now; a person's message reaches the agent only through this write. Only
// a message MarkRoomMessageWaiting recorded waiting, sent and queued for
// the agent, is taken. It reports false, writing nothing, once the message
// no longer waits, ErrProtected once its session is protected and its
// sender may not steer it so, and a SteerRefusedError once its sender may
// not steer it otherwise, as the sender and the workspace's steering policy
// are stored now. The message reads taken
// until ConfirmRoomMessage records that the agent accepted it.
func (d *DB) TakeRoomMessage(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, errors.New("store: take room message: id is required")
	}
	return d.handOver(ctx, "take", id, func(now int64) (string, []any) {
		return `UPDATE room_messages SET agent_delivery = ?, updated_at = ?
			WHERE id = ? AND state = ? AND agent_delivery = ?`,
			[]any{AgentTaken, now, id, RoomMessageSent, AgentQueued}
	})
}

// GiveBackRoomMessage has message id, which TakeRoomMessage took and the
// agent did not get, wait for the agent again. It reports ErrProtected and
// SteerRefusedError, writing nothing, as TakeRoomMessage does.
func (d *DB) GiveBackRoomMessage(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, errors.New("store: give back room message: id is required")
	}
	return d.handOver(ctx, "give back", id, func(now int64) (string, []any) {
		return `UPDATE room_messages SET agent_delivery = CASE state WHEN ? THEN ? ELSE '' END, updated_at = ?
			WHERE id = ? AND state IN (?, ?) AND agent_delivery = ?`,
			[]any{RoomMessageSent, AgentQueued, now, id, RoomMessageSent, RoomMessageUncertain, AgentTaken}
	})
}

// handOver runs the update write builds at now when message id's sender may
// steer its session now.
func (d *DB) handOver(ctx context.Context, what, id string, write func(now int64) (string, []any)) (bool, error) {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: %s room message %s: begin: %w", what, id, err)
	}
	defer func() { _ = tx.Rollback() }()
	failure, err := takeFailure(ctx, tx, id)
	if err != nil {
		return false, fmt.Errorf("store: %s room message %s: %w", what, id, err)
	}
	switch {
	case failure == nil:
	case *failure == ProtectedFailure:
		return false, ErrProtected
	default:
		return false, &SteerRefusedError{Failure: *failure}
	}
	update, args := write(now)
	res, err := tx.ExecContext(ctx, update, args...)
	if err != nil {
		return false, fmt.Errorf("store: %s room message %s: %w", what, id, err)
	}
	done, err := affected(res)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: %s room message %s: commit: %w", what, id, err)
	}
	return done, nil
}

// ConfirmRoomMessage records that the write handing taken message id to its
// agent is done.
func (d *DB) ConfirmRoomMessage(ctx context.Context, id string) error {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	if _, err := d.db.ExecContext(ctx, `UPDATE room_messages SET agent_delivery = ?, updated_at = ?
		WHERE id = ? AND state IN (?, ?) AND agent_delivery = ?`,
		AgentDelivered, now, id, RoomMessageSent, RoomMessageUncertain, AgentTaken); err != nil {
		return fmt.Errorf("store: confirm room message %s: %w", id, err)
	}
	return nil
}

func affected(res sql.Result) (bool, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: rows affected: %w", err)
	}
	return n > 0, nil
}
