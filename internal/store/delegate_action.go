package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The states of a DelegateAction.
const (
	DelegateIntended  = "intended"
	DelegateDone      = "done"
	DelegateFailed    = "failed"
	DelegateUncertain = "uncertain"
)

// ErrDelegateActed refuses a delegate's call for a need it already acted on.
var ErrDelegateActed = errors.New("store: the delegate already acted on this need")

// DelegateAction is the one call a member's delegate makes for a need,
// such as question:<id>. GrantID is "" for a call a person approved on a
// card.
type DelegateAction struct {
	Member       domain.MemberID
	NeedKey      string
	Call         string
	GrantID      string
	GrantVersion int
	State        string
	At           time.Time
}

// DelegateActionStore keeps delegate_actions.
type DelegateActionStore interface {
	// IntendDelegateAction records a as intended before its call runs. A
	// need already acted on refuses it with ErrDelegateActed and returns
	// that row; one whose call failed takes it again.
	IntendDelegateAction(ctx context.Context, a DelegateAction) (*DelegateAction, error)
	// FailDelegateAction marks member's call for need failed: its effect
	// did not happen, or was undone.
	FailDelegateAction(ctx context.Context, member domain.MemberID, need string, at time.Time) error
	// UncertainDelegateActions marks every intended call uncertain: run at
	// start, it finds the calls a restart cut off. Nothing retries them.
	UncertainDelegateActions(ctx context.Context, at time.Time) (int64, error)
}

var _ DelegateActionStore = (*DB)(nil)

func (d *DB) IntendDelegateAction(ctx context.Context, a DelegateAction) (*DelegateAction, error) {
	at, err := encodeTime(a.At)
	if err != nil {
		return nil, fmt.Errorf("store: intend delegate action %s: %w", a.NeedKey, err)
	}
	var held *DelegateAction
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, txErr := tx.ExecContext(ctx, `INSERT INTO delegate_actions (member_id, need_key, call, grant_id, grant_version, state, at)
			VALUES (?, ?, ?, ?, ?, 'intended', ?)
			ON CONFLICT (member_id, need_key) DO UPDATE SET call = excluded.call, grant_id = excluded.grant_id,
				grant_version = excluded.grant_version, state = 'intended', at = excluded.at
			WHERE delegate_actions.state = 'failed'`, a.Member, a.NeedKey, a.Call, a.GrantID, a.GrantVersion, at)
		if txErr != nil {
			return txErr
		}
		n, txErr := res.RowsAffected()
		if txErr != nil || n == 1 {
			return txErr
		}
		held = &DelegateAction{Member: a.Member, NeedKey: a.NeedKey}
		var heldAt int64
		if txErr = tx.QueryRowContext(ctx, `SELECT call, grant_id, grant_version, state, at FROM delegate_actions WHERE member_id = ? AND need_key = ?`,
			a.Member, a.NeedKey).Scan(&held.Call, &held.GrantID, &held.GrantVersion, &held.State, &heldAt); txErr != nil {
			return txErr
		}
		held.At = decodeTime(heldAt)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: intend delegate action %s: %w", a.NeedKey, err)
	}
	if held != nil {
		return held, ErrDelegateActed
	}
	return nil, nil
}

func (d *DB) FailDelegateAction(ctx context.Context, member domain.MemberID, need string, at time.Time) error {
	ts, err := encodeTime(at)
	if err == nil {
		_, err = d.db.ExecContext(ctx, `UPDATE delegate_actions SET state = 'failed', at = ? WHERE member_id = ? AND need_key = ? AND state IN ('intended', 'done')`,
			ts, member, need)
	}
	if err != nil {
		return fmt.Errorf("store: fail delegate action %s: %w", need, err)
	}
	return nil
}

func (d *DB) UncertainDelegateActions(ctx context.Context, at time.Time) (int64, error) {
	ts, err := encodeTime(at)
	if err != nil {
		return 0, fmt.Errorf("store: mark delegate actions uncertain: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE delegate_actions SET state = 'uncertain', at = ? WHERE state = 'intended'`, ts)
	if err != nil {
		return 0, fmt.Errorf("store: mark delegate actions uncertain: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: mark delegate actions uncertain: %w", err)
	}
	return n, nil
}

// doneDelegateAction marks member's intended call for need done in tx,
// the transaction of its effect.
func doneDelegateAction(ctx context.Context, tx *sql.Tx, member domain.MemberID, need string, at int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE delegate_actions SET state = 'done', at = ? WHERE member_id = ? AND need_key = ? AND state = 'intended'`,
		at, member, need)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	return fmt.Errorf("the delegate's call for %s is not recorded as intended", need)
}
