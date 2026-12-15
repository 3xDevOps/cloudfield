package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// memorySettings is shared by every handle on one database.
type memorySettings struct {
	on         atomic.Bool
	team       atomic.Bool
	purgeHooks []MemoryPurgeHook
	holdChecks []MemoryHoldCheck
}

// SetAssistantMemory is -assistant-memory, set once before the server
// serves. While it is off, member_preferences is the only source of
// truth and M's tables take no new row.
func (d *DB) SetAssistantMemory(on bool) { d.memory.on.Store(on) }

// EnableAssistantTeam runs before the server serves. A share applies only
// to the version the member selected, including across restarts.
func (d *DB) EnableAssistantTeam(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE assistant_memory AS m SET share = 'mine'
		WHERE m.share = 'shareable' AND (m.kind = 'rule' OR NOT EXISTS (
			SELECT 1 FROM assistant_memory_versions v JOIN member_devices d ON d.id = v.device
			WHERE v.entry_id = m.id AND v.version = m.version AND d.member_id = m.member_id
			AND v.change = 'share' AND v.changed_by = 'person' AND v.share = 'shareable'
			AND v.workspace_id = m.workspace_id AND v.body = m.body
		))`); err != nil {
		return fmt.Errorf("store: apply team sharing choices: %w", err)
	}
	d.memory.team.Store(true)
	return nil
}

// AssistantMemoryOn reports -assistant-memory.
func (d *DB) AssistantMemoryOn() bool { return d.memory.on.Load() }

// preferenceSourceKind maps a preference's source to an entry's. Any value
// it does not know fails that member's sync.
func preferenceSourceKind(source string) (string, error) {
	switch source {
	case "assistant":
		return memstore.SourceMessage, nil
	case "settings":
		return memstore.SourceSettings, nil
	case "import":
		return memstore.SourceImport, nil
	}
	return "", fmt.Errorf("store: preference source %q has no memory source", source)
}

func preferenceSlug(prefID string) string {
	return "preference-" + strings.TrimPrefix(prefID, "pref-")
}

func prefState(enabled bool) memstore.State {
	if enabled {
		return memstore.StateActive
	}
	return memstore.StateRetired
}

// SyncPreferencesIntoMemory brings the member's preferences into their
// memory as rules/ entries, keyed on the preference id: a new preference
// becomes entry pref-X, a changed text, workspace or enabled becomes a new
// version of the lineage's current entry, and a deleted one purges its
// lineage. Entries M created itself are never touched. It runs with the
// switch on, once per member at each start, and is idempotent.
func (d *DB) SyncPreferencesIntoMemory(ctx context.Context, member domain.MemberID) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: sync preferences: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	ids, err := memberPreferenceIDsTx(ctx, tx, member)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = d.syncPreferenceTx(ctx, tx, member, id, true); err != nil {
			return fmt.Errorf("store: sync preferences of %s: %w", member, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: sync preferences: %w", err)
	}
	return nil
}

// SyncAllPreferencesIntoMemory runs SyncPreferencesIntoMemory for every
// member with a preference or a preference-origin entry. One member's
// failure leaves the others synced and is returned with theirs.
func (d *DB) SyncAllPreferencesIntoMemory(ctx context.Context) error {
	rows, err := d.db.QueryContext(ctx, `SELECT member_id FROM member_preferences
		UNION SELECT member_id FROM assistant_memory WHERE pref_origin <> ''`)
	if err != nil {
		return fmt.Errorf("store: sync preferences: %w", err)
	}
	var members []domain.MemberID
	for rows.Next() {
		var m domain.MemberID
		if err = rows.Scan(&m); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: sync preferences: %w", err)
		}
		members = append(members, m)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("store: sync preferences: %w", err)
	}
	var errs []error
	for _, m := range members {
		errs = append(errs, d.SyncPreferencesIntoMemory(ctx, m))
	}
	return errors.Join(errs...)
}

// memberPreferenceIDsTx is every preference id the member has, in either
// table.
func memberPreferenceIDsTx(ctx context.Context, tx *sql.Tx, member domain.MemberID) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM member_preferences WHERE member_id = ?1
		UNION SELECT pref_origin FROM assistant_memory WHERE member_id = ?1 AND pref_origin <> '' ORDER BY 1`, member)
	if err != nil {
		return nil, fmt.Errorf("store: preference ids: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: preference ids: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// syncPreferenceTx brings preference prefID into M's tables. With on
// false it only removes or narrows what M already holds: a deleted
// preference purges its lineage, and a text edit replaces the body of an
// erase_on_edit current entry in place.
func (d *DB) syncPreferenceTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, prefID string, on bool) error {
	p, err := scanPreference(tx.QueryRowContext(ctx,
		`SELECT `+preferenceColumns+` FROM member_preferences WHERE member_id = ? AND id = ?`, member, prefID))
	gone := errors.Is(err, sql.ErrNoRows)
	if err != nil && !gone {
		return fmt.Errorf("store: sync preference: %w", err)
	}
	cur, err := getMemoryEntry(ctx, tx, member, `m.pref_origin = ? AND m.state <> 'superseded'`, prefID)
	missing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !missing {
		return fmt.Errorf("store: sync preference: %w", err)
	}
	switch {
	case gone && missing:
		return nil
	case gone:
		_, err = d.purgeMemoryLineageTx(ctx, tx, member, cur.ID, memstore.PurgeReplay, "")
		return err
	case missing:
		if !on {
			return nil
		}
		var purged bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_memory_purges WHERE entry_id = ?)`, prefID).Scan(&purged); err != nil {
			return fmt.Errorf("store: sync preference: %w", err)
		}
		if purged {
			return nil
		}
		return createPreferenceEntryTx(ctx, tx, p)
	}
	next := cur
	change := ""
	if cur.Body != p.Text || cur.WorkspaceID != domain.WorkspaceID(p.WorkspaceID) {
		if !on && !cur.EraseOnEdit {
			return nil
		}
		next.Body = p.Text
		if on {
			next.WorkspaceID = domain.WorkspaceID(p.WorkspaceID)
		}
		change = memstore.ChangeEdit
	}
	if on && cur.State != prefState(p.Enabled) {
		next.State = prefState(p.Enabled)
		if change == "" {
			change = map[bool]string{true: memstore.ChangeOn, false: memstore.ChangeOff}[p.Enabled]
		}
	}
	if change == "" {
		return nil
	}
	if _, err = writeMemoryVersionTx(ctx, tx, cur, next, change, memstore.ByPerson, ""); err != nil {
		return err
	}
	ruleState, reason := "active", ""
	if next.State != memstore.StateActive {
		ruleState, reason = "off", "off"
	}
	at, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET words = ?, workspace_id = NULLIF(?, ''), changed_at = ?,
		state = CASE WHEN state IN ('active', 'off') THEN ? ELSE state END,
		ended_reason = CASE WHEN state IN ('active', 'off') THEN ? ELSE ended_reason END
		WHERE member_id = ? AND entry_id = ? AND held = 0`,
		next.Body, string(next.WorkspaceID), at, ruleState, reason, member, cur.ID); err != nil {
		return fmt.Errorf("store: sync preference rule: %w", err)
	}
	return nil
}

func createPreferenceEntryTx(ctx context.Context, tx *sql.Tx, p Preference) error {
	source, err := preferenceSourceKind(p.Source)
	if err != nil {
		return err
	}
	var history bool
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT memory_history FROM assistant_settings WHERE member_id = ?), 0)`,
		p.MemberID).Scan(&history); err != nil {
		return fmt.Errorf("store: sync preference: %w", err)
	}
	e, err := putMemoryEntryTx(ctx, tx, p.MemberID, p.ID, memstore.Write{
		Kind: memstore.KindRule, Slug: preferenceSlug(p.ID), Body: p.Text, WrittenBy: memstore.ByPerson,
		SourceKind: source, SourceRef: p.SourceRef, Trust: memstore.LevelPerson, State: prefState(p.Enabled),
		WorkspaceID: domain.WorkspaceID(p.WorkspaceID), SaidAt: p.CreatedAt,
	}, false)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET pref_origin = ?, erase_on_edit = ? WHERE member_id = ? AND id = ?`,
		p.ID, !history, p.MemberID, e.ID); err != nil {
		return fmt.Errorf("store: sync preference: %w", err)
	}
	return importPreferenceRuleTx(ctx, tx, p, e.ID, history)
}
