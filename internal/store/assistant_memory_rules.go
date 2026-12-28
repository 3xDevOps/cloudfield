package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// memoryRuleEntries keeps each member rule's rules/ entry in the member's
// memory, in the rule's transaction.
type memoryRuleEntries struct{}

func (memoryRuleEntries) putRuleEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleID string, w RuleEntryWrite) (string, error) {
	mw := memstore.Write{Slug: w.Slug, Body: w.Body, Reason: w.Reason, ReasonBy: w.ReasonBy, WrittenBy: memstore.ByPerson,
		SourceKind: w.SourceKind, SourceRef: w.SourceRef, Trust: memstore.LevelPerson, State: memstore.StateActive,
		WorkspaceID: w.Workspace, SaidAt: w.SaidAt}
	if w.UntilAt != nil {
		mw.UntilAt = *w.UntilAt
	}
	if w.UntilEvent != "" {
		u, err := memstore.ParseUntilEvent(w.UntilEvent)
		if err != nil {
			return "", err
		}
		mw.UntilEvent = &u
	}
	e, err := putRuleEntryTx(ctx, tx, member, ruleID, w.Supersedes, mw)
	if err != nil {
		return "", err
	}
	return e.ID, nil
}

// setRuleEntryStateTx leaves superseded to the successor's
// putRuleEntryTx, which supersedes and links the entry in one version.
func (memoryRuleEntries) setRuleEntryStateTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID, state string) error {
	if memstore.State(state) == memstore.StateSuperseded {
		return nil
	}
	return setRuleEntryStateTx(ctx, tx, member, entryID, memstore.State(state))
}

// mirrorPreferenceTx writes a change to a rule that came from a
// preference back to its member_preferences row, found by the entry's
// pref_origin, so switching off shows what the member last saw.
func (memoryRuleEntries) mirrorPreferenceTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string, change RuleMirror) error {
	var origin string
	err := tx.QueryRowContext(ctx, `SELECT pref_origin FROM assistant_memory WHERE member_id = ? AND id = ?`, member, entryID).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		return entryNotFound(entryID)
	}
	if err != nil {
		return fmt.Errorf("store: mirror preference: %w", err)
	}
	if origin == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	if change.Words != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE member_preferences SET text = ?, updated_at = max(updated_at + 1, ?)
			WHERE member_id = ? AND id = ?`, *change.Words, now, member, origin); err != nil {
			return fmt.Errorf("store: mirror preference: %w", err)
		}
	}
	if change.Workspace != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE member_preferences SET workspace_id = NULLIF(?, ''), updated_at = max(updated_at + 1, ?)
			WHERE member_id = ? AND id = ?`, string(*change.Workspace), now, member, origin); err != nil {
			return fmt.Errorf("store: mirror preference: %w", err)
		}
	}
	if change.Enabled != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE member_preferences SET enabled = ?, updated_at = max(updated_at + 1, ?)
			WHERE member_id = ? AND id = ?`, *change.Enabled, now, member, origin); err != nil {
			return fmt.Errorf("store: mirror preference: %w", err)
		}
	}
	return nil
}

// holdRulesForPurgeTx follows each purged rules/ entry onto its rule: an
// active enforced narrowing keeps its restriction without its words, any
// other rule ends.
func holdRulesForPurgeTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, purged []memstore.PurgedEntry) error {
	for _, p := range purged {
		if p.Kind != memstore.KindRule {
			continue
		}
		ids, err := ruleIDsOfEntryTx(ctx, tx, member, p.EntryID)
		if err != nil {
			return err
		}
		if err = HoldRuleForForgetTx(ctx, tx, member, p.EntryID); err != nil {
			return err
		}
		if _, err = ClosePresentRulesTx(ctx, tx, member, ids, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// ruleIDsOfEntryTx is every rule of the member kept in entry, edits included.
func ruleIDsOfEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entry string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM member_rules WHERE member_id = ? AND entry_id = ?`, member, entry)
	if err != nil {
		return nil, fmt.Errorf("store: rules of entry %s: %w", entry, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: rules of entry %s: %w", entry, err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// rulesKeepRestrictionTx is whether forgetting the rules ruleIDs keeps a
// restriction, as HoldRuleForForgetTx decides.
func rulesKeepRestrictionTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleIDs []string) (bool, error) {
	for _, id := range ruleIDs {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM member_rules WHERE member_id = ? AND id = ?
			AND state = 'active' AND direction = 'narrow'
			AND (enforcement = 'enforced' OR (left_out = 1 AND from_preference = 0))`, member, id).Scan(&n); err != nil {
			return false, fmt.Errorf("store: rule hold check: %w", err)
		}
		if n > 0 {
			return true, nil
		}
	}
	return false, nil
}
