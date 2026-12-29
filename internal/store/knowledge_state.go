package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// setKnowledgeState moves item id to state, recording by and reason.
func setKnowledgeState(ctx context.Context, tx *sql.Tx, id string, state KnowledgeState, by domain.MemberID, reason, supersededBy string) error {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE knowledge_items SET state = ?, state_by = ?, state_reason = ?, superseded_by = ?, updated_at = ?
		WHERE id = ?`, state, by, reason, supersededBy, now, id); err != nil {
		return fmt.Errorf("store: mark knowledge item %s %s: %w", id, state, err)
	}
	return nil
}

// changeKnowledge reads item id in one transaction, lets change move it,
// and returns it as stored after. Memory notes keep the memory table as the
// store they are written in, so their copies are refused here, and so is a
// session outcome, which only its session's reports write.
func (d *DB) changeKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, change func(*sql.Tx, *KnowledgeItem) error) (*KnowledgeItem, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: change knowledge item %s: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	item, err := readKnowledge(ctx, tx, workspace, id, nil)
	if err != nil {
		return nil, err
	}
	if item.NoteKind != "" {
		var noted bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memory WHERE id = ?)`, id).Scan(&noted); err != nil {
			return nil, fmt.Errorf("store: change knowledge item %s: %w", id, err)
		}
		if !noted {
			return nil, fmt.Errorf("%w: %s is a session outcome; only its session's reports change it", ErrConflict, id)
		}
		return nil, fmt.Errorf("%w: %s is a team memory note; change it with cloudfield memory", ErrConflict, id)
	}
	if err = change(tx, item); err != nil {
		return nil, err
	}
	if item, err = readKnowledge(ctx, tx, workspace, id, nil); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: change knowledge item %s: commit: %w", id, err)
	}
	return item, nil
}

// InvalidateKnowledge withdraws an active item, or rejects a proposal, for
// reason, recording by. It keeps every version. It refuses unless the item
// is still in state and answered for by owner, as the caller read it.
func (d *DB) InvalidateKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, state KnowledgeState, owner, by domain.MemberID, reason string) (*KnowledgeItem, error) {
	return d.changeKnowledge(ctx, workspace, id, func(tx *sql.Tx, item *KnowledgeItem) error {
		switch {
		case item.State != KnowledgeActive && item.State != KnowledgeProposed:
			return fmt.Errorf("%w: %s %s is %s; only an active or proposed item can be withdrawn", ErrConflict, item.Type, id, item.State)
		case item.State != state || item.OwnerID != owner:
			return fmt.Errorf("%w: %s %s changed since it was read: it is %s, answered for by %s; read it again", ErrConflict, item.Type, id, item.State, item.OwnerID)
		}
		return setKnowledgeState(ctx, tx, id, KnowledgeInvalidated, by, reason, "")
	})
}

// RestoreKnowledge brings back an invalidated or expired item: active when
// a person approved its current text or its type needs no approval, a
// proposal again otherwise. A directive past its expiry stays expired.
func (d *DB) RestoreKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, by domain.MemberID) (*KnowledgeItem, error) {
	return d.changeKnowledge(ctx, workspace, id, func(tx *sql.Tx, item *KnowledgeItem) error {
		switch {
		case item.State != KnowledgeInvalidated && item.State != KnowledgeExpired:
			return fmt.Errorf("%w: %s %s is %s; only an invalidated or expired item can be restored", ErrConflict, item.Type, id, item.State)
		case item.ExpiresAt != nil && !item.ExpiresAt.After(time.Now()):
			return fmt.Errorf("%w: %s %s expired at %s; write a new one", ErrConflict, item.Type, id, item.ExpiresAt.Format(time.RFC3339))
		}
		state := KnowledgeActive
		if knowledgePolicies[item.Type].proposed && item.Current.ApprovedBy == "" {
			state = KnowledgeProposed
		} else if err := refuseEqualActiveRule(ctx, tx, item); err != nil {
			return err
		}
		return setKnowledgeState(ctx, tx, id, state, by, "", "")
	})
}

// SupersedeKnowledge replaces active item old with next, stored active at
// version 1 and approved by by, and marks old superseded by it, in one
// transaction. next must be of old's type and workspace.
func (d *DB) SupersedeKnowledge(ctx context.Context, workspace domain.WorkspaceID, old string, next *KnowledgeItem, by domain.MemberID) (*KnowledgeItem, error) {
	if next == nil || by == "" {
		return nil, errors.New("store: supersede knowledge: the new item and its approver are required")
	}
	return d.changeKnowledge(ctx, workspace, old, func(tx *sql.Tx, item *KnowledgeItem) error {
		switch {
		case item.State != KnowledgeActive:
			return fmt.Errorf("%w: %s %s is %s; only an active item can be superseded", ErrConflict, item.Type, old, item.State)
		case next.Type != item.Type || next.WorkspaceID != item.WorkspaceID:
			return fmt.Errorf("store: supersede knowledge item %s: the new item must be a %s in its workspace", old, item.Type)
		}
		if err := createKnowledge(ctx, tx, next, old); err != nil {
			return err
		}
		now, err := encodeTime(time.Now().UTC())
		if err != nil {
			return err
		}
		trust := next.Trust
		if knowledgePolicies[next.Type].authority {
			trust = KnowledgeTrustAuthority
		}
		if _, err = tx.ExecContext(ctx, `UPDATE knowledge_items SET state = 'active', trust = ? WHERE id = ?`, trust, next.ID); err != nil {
			return fmt.Errorf("store: activate knowledge item %s: %w", next.ID, err)
		}
		if err = approveKnowledge(ctx, tx, next.ID, 1, by, now); err != nil {
			return err
		}
		if err = setKnowledgeState(ctx, tx, old, KnowledgeSuperseded, by, "superseded by "+next.ID, next.ID); err != nil {
			return err
		}
		stored, err := readKnowledge(ctx, tx, workspace, next.ID, nil)
		if err != nil {
			return err
		}
		*next = *stored
		return nil
	})
}

// knowledgeExpiring is the WHERE of migration v133's partial expiry index,
// which SQLite uses only for a query that repeats it.
const knowledgeExpiring = `expires_at IS NOT NULL AND state IN ('active', 'proposed')`

// ExpireKnowledge marks every active or proposed item whose expiry has
// passed by now as expired and returns how many it marked.
func (d *DB) ExpireKnowledge(ctx context.Context, now time.Time) (int64, error) {
	at, err := encodeTime(now)
	if err != nil {
		return 0, fmt.Errorf("store: expire knowledge: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE knowledge_items SET state = 'expired', state_by = '', state_reason = 'expired', updated_at = ?1
		WHERE `+knowledgeExpiring+` AND expires_at <= ?1`, at)
	if err != nil {
		return 0, fmt.Errorf("store: expire knowledge: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: expire knowledge: %w", err)
	}
	return n, nil
}
