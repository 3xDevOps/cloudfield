package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The states of a member event. Open waits for a wake turn; the others say
// where the policy step, or a turn, put it.
const (
	MemberEventOpen       = "open"
	MemberEventHandled    = "handled"
	MemberEventDigest     = "digest"
	MemberEventInbox      = "inbox"
	MemberEventWoken      = "woken"
	MemberEventDropped    = "dropped"
	MemberEventOverBudget = "over_budget"
)

// MemberEventPayload is the typed fields an event was routed on. It never
// holds text an agent wrote: ReasonPrefix is one of the domain's reason
// prefixes, not the reason.
type MemberEventPayload struct {
	WorkspaceID  domain.WorkspaceID `json:"workspace_id,omitempty"`
	InputKind    string             `json:"input_kind,omitempty"`
	Urgency      string             `json:"urgency,omitempty"`
	InPerson     bool               `json:"in_person,omitempty"`
	Deadline     *time.Time         `json:"deadline,omitempty"`
	ReasonPrefix string             `json:"reason_prefix,omitempty"`
	Stall        domain.Stall       `json:"stall,omitempty"`
	Finished     bool               `json:"finished,omitempty"`
	// Settled is the state of a question closed before it was routed.
	Settled      string `json:"settled,omitempty"`
	GrantID      string `json:"grant_id,omitempty"`
	GrantVersion int    `json:"grant_version,omitempty"`
	// Route is why the policy step chose the state the event was recorded in.
	Route string `json:"route"`
}

// MemberEvent is one need of a member, recorded once.
type MemberEvent struct {
	ID        string
	MemberID  domain.MemberID
	NeedKey   string
	Kind      string
	Priority  int
	RunID     domain.RunID
	Payload   MemberEventPayload
	State     string
	Attempts  int
	CreatedAt time.Time
	HandledAt *time.Time
	// BatchID is the wake batch the event joined, "" for none.
	BatchID string
	// TreeRoot is the root of the session tree of RunID, and Level the
	// context level its text brings; both "" for an event recorded with
	// wakes off.
	TreeRoot domain.RunID
	Level    string
}

// MemberEventStore keeps member events.
type MemberEventStore interface {
	// RecordMemberEvent stores e and reports true, or, when the member
	// already has an event for e's need, sets e to it and reports false.
	// An open e re-arms a dropped event for its need, or a handled one of a
	// question open again, as new, and reports true.
	// An open, inbox or digest event of a session the member does not own
	// now, adopted, in workspaces they all reach, is not stored: it reports
	// false and leaves e as it was.
	// A new open event joins the member's open wake batch, opening one if
	// there is none; a new digest event joins an open one only.
	RecordMemberEvent(ctx context.Context, e *MemberEvent) (bool, error)
	// MoveMemberEvent moves the member's event for needKey from state from
	// to state to, out of its batch when to is handled or dropped, and
	// reports whether it was in from.
	MoveMemberEvent(ctx context.Context, member domain.MemberID, needKey, from, to string, at time.Time) (bool, error)
	// SettleMemberEvent moves the member's open, inbox, woken or over-budget
	// event for needKey to handled, out of its batch, and reports whether it
	// moved.
	SettleMemberEvent(ctx context.Context, member domain.MemberID, needKey string, at time.Time) (bool, error)
	// OpenMemberEvents lists the member's open events, oldest first.
	OpenMemberEvents(ctx context.Context, member domain.MemberID) ([]*MemberEvent, error)
	// CloseWakeBatches closes every open wake batch whose close time is
	// not after now and reports how many it closed.
	CloseWakeBatches(ctx context.Context, now time.Time) (int64, error)
	// WakeBatches lists the member's wake batches, oldest first.
	WakeBatches(ctx context.Context, member domain.MemberID) ([]*WakeBatch, error)
}

var _ MemberEventStore = (*DB)(nil)

const memberEventCols = `id, member_id, need_key, kind, priority, run_id, payload, state, attempts, created_at, handled_at, COALESCE(batch_id, ''), tree_root, level`

func (d *DB) RecordMemberEvent(ctx context.Context, e *MemberEvent) (bool, error) {
	id, ts, err := prepareCreate("mev", e.CreatedAt)
	if err != nil {
		return false, err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return false, fmt.Errorf("store: record member event: %w", err)
	}
	var handledAt *int64
	if e.State != MemberEventOpen {
		handledAt = &createdAt
	}
	payload, err := json.Marshal(e.Payload)
	if err != nil {
		return false, fmt.Errorf("store: record member event: %w", err)
	}
	created := false
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		if slices.Contains([]string{MemberEventOpen, MemberEventInbox, MemberEventDigest}, e.State) && e.RunID != "" {
			var owned bool
			if txErr := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM (SELECT ? AS member_id, ? AS run_id) AS e WHERE `+wokenOwned+`)`,
				e.MemberID, e.RunID).Scan(&owned); txErr != nil {
				return txErr
			}
			if !owned {
				return ErrNotOwned
			}
		}
		res, txErr := tx.ExecContext(ctx, `INSERT INTO member_events (id, member_id, need_key, kind, priority, run_id, payload, state, attempts, created_at, handled_at, tree_root, level)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)
			ON CONFLICT (member_id, need_key) DO NOTHING`,
			id, e.MemberID, e.NeedKey, e.Kind, e.Priority, e.RunID, string(payload), e.State, createdAt, handledAt, e.TreeRoot, e.Level)
		if txErr != nil {
			return mapConstraint(txErr, ErrNotFound)
		}
		n, txErr := res.RowsAffected()
		if txErr != nil {
			return txErr
		}
		if n == 0 && e.State == MemberEventOpen {
			if res, txErr = tx.ExecContext(ctx, `UPDATE member_events AS e SET state = ?, handled_at = NULL, batch_id = NULL, attempts = 0,
					kind = ?, priority = ?, run_id = ?, payload = ?, created_at = ?, tree_root = ?, level = ?
				WHERE member_id = ? AND need_key = ? AND (state = ? OR state = ? AND substr(need_key, 1, 9) = 'question:'
					AND EXISTS (SELECT 1 FROM questions q WHERE q.id = substr(e.need_key, 10) AND q.state = 'open'))`,
				MemberEventOpen, e.Kind, e.Priority, e.RunID, string(payload), createdAt, e.TreeRoot, e.Level,
				e.MemberID, e.NeedKey, MemberEventDropped, MemberEventHandled); txErr != nil {
				return txErr
			}
			if n, txErr = res.RowsAffected(); txErr != nil {
				return txErr
			}
		}
		created = n == 1
		got, txErr := scanMemberEvent(tx.QueryRowContext(ctx, `SELECT `+memberEventCols+` FROM member_events WHERE member_id = ? AND need_key = ?`,
			e.MemberID, e.NeedKey))
		if txErr != nil {
			return txErr
		}
		if created {
			if txErr = joinWakeBatch(ctx, tx, got, got.CreatedAt, nil); txErr != nil {
				return txErr
			}
		}
		*e = *got
		return nil
	})
	if errors.Is(err, ErrNotOwned) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: record member event %s for %s: %w", e.NeedKey, e.MemberID, err)
	}
	return created, nil
}

func (d *DB) MoveMemberEvent(ctx context.Context, member domain.MemberID, needKey, from, to string, at time.Time) (bool, error) {
	when, err := encodeTime(at)
	if err != nil {
		return false, fmt.Errorf("store: move member event: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE member_events SET state = ?1, handled_at = ?2,
			batch_id = CASE WHEN ?1 IN (?6, ?7) THEN NULL ELSE batch_id END
		WHERE member_id = ?3 AND need_key = ?4 AND state = ?5`,
		to, when, member, needKey, from, MemberEventHandled, MemberEventDropped)
	if err != nil {
		return false, fmt.Errorf("store: move member event %s for %s to %s: %w", needKey, member, to, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: move member event %s for %s to %s: %w", needKey, member, to, err)
	}
	return n == 1, nil
}

func (d *DB) SettleMemberEvent(ctx context.Context, member domain.MemberID, needKey string, at time.Time) (bool, error) {
	when, err := encodeTime(at)
	if err != nil {
		return false, fmt.Errorf("store: settle member event: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE member_events SET state = ?, handled_at = ?, batch_id = NULL
		WHERE member_id = ? AND need_key = ? AND state IN (?, ?, ?, ?)`,
		MemberEventHandled, when, member, needKey, MemberEventOpen, MemberEventInbox, MemberEventWoken, MemberEventOverBudget)
	if err != nil {
		return false, fmt.Errorf("store: settle member event %s for %s: %w", needKey, member, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: settle member event %s for %s: %w", needKey, member, err)
	}
	return n == 1, nil
}

func (d *DB) OpenMemberEvents(ctx context.Context, member domain.MemberID) ([]*MemberEvent, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events WHERE member_id = ? AND state = ? ORDER BY created_at, id`,
		member, MemberEventOpen)
	if err != nil {
		return nil, fmt.Errorf("store: open member events of %s: %w", member, err)
	}
	out, err := collect(rows, scanMemberEvent)
	if err != nil {
		return nil, fmt.Errorf("store: open member events of %s: %w", member, err)
	}
	return out, nil
}

// WokenMemberEvents lists member's events batch's claimed wake holds,
// oldest first.
func (d *DB) WokenMemberEvents(ctx context.Context, member domain.MemberID, batch string) ([]*MemberEvent, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events WHERE member_id = ? AND batch_id = ? AND state = ?
		ORDER BY created_at, id`, member, batch, MemberEventWoken)
	if err != nil {
		return nil, fmt.Errorf("store: woken member events of %s in %s: %w", member, batch, err)
	}
	out, err := collect(rows, scanMemberEvent)
	if err != nil {
		return nil, fmt.Errorf("store: woken member events of %s in %s: %w", member, batch, err)
	}
	return out, nil
}

// GetMemberEvent returns member's event for needKey, ErrNotFound for none.
func (d *DB) GetMemberEvent(ctx context.Context, member domain.MemberID, needKey string) (*MemberEvent, error) {
	e, err := scanMemberEvent(d.db.QueryRowContext(ctx, `SELECT `+memberEventCols+` FROM member_events WHERE member_id = ? AND need_key = ?`,
		member, needKey))
	if err != nil {
		return nil, fmt.Errorf("store: member event %s of %s: %w", needKey, member, mapNoRows(err))
	}
	return e, nil
}

// WaitingMemberEvents lists member's events no wake has sent yet: open, or
// woken by a wake still claimed. Oldest first.
func (d *DB) WaitingMemberEvents(ctx context.Context, member domain.MemberID) ([]*MemberEvent, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+memberEventCols+` FROM member_events e WHERE member_id = ? AND (state = ?
			OR state = ? AND EXISTS (SELECT 1 FROM assistant_wakes w WHERE w.batch_id = e.batch_id AND w.state = ?))
		ORDER BY created_at, id`, member, MemberEventOpen, MemberEventWoken, WakeClaimed)
	if err != nil {
		return nil, fmt.Errorf("store: waiting member events of %s: %w", member, err)
	}
	out, err := collect(rows, scanMemberEvent)
	if err != nil {
		return nil, fmt.Errorf("store: waiting member events of %s: %w", member, err)
	}
	return out, nil
}

// MissedMemberEvents counts member's events that went to them without a
// pick, to the inbox or over budget, after since, settled since or
// not.
func (d *DB) MissedMemberEvents(ctx context.Context, member domain.MemberID, since time.Time) (int, error) {
	at, err := encodeTime(since)
	if err != nil {
		return 0, fmt.Errorf("store: missed member events of %s: %w", member, err)
	}
	var n int
	if err = d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_events WHERE member_id = ? AND missed_at > ?`, member, at).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: missed member events of %s: %w", member, err)
	}
	return n, nil
}

func scanMemberEvent(row interface{ Scan(...any) error }) (*MemberEvent, error) {
	var e MemberEvent
	var payload string
	var createdAt int64
	var handledAt *int64
	if err := row.Scan(&e.ID, &e.MemberID, &e.NeedKey, &e.Kind, &e.Priority, &e.RunID, &payload, &e.State, &e.Attempts,
		&createdAt, &handledAt, &e.BatchID, &e.TreeRoot, &e.Level); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(payload), &e.Payload); err != nil {
		return nil, fmt.Errorf("member event %s payload: %w", e.ID, err)
	}
	e.CreatedAt, e.HandledAt = decodeTime(createdAt), decodeTimePtr(handledAt)
	return &e, nil
}

// dropTransferredEvents settles the earlier owner's open, inbox and woken
// events for a run that now belongs to to, and takes every event of theirs
// on it out of its wake batch: the run is no longer theirs, so nothing of
// theirs may wake on it or ride along.
func dropTransferredEvents(ctx context.Context, tx *sql.Tx, run domain.RunID, to domain.MemberID, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_events SET state = ?, handled_at = ?, batch_id = NULL WHERE run_id = ? AND member_id <> ? AND state IN (?, ?, ?)`,
		MemberEventDropped, when, run, to, MemberEventOpen, MemberEventInbox, MemberEventWoken); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE member_events SET batch_id = NULL WHERE run_id = ? AND member_id <> ? AND batch_id IS NOT NULL`, run, to)
	return err
}

// SettleGoneRunNeeds moves member's open, inbox, woken or over-budget
// events of run's requests and stalls whose need is not in current, and of
// its reports a later standing superseded, to handled, out of their
// batches: a reading of the run found them gone.
func (d *DB) SettleGoneRunNeeds(ctx context.Context, member domain.MemberID, run domain.RunID, current []string, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: settle gone needs of %s: %w", run, err)
	}
	if current == nil {
		current = []string{}
	}
	keep, err := json.Marshal(current)
	if err != nil {
		return fmt.Errorf("store: settle gone needs of %s: %w", run, err)
	}
	if _, err = d.db.ExecContext(ctx, `UPDATE member_events AS e SET state = ?, handled_at = ?, batch_id = NULL
		WHERE member_id = ? AND run_id = ?4 AND state IN (?, ?, ?, ?)
			AND (substr(need_key, 1, length(?4) + 7) IN ('input:' || ?4 || ':', 'stall:' || ?4 || ':')
				AND need_key NOT IN (SELECT value FROM json_each(?)) OR `+reportSuperseded+`)`,
		MemberEventHandled, when, member, run, MemberEventOpen, MemberEventInbox, MemberEventWoken, MemberEventOverBudget, string(keep)); err != nil {
		return fmt.Errorf("store: settle gone needs of %s: %w", run, err)
	}
	return nil
}

// OpenStallKey is the need key of the newest event of run's stall, of any
// member, while it is neither handled nor dropped; "" for none. A key with
// no status sequence, as releases before sequenced stall keys wrote, counts.
func (d *DB) OpenStallKey(ctx context.Context, run domain.RunID, stall domain.Stall) (string, error) {
	prefix := domain.StallNeed(run, stall, 0)
	prefix = prefix[:len(prefix)-1]
	var key string
	err := d.db.QueryRowContext(ctx, `SELECT need_key FROM member_events WHERE run_id = ?
		AND (substr(need_key, 1, length(?2)) = ?2 OR need_key = ?3)
		AND state NOT IN (?4, ?5) ORDER BY created_at DESC, id DESC LIMIT 1`,
		run, prefix, prefix[:len(prefix)-1], MemberEventHandled, MemberEventDropped).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: open stall of %s: %w", run, err)
	}
	return key, nil
}
