package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The states of a wake: claimed, starting and running are live, the
// others are how it ended.
const (
	WakeClaimed     = "claimed"
	WakeStarting    = "starting"
	WakeRunning     = "running"
	WakeDone        = "done"
	WakeFailed      = "failed"
	WakeCancelled   = "cancelled"
	WakeInterrupted = "interrupted"
	WakeOverBudget  = "over_budget"
	WakeStopped     = "stopped"
	WakeSkipped     = "skipped"
)

// The outcomes of a call a wake made. A park or a refusal counts toward
// stopping the wake; a read or a recorded pick ends a run of them.
const (
	WakeCallParked   = "parked"
	WakeCallRefused  = "refused"
	WakeCallRead     = "read"
	WakeCallRecorded = "recorded"
)

// MaxWakeAttempts is how many times an event is returned for another wake
// before it goes to the inbox.
const MaxWakeAttempts = 3

// maxWakeTried is how many parked or refused calls a wake keeps.
const maxWakeTried = 10

// maxWakeReply is how much of a wake's last reply is kept.
const maxWakeReply = 64 << 10

// WakeTry is a call a wake made that needed the member: its method, how it
// ended, and the server's reason.
type WakeTry struct {
	Method  string `json:"method"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// Wake is one wake turn of a member, keyed by the batch it was woken for.
type Wake struct {
	BatchID, Agent, ExecIdentity, Ended, EndReason, Error, Reply string
	Member                                                       domain.MemberID
	State                                                        string
	ClaimedAt                                                    time.Time
	StartedAt, SentAt, EndedAt, SeenAt                           *time.Time
	// InRow and Stopped count the parked or refused calls in a row and in
	// all; ToolCalls counts every call.
	InRow, Stopped, ToolCalls, PromptBytes int
	// Attempt counts the starts of the wake; a busy Assistant sends it back
	// to claimed for another.
	Attempt int
	// StopState and StopReason are how a live wake ends once its one-off
	// has stopped: set by a cancel or the breaker, "" for none.
	StopState, StopReason string
	Tried                 []WakeTry
	Cards                 []string
	// TreeRoot and Level are its batch's; Due is when the batch closed,
	// or its not_before when later.
	TreeRoot domain.RunID
	Level    string
	Due      time.Time
}

// WakeStart is what StartWake did: Started, as try Attempt of the wake,
// with Used wakes counted in the window, or the State the wake ended in
// instead.
type WakeStart struct {
	Started bool
	Attempt int
	Used    int
	State   string
}

// WakeEnd is how a wake ends: its state and fields, and where each of its
// woken events not in Handled goes: back to open after NotBefore with one
// more attempt (the inbox past MaxWakeAttempts), the inbox, or over budget.
// Refund removes its charge, unless its prompt was sent.
type WakeEnd struct {
	State, Ended, Reason, Error, Agent, Reply string
	Unhandled                                 string
	// Notice is the topic of the push the end calls for, "" for none.
	Notice string
	// Hold, when set, holds the member's wakes from the end on.
	Hold      *WakeHold
	NotBefore *time.Time
	Handled   []string
	Refund    bool
	// Unsent says the prompt marked sent was never written: Refund then
	// also refunds it and drops the budget push its send queued.
	Unsent bool
	// Attempt, when set, ends only that try of the wake, and From, when
	// set, only a wake in that state.
	Attempt int
	From    string
}

// Why a member's wakes are held.
const (
	WakeHoldSignedOut   = "signed_out"
	WakeHoldUnsupported = "unsupported"
	WakeHoldUsageLimit  = "usage_limit"
)

// WakeHold is why no wake starts for Member: Error is the real error, as
// is, and Until is set for a usage limit only; the others end on a sign-in
// or an agent change.
type WakeHold struct {
	Member domain.MemberID
	Reason string
	Agent  string
	Error  string
	Since  time.Time
	Until  *time.Time
}

// HoldWakes records h, replacing the member's hold.
func (d *DB) HoldWakes(ctx context.Context, h WakeHold) error {
	if err := holdWakes(ctx, d.db, h); err != nil {
		return fmt.Errorf("store: hold wakes of %s: %w", h.Member, err)
	}
	return nil
}

func holdWakes(ctx context.Context, q execer, h WakeHold) error {
	since, err := encodeTime(h.Since)
	if err != nil {
		return err
	}
	until, err := encodeTimePtr(h.Until)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO assistant_wake_holds (member_id, reason, agent, error, since, until) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (member_id) DO UPDATE SET reason = excluded.reason, agent = excluded.agent, error = excluded.error,
			since = excluded.since, until = excluded.until`,
		h.Member, h.Reason, h.Agent, h.Error, since, until)
	return mapConstraint(err, ErrNotFound)
}

// WakeHold returns member's hold, nil for none.
func (d *DB) WakeHold(ctx context.Context, member domain.MemberID) (*WakeHold, error) {
	h := WakeHold{Member: member}
	var since int64
	var until *int64
	err := d.db.QueryRowContext(ctx, `SELECT reason, agent, error, since, until FROM assistant_wake_holds WHERE member_id = ?`, member).
		Scan(&h.Reason, &h.Agent, &h.Error, &since, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: wake hold of %s: %w", member, err)
	}
	h.Since, h.Until = decodeTime(since), decodeTimePtr(until)
	return &h, nil
}

// WakeHolds lists every member's hold.
func (d *DB) WakeHolds(ctx context.Context) ([]*WakeHold, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT member_id, reason, agent, error, since, until FROM assistant_wake_holds ORDER BY since, member_id`)
	if err != nil {
		return nil, fmt.Errorf("store: wake holds: %w", err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*WakeHold, error) {
		var h WakeHold
		var since int64
		var until *int64
		if serr := row.Scan(&h.Member, &h.Reason, &h.Agent, &h.Error, &since, &until); serr != nil {
			return nil, serr
		}
		h.Since, h.Until = decodeTime(since), decodeTimePtr(until)
		return &h, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: wake holds: %w", err)
	}
	return out, nil
}

// ReleaseWakeHold removes h, read before, unless another hold of its
// member replaced it since, even one that differs from it only in its end
// or error.
func (d *DB) ReleaseWakeHold(ctx context.Context, h *WakeHold) error {
	since, err := encodeTime(h.Since)
	if err != nil {
		return fmt.Errorf("store: release wake hold of %s: %w", h.Member, err)
	}
	until, err := encodeTimePtr(h.Until)
	if err != nil {
		return fmt.Errorf("store: release wake hold of %s: %w", h.Member, err)
	}
	if _, err = d.db.ExecContext(ctx, `DELETE FROM assistant_wake_holds
		WHERE member_id = ? AND reason = ? AND agent = ? AND error = ? AND since = ? AND until IS ?`,
		h.Member, h.Reason, h.Agent, h.Error, since, until); err != nil {
		return fmt.Errorf("store: release wake hold of %s: %w", h.Member, err)
	}
	return nil
}

const wakeCols = `batch_id, member_id, state, agent, exec_identity, claimed_at, started_at, sent_at, ended_at, ended, end_reason, error,
	reply, in_row, stopped_calls, tool_calls, prompt_bytes, tried, cards, seen_at, attempt, stop_state, stop_reason,
	(SELECT tree_root FROM wake_batches b WHERE b.id = batch_id), (SELECT level FROM wake_batches b WHERE b.id = batch_id),
	(SELECT MAX(COALESCE(closed_at, 0), COALESCE(not_before, 0)) FROM wake_batches b WHERE b.id = batch_id)`

func scanWake(row interface{ Scan(...any) error }) (*Wake, error) {
	var w Wake
	var claimed int64
	var started, sent, ended, seen *int64
	var tried, cards string
	var due int64
	if err := row.Scan(&w.BatchID, &w.Member, &w.State, &w.Agent, &w.ExecIdentity, &claimed, &started, &sent, &ended, &w.Ended,
		&w.EndReason, &w.Error, &w.Reply, &w.InRow, &w.Stopped, &w.ToolCalls, &w.PromptBytes, &tried, &cards, &seen, &w.Attempt, &w.StopState, &w.StopReason,
		&w.TreeRoot, &w.Level, &due); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(tried), &w.Tried); err != nil {
		return nil, fmt.Errorf("wake %s tried: %w", w.BatchID, err)
	}
	if err := json.Unmarshal([]byte(cards), &w.Cards); err != nil {
		return nil, fmt.Errorf("wake %s cards: %w", w.BatchID, err)
	}
	w.ClaimedAt, w.Due = decodeTime(claimed), decodeTime(due)
	w.StartedAt, w.SentAt, w.EndedAt, w.SeenAt = decodeTimePtr(started), decodeTimePtr(sent), decodeTimePtr(ended), decodeTimePtr(seen)
	return &w, nil
}

// DueWakeBatches lists up to limit closed batches no wake has claimed whose
// not_before has passed at now, each member's first only: blocking first,
// then the earliest deadline, then the oldest.
func (d *DB) DueWakeBatches(ctx context.Context, now time.Time, limit int) ([]*WakeBatch, error) {
	at, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: due wake batches: %w", err)
	}
	const order = `blocking DESC, deadline IS NULL, deadline, closed_at, id`
	rows, err := d.db.QueryContext(ctx, `SELECT `+wakeBatchCols+` FROM (SELECT *, ROW_NUMBER() OVER (PARTITION BY member_id ORDER BY `+order+`) AS n
			FROM wake_batches b WHERE state = ? AND tree_root != '' AND (not_before IS NULL OR not_before <= ?)
				AND NOT EXISTS (SELECT 1 FROM assistant_wakes w WHERE w.batch_id = b.id))
		WHERE n = 1 ORDER BY `+order+` LIMIT ?`, WakeBatchClosed, at, limit)
	if err != nil {
		return nil, fmt.Errorf("store: due wake batches: %w", err)
	}
	out, err := collect(rows, scanWakeBatch)
	if err != nil {
		return nil, fmt.Errorf("store: due wake batches: %w", err)
	}
	return out, nil
}

// ClaimWake records the wake of closed batch, claimed at at, and moves the
// batch's open events to woken, settling those that no longer need the
// member as StartWake does: ErrConflict when the batch is still open, has
// no session tree, is held back past at or is already claimed,
// ErrNotFound when there is none.
func (d *DB) ClaimWake(ctx context.Context, batch string, at time.Time) (*Wake, error) {
	when, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: claim wake %s: %w", batch, err)
	}
	var w *Wake
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		b, berr := scanWakeBatch(tx.QueryRowContext(ctx, `SELECT `+wakeBatchCols+` FROM wake_batches WHERE id = ?`, batch))
		if berr != nil {
			return mapNoRows(berr)
		}
		if b.State != WakeBatchClosed || b.TreeRoot == "" || b.NotBefore != nil && b.NotBefore.After(at) {
			return ErrConflict
		}
		if _, berr = tx.ExecContext(ctx, `INSERT INTO assistant_wakes (batch_id, member_id, state, claimed_at, claim_seq)
			VALUES (?1, ?2, ?3, ?4, COALESCE((SELECT seq FROM assistant_wake_revokes WHERE member_id = ?2), 0))`,
			batch, b.MemberID, WakeClaimed, when); berr != nil {
			return mapConstraint(berr, ErrNotFound)
		}
		if _, berr = tx.ExecContext(ctx, `UPDATE member_events SET state = ? WHERE batch_id = ? AND state = ?`,
			MemberEventWoken, batch, MemberEventOpen); berr != nil {
			return berr
		}
		if berr = settleStaleWoken(ctx, tx, batch, at); berr != nil {
			return berr
		}
		w, berr = scanWake(tx.QueryRowContext(ctx, `SELECT `+wakeCols+` FROM assistant_wakes WHERE batch_id = ?`, batch))
		return berr
	})
	if err != nil {
		return nil, fmt.Errorf("store: claim wake %s: %w", batch, err)
	}
	return w, nil
}

// GetWake returns the wake of batch, ErrNotFound for none.
func (d *DB) GetWake(ctx context.Context, batch string) (*Wake, error) {
	w, err := scanWake(d.db.QueryRowContext(ctx, `SELECT `+wakeCols+` FROM assistant_wakes WHERE batch_id = ?`, batch))
	if err != nil {
		return nil, fmt.Errorf("store: wake %s: %w", batch, mapNoRows(err))
	}
	return w, nil
}

func (d *DB) wakesWhere(ctx context.Context, where string, args ...any) ([]*Wake, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+wakeCols+` FROM assistant_wakes WHERE `+where+` ORDER BY claimed_at, batch_id`, args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanWake)
}

// ClaimedWakes lists the wakes claimed and not started, oldest first.
func (d *DB) ClaimedWakes(ctx context.Context) ([]*Wake, error) {
	out, err := d.wakesWhere(ctx, `state = ?`, WakeClaimed)
	if err != nil {
		return nil, fmt.Errorf("store: claimed wakes: %w", err)
	}
	return out, nil
}

// LiveWakes lists the wakes starting or running, oldest first.
func (d *DB) LiveWakes(ctx context.Context) ([]*Wake, error) {
	out, err := d.wakesWhere(ctx, `state IN (?, ?)`, WakeStarting, WakeRunning)
	if err != nil {
		return nil, fmt.Errorf("store: live wakes: %w", err)
	}
	return out, nil
}

// MemberWakes lists member's wakes claimed at or after since, oldest first.
func (d *DB) MemberWakes(ctx context.Context, member domain.MemberID, since time.Time) ([]*Wake, error) {
	at, err := encodeTime(since)
	if err != nil {
		return nil, fmt.Errorf("store: wakes of %s: %w", member, err)
	}
	out, err := d.wakesWhere(ctx, `member_id = ? AND claimed_at >= ?`, member, at)
	if err != nil {
		return nil, fmt.Errorf("store: wakes of %s: %w", member, err)
	}
	return out, nil
}

// StartWake moves batch's claimed wake to starting and charges it to the
// wake budget, in one transaction. With no woken event left it ends the
// wake skipped, charging nothing; past limit it ends it over budget with
// its events. ErrConflict when the wake is not claimed or the member has a
// wake starting or running.
func (d *DB) StartWake(ctx context.Context, batch string, at time.Time, limit int) (WakeStart, error) {
	when, err := encodeTime(at)
	if err != nil {
		return WakeStart{}, fmt.Errorf("store: start wake %s: %w", batch, err)
	}
	var out WakeStart
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		var member domain.MemberID
		var state string
		if terr := tx.QueryRowContext(ctx, `SELECT member_id, state FROM assistant_wakes WHERE batch_id = ?`, batch).Scan(&member, &state); terr != nil {
			return mapNoRows(terr)
		}
		if state != WakeClaimed {
			return ErrConflict
		}
		var live bool
		if terr := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_wakes WHERE member_id = ? AND state IN (?, ?))`,
			member, WakeStarting, WakeRunning).Scan(&live); terr != nil {
			return terr
		}
		if live {
			return ErrConflict
		}
		held, herr := wakeHeld(ctx, tx, batch, at)
		if herr != nil {
			return herr
		}
		if held != nil {
			return held
		}
		if terr := settleStaleWoken(ctx, tx, batch, at); terr != nil {
			return terr
		}
		var left int
		if terr := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_events WHERE batch_id = ? AND state = ?`, batch, MemberEventWoken).Scan(&left); terr != nil {
			return terr
		}
		if left == 0 {
			out.State = WakeSkipped
			if _, terr := tx.ExecContext(ctx, `UPDATE assistant_wakes SET state = ?, ended_at = ?, end_reason = ? WHERE batch_id = ?`,
				WakeSkipped, when, "nothing left to prepare", batch); terr != nil {
				return terr
			}
			return dropWakeCloses(ctx, tx, member)
		}
		charged, used, terr := chargeBudget(ctx, tx, BudgetCharge{Member: member, Kind: BudgetWake, Ref: batch, At: at}, limit)
		if terr != nil {
			return terr
		}
		out.Used = used
		if !charged {
			out.State = WakeOverBudget
			if _, terr = tx.ExecContext(ctx, `UPDATE assistant_wakes SET state = ?, ended_at = ?, end_reason = ? WHERE batch_id = ?`,
				WakeOverBudget, when, fmt.Sprintf("the daily limit of %d was reached", limit), batch); terr != nil {
				return terr
			}
			if terr = addWakePush(ctx, tx, batch, WakePush{Topic: WakeNoticeBudgetOver}); terr != nil {
				return terr
			}
			if _, terr = tx.ExecContext(ctx, `UPDATE member_events SET state = ?, handled_at = ? WHERE batch_id = ? AND state = ?`,
				MemberEventOverBudget, when, batch, MemberEventWoken); terr != nil {
				return terr
			}
			return dropWakeCloses(ctx, tx, member)
		}
		if terr = tx.QueryRowContext(ctx, `UPDATE assistant_wakes SET state = ?, started_at = ?, attempt = attempt + 1 WHERE batch_id = ? RETURNING attempt`,
			WakeStarting, when, batch).Scan(&out.Attempt); terr != nil {
			return mapConstraint(terr, ErrNotFound)
		}
		out.Started, out.State = true, WakeStarting
		return nil
	})
	if err != nil {
		return WakeStart{}, fmt.Errorf("store: start wake %s: %w", batch, err)
	}
	return out, nil
}

// RequeueWake moves try attempt of batch's wake from starting back to
// claimed and refunds its charge: its one-off found the Assistant busy and
// sent nothing. A stop recorded on the try ends it at at instead.
// ErrConflict when the wake is not in that try.
func (d *DB) RequeueWake(ctx context.Context, batch string, attempt int, at time.Time) error {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var member domain.MemberID
		err := tx.QueryRowContext(ctx, `UPDATE assistant_wakes SET state = ?, started_at = NULL, exec_identity = ''
			WHERE batch_id = ? AND state = ? AND attempt = ? AND sent_at IS NULL AND stop_state = '' RETURNING member_id`,
			WakeClaimed, batch, WakeStarting, attempt).Scan(&member)
		if errors.Is(err, sql.ErrNoRows) {
			var stopped bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_wakes WHERE batch_id = ? AND state = ? AND attempt = ? AND stop_state <> '')`,
				batch, WakeStarting, attempt).Scan(&stopped); err != nil || !stopped {
				return cmp.Or(err, ErrConflict)
			}
			_, err = endWake(ctx, tx, batch, at, WakeEnd{State: WakeCancelled, Attempt: attempt, From: WakeStarting})
			return err
		}
		if err != nil {
			return err
		}
		return refundBudget(ctx, tx, member, BudgetWake, batch)
	})
	if err != nil {
		return fmt.Errorf("store: requeue wake %s: %w", batch, err)
	}
	return nil
}

// moveWake runs update, which must change exactly batch's wake, and
// reports ErrConflict when it changed none.
func (d *DB) moveWake(ctx context.Context, what, batch, update string, args ...any) error {
	res, err := d.db.ExecContext(ctx, update, args...)
	if err != nil {
		return fmt.Errorf("store: %s %s: %w", what, batch, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: %s %s: %w", what, batch, err)
	}
	if n != 1 {
		return fmt.Errorf("store: %s %s: %w", what, batch, ErrConflict)
	}
	return nil
}

// RecordWakeExec stores the exec identity of try attempt of batch's
// starting wake.
func (d *DB) RecordWakeExec(ctx context.Context, batch string, attempt int, identity string) error {
	return d.moveWake(ctx, "record the exec of wake", batch,
		`UPDATE assistant_wakes SET exec_identity = ? WHERE batch_id = ? AND state = ? AND attempt = ?`, identity, batch, WakeStarting, attempt)
}

// MarkWakeSent moves try attempt of batch's wake from starting to running,
// its prompt of promptBytes about to be sent at at, and records push, the
// push the send calls for, if any, to go once the wake ends. It decides against the member's Pause, Off,
// hold and revokes in the same transaction: a *WakeHeldError when one
// holds the wake, ErrConflict when the wake is not starting in that try or
// was stopped, as after a cancel. A wake none of whose needs is left, as
// after a closed question or a report the session moved past, ends skipped
// with its charge returned: ErrWakeNothingLeft. On any of these the one-off
// sends nothing.
func (d *DB) MarkWakeSent(ctx context.Context, batch string, attempt int, at time.Time, promptBytes int, push WakePush) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: mark turn %s sent: %w", batch, err)
	}
	nothingLeft := false
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		held, terr := wakeHeld(ctx, tx, batch, at)
		if terr != nil {
			return terr
		}
		if held != nil {
			return held
		}
		if terr = settleStaleWoken(ctx, tx, batch, at); terr != nil {
			return terr
		}
		var left int
		if terr = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_events WHERE batch_id = ? AND state = ?`, batch, MemberEventWoken).Scan(&left); terr != nil {
			return terr
		}
		if left == 0 {
			nothingLeft, terr = endWake(ctx, tx, batch, at, WakeEnd{State: WakeSkipped, Reason: "nothing left to prepare", Unhandled: MemberEventInbox,
				Refund: true, Attempt: attempt, From: WakeStarting})
			if terr == nil && !nothingLeft {
				terr = ErrConflict
			}
			return terr
		}
		res, terr := tx.ExecContext(ctx, `UPDATE assistant_wakes SET state = ?, sent_at = ?, prompt_bytes = ?
			WHERE batch_id = ? AND state = ? AND attempt = ? AND stop_state = ''`,
			WakeRunning, when, promptBytes, batch, WakeStarting, attempt)
		if terr != nil {
			return terr
		}
		if n, terr := res.RowsAffected(); terr != nil || n != 1 {
			return cmp.Or(terr, ErrConflict)
		}
		return addWakePush(ctx, tx, batch, push)
	})
	if err != nil {
		return fmt.Errorf("store: mark turn %s sent: %w", batch, err)
	}
	if nothingLeft {
		return ErrWakeNothingLeft
	}
	return nil
}

// NoteWakeCall counts a call of batch's running wake and reports the
// calls that needed the member in a row and in all after it: every
// outcome but read and recorded counts. It also reports whether this
// call stopped the wake: at MaxWakeInRow in a row or MaxWakeStopped in all
// it records the stop in the same write. A stopped wake counts no more
// calls: ErrConflict. card is the card a park raised, "" for none.
func (d *DB) NoteWakeCall(ctx context.Context, batch string, t WakeTry, card string) (WakeCalls, error) {
	var out WakeCalls
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		w, err := scanWake(tx.QueryRowContext(ctx, `SELECT `+wakeCols+` FROM assistant_wakes WHERE batch_id = ? AND state = ? AND stop_state = ''`,
			batch, WakeRunning))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		w.ToolCalls++
		switch t.Outcome {
		case WakeCallRead, WakeCallRecorded:
			w.InRow = 0
		default:
			w.InRow++
			w.Stopped++
			if len(w.Tried) < maxWakeTried {
				w.Tried = append(w.Tried, t)
			}
		}
		if card != "" {
			w.Cards = append(w.Cards, card)
		}
		tried, err := json.Marshal(w.Tried)
		if err != nil {
			return err
		}
		cards, err := json.Marshal(w.Cards)
		if err != nil {
			return err
		}
		out = WakeCalls{Member: w.Member, InRow: w.InRow, Total: w.Stopped}
		switch {
		case w.InRow >= MaxWakeInRow:
			out.Stopped = fmt.Sprintf("stopped after %d steps in a row needed you", MaxWakeInRow)
		case w.Stopped >= MaxWakeStopped:
			out.Stopped = fmt.Sprintf("stopped after %d steps needed you", MaxWakeStopped)
		}
		stopState := ""
		if out.Stopped != "" {
			stopState = WakeStopped
		}
		_, err = tx.ExecContext(ctx, `UPDATE assistant_wakes SET tool_calls = ?, in_row = ?, stopped_calls = ?, tried = ?, cards = ?,
				stop_state = ?, stop_reason = ? WHERE batch_id = ?`,
			w.ToolCalls, w.InRow, w.Stopped, string(tried), string(cards), stopState, out.Stopped, batch)
		return err
	})
	if err != nil {
		return WakeCalls{}, fmt.Errorf("store: note a call of wake %s: %w", batch, err)
	}
	return out, nil
}

// WakeCalls is what NoteWakeCall counted for Member's wake: the parked or
// refused calls in a row and in all, and the reason it stopped the wake,
// "" when it did not.
type WakeCalls struct {
	Member       domain.MemberID
	InRow, Total int
	Stopped      string
}

// EndWake ends batch's live wake as e says, and reports false, moving
// nothing, when it was not live, or not in e's Attempt or From.
func (d *DB) EndWake(ctx context.Context, batch string, at time.Time, e WakeEnd) (bool, error) {
	ended := false
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var terr error
		ended, terr = endWake(ctx, tx, batch, at, e)
		return terr
	})
	if err != nil {
		return false, fmt.Errorf("store: end wake %s: %w", batch, err)
	}
	return ended, nil
}

// wakeEndedStopped is how a wake ended whose recorded stop overrode the end
// its try wrote.
const wakeEndedStopped = "cancelled"

// endWake ends batch's live wake as e says, unless a stop is recorded on
// it: then it ends as the stop says, its events to the inbox, refunded if
// unsent.
func endWake(ctx context.Context, tx *sql.Tx, batch string, at time.Time, e WakeEnd) (bool, error) {
	if slices.Contains([]string{WakeClaimed, WakeStarting, WakeRunning}, e.State) {
		return false, fmt.Errorf("%q is not an ended state", e.State)
	}
	when, err := encodeTime(at)
	if err != nil {
		return false, err
	}
	reply := e.Reply
	if len(reply) > maxWakeReply {
		reply = reply[:maxWakeReply]
	}
	ended := false
	err = func() error {
		var member domain.MemberID
		var sent *int64
		var stop string
		terr := tx.QueryRowContext(ctx, `UPDATE assistant_wakes SET state = CASE WHEN stop_state = '' THEN ? ELSE stop_state END, ended_at = ?,
				ended = CASE WHEN stop_state = '' THEN ? ELSE ? END, end_reason = CASE WHEN stop_state = '' THEN ? ELSE stop_reason END,
				error = CASE WHEN stop_state = '' THEN ? ELSE '' END, agent = CASE WHEN ? = '' THEN agent ELSE ? END, reply = ?
			WHERE batch_id = ? AND state IN (?, ?, ?) AND (? = 0 OR attempt = ?) AND (? = '' OR state = ?) RETURNING member_id, sent_at, stop_state`,
			e.State, when, e.Ended, wakeEndedStopped, e.Reason, e.Error, e.Agent, e.Agent, reply,
			batch, WakeClaimed, WakeStarting, WakeRunning, e.Attempt, e.Attempt, e.From, e.From).Scan(&member, &sent, &stop)
		if errors.Is(terr, sql.ErrNoRows) {
			return nil
		}
		if terr != nil {
			return terr
		}
		ended = true
		if e.Hold != nil {
			if terr = holdWakes(ctx, tx, *e.Hold); terr != nil {
				return terr
			}
		}
		if stop != "" {
			e.Unhandled, e.Refund = MemberEventInbox, true
		} else if terr = addWakePush(ctx, tx, batch, WakePush{Topic: e.Notice}); terr != nil {
			return terr
		}
		if e.Refund && (sent == nil || e.Unsent) {
			if terr = refundBudget(ctx, tx, member, BudgetWake, batch); terr != nil {
				return terr
			}
		}
		if e.Refund && sent != nil && e.Unsent {
			if _, terr = tx.ExecContext(ctx, `DELETE FROM assistant_wake_pushes WHERE batch_id = ? AND topic IN (?, ?) AND noticed_at IS NULL`,
				batch, WakeNoticeBudgetWarn, WakeNoticeBudgetOver); terr != nil {
				return terr
			}
		}
		if terr = releaseWokenEvents(ctx, tx, batch, at, e); terr != nil {
			return terr
		}
		return dropWakeCloses(ctx, tx, member)
	}()
	return ended, err
}

// releaseWokenEvents settles batch's woken events that no longer need the
// member, and moves the others not in e.Handled where e says.
func releaseWokenEvents(ctx context.Context, tx *sql.Tx, batch string, at time.Time, e WakeEnd) error {
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	if err = settleStaleWoken(ctx, tx, batch, at); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events WHERE batch_id = ? AND state = ? ORDER BY created_at, id`,
		batch, MemberEventWoken)
	if err != nil {
		return err
	}
	events, err := collect(rows, scanMemberEvent)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if slices.Contains(e.Handled, ev.NeedKey) {
			continue
		}
		to := e.Unhandled
		if to == MemberEventOpen && ev.Attempts >= MaxWakeAttempts {
			to = MemberEventInbox
		}
		if to != MemberEventOpen {
			if _, err = tx.ExecContext(ctx, `UPDATE member_events SET state = ?, handled_at = ? WHERE id = ?`, to, when, ev.ID); err != nil {
				return err
			}
			continue
		}
		if _, err = tx.ExecContext(ctx, `UPDATE member_events SET state = ?, handled_at = NULL, batch_id = NULL, attempts = attempts + 1 WHERE id = ?`,
			MemberEventOpen, ev.ID); err != nil {
			return err
		}
		ev.State = MemberEventOpen
		if err = joinWakeBatch(ctx, tx, ev, at, e.NotBefore); err != nil {
			return err
		}
	}
	return nil
}

// SeeWake records that member opened the Needs you row of batch's wake.
func (d *DB) SeeWake(ctx context.Context, member domain.MemberID, batch string, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: see wake %s: %w", batch, err)
	}
	return d.moveWake(ctx, "see wake", batch,
		`UPDATE assistant_wakes SET seen_at = COALESCE(seen_at, ?) WHERE batch_id = ? AND member_id = ?`, when, batch, member)
}

// PruneWakes deletes the wakes that ended before before, with their
// batches, except a stopped wake its member has not seen, and the handled
// or dropped events settled before then. Events that went to the member
// stay, out of any batch, so a need still open is recorded once.
func (d *DB) PruneWakes(ctx context.Context, before time.Time) (int64, error) {
	at, err := encodeTime(before)
	if err != nil {
		return 0, fmt.Errorf("store: prune wakes: %w", err)
	}
	var n int64
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, terr := tx.ExecContext(ctx, `DELETE FROM wake_batches WHERE id IN (SELECT batch_id FROM assistant_wakes WHERE ended_at < ?
			AND NOT (state = ? AND seen_at IS NULL))`, at, WakeStopped)
		if terr != nil {
			return terr
		}
		if n, terr = res.RowsAffected(); terr != nil {
			return terr
		}
		_, terr = tx.ExecContext(ctx, `DELETE FROM member_events WHERE state IN (?, ?) AND handled_at < ? AND batch_id IS NULL`,
			MemberEventHandled, MemberEventDropped, at)
		return terr
	})
	if err != nil {
		return 0, fmt.Errorf("store: prune wakes: %w", err)
	}
	return n, nil
}

// PlaceUnplacedEvents moves each open event recorded with no session tree,
// as while wakes were off, into a batch of its session's tree at level
// outside; an event whose session is gone goes to the inbox. An event of a
// closed batch goes to a closed batch of its own that keeps the old one's
// times, so it is as late as it was and never joins fresh work; one of an
// open batch joins its tree's open batch as if from when the old one
// opened, keeping its retry time. Every other event leaves the batches
// with no tree, and those left with none are deleted.
func (d *DB) PlaceUnplacedEvents(ctx context.Context, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: place events: %w", err)
	}
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		rows, terr := tx.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events WHERE state = ? AND tree_root = '' ORDER BY created_at, id`,
			MemberEventOpen)
		if terr != nil {
			return terr
		}
		events, terr := collect(rows, scanMemberEvent)
		if terr != nil {
			return terr
		}
		placed := map[[3]string]*WakeBatch{}
		for _, ev := range events {
			var old *WakeBatch
			if ev.BatchID != "" {
				if old, terr = scanWakeBatch(tx.QueryRowContext(ctx, `SELECT `+wakeBatchCols+` FROM wake_batches WHERE id = ?`, ev.BatchID)); terr != nil {
					return terr
				}
			}
			var root domain.RunID
			terr = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT root_run_id FROM run_children c WHERE c.run_id = r.id), r.id) FROM visible_runs r WHERE r.id = ?`,
				ev.RunID).Scan(&root)
			if terr != nil && !errors.Is(terr, sql.ErrNoRows) {
				return terr
			}
			if root == "" {
				if _, terr = tx.ExecContext(ctx, `UPDATE member_events SET state = ?, handled_at = ?, batch_id = NULL WHERE id = ?`,
					MemberEventInbox, when, ev.ID); terr != nil {
					return terr
				}
				continue
			}
			ev.TreeRoot = root
			if ev.Level == "" {
				ev.Level = "outside"
			}
			if _, terr = tx.ExecContext(ctx, `UPDATE member_events SET tree_root = ?, level = ?, batch_id = NULL WHERE id = ?`,
				ev.TreeRoot, ev.Level, ev.ID); terr != nil {
				return terr
			}
			switch {
			case old == nil:
				terr = joinWakeBatch(ctx, tx, ev, at, nil)
			case old.State == WakeBatchOpen:
				terr = joinWakeBatch(ctx, tx, ev, old.OpenedAt, old.NotBefore)
			default:
				key := [3]string{old.ID, string(ev.TreeRoot), ev.Level}
				if placed[key] == nil {
					id, idErr := newID("wkb")
					if idErr != nil {
						return idErr
					}
					b := *old
					b.ID, b.TreeRoot, b.Level, b.Blocking, b.Deadline = id, ev.TreeRoot, ev.Level, false, nil
					placed[key] = &b
				}
				terr = joinClosedBatch(ctx, tx, ev, placed[key])
			}
			if terr != nil {
				return terr
			}
		}
		if _, terr = tx.ExecContext(ctx, `UPDATE member_events SET batch_id = NULL WHERE state <> ?
				AND batch_id IN (SELECT id FROM wake_batches WHERE tree_root = '')`, MemberEventOpen); terr != nil {
			return terr
		}
		_, terr = tx.ExecContext(ctx, `DELETE FROM wake_batches WHERE tree_root = ''
			AND NOT EXISTS (SELECT 1 FROM member_events e WHERE e.batch_id = wake_batches.id)
			AND NOT EXISTS (SELECT 1 FROM assistant_wakes w WHERE w.batch_id = wake_batches.id)`)
		return terr
	})
	if err != nil {
		return fmt.Errorf("store: place events: %w", err)
	}
	return nil
}
