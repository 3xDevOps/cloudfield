package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// ErrRuleEnded refuses On for a rule whose end has passed; the handler
// words it for the person.
type ErrRuleEnded struct{ At time.Time }

func (e ErrRuleEnded) Error() string {
	return "store: the rule ended at " + e.At.UTC().Format(time.RFC3339)
}

// ErrRuleHeld refuses a change to a kept restriction other than Lift.
var ErrRuleHeld = errors.New("store: this rule is a restriction you kept; lift it instead")

// ruleTx runs f on member's rule id in one transaction.
func (d *DB) ruleTx(ctx context.Context, member domain.MemberID, id string, f func(tx *sql.Tx, r *MemberRule) error) (*MemberRule, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	r, err := getMemberRule(ctx, tx, member, id)
	if err != nil {
		return nil, err
	}
	if err = f(tx, r); err != nil {
		return nil, err
	}
	if r, err = getMemberRule(ctx, tx, member, id); err != nil {
		return nil, err
	}
	return r, tx.Commit()
}

// SetMemberRuleState turns one of member's rules off or back on.
func (d *DB) SetMemberRuleState(ctx context.Context, member domain.MemberID, id string, expected time.Time, state string, by RuleActor, now time.Time) (*MemberRule, error) {
	return d.ruleTx(ctx, member, id, func(tx *sql.Tx, r *MemberRule) error {
		switch {
		case r.Held:
			return ErrRuleHeld
		case !r.ChangedAt.Equal(expected):
			return fmt.Errorf("%w: rule %s changed since it was read", ErrConflict, r.ID)
		case state == "off" && r.State == "active", state == "active" && r.State == "off":
			return d.turnRuleTx(ctx, tx, r, state, by, now)
		}
		return fmt.Errorf("%w: rule %s is %s, not %s", ErrConflict, r.ID, r.State, map[string]string{"off": "active", "active": "off"}[state])
	})
}

// turnRuleTx turns r off, or back on, and records the event; a widening
// also writes its grant versions.
func (d *DB) turnRuleTx(ctx context.Context, tx *sql.Tx, r *MemberRule, state string, by RuleActor, now time.Time) error {
	kind, reason := "off", "off"
	if state == "active" {
		if r.UntilAt != nil && !r.UntilAt.After(now) {
			return ErrRuleEnded{At: *r.UntilAt}
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_rules WHERE member_id = ? AND state = 'active'`, r.Member).Scan(&active); err != nil {
			return err
		}
		if active >= maxActiveRules {
			return ErrRuleLimit
		}
		kind, reason = "on", ""
	}
	if err := d.endRuleTx(ctx, tx, r, state, reason, now); err != nil {
		return err
	}
	if err := addRuleEvent(ctx, tx, r, kind, now, by); err != nil {
		return err
	}
	if r.Direction == "widen" {
		return turnWideningTx(ctx, tx, r, state == "active", by, now)
	}
	return nil
}

// UndoMemberRule retires a rule saved in the last 24 hours and returns the
// rule it replaced by Edit to active.
func (d *DB) UndoMemberRule(ctx context.Context, member domain.MemberID, id string, by RuleActor, now time.Time) (*MemberRule, *MemberRule, error) {
	var restored *MemberRule
	r, err := d.ruleTx(ctx, member, id, func(tx *sql.Tx, r *MemberRule) error {
		switch {
		case r.Held:
			return ErrRuleHeld
		case r.State != "active":
			return fmt.Errorf("%w: rule %s is %s", ErrConflict, r.ID, r.State)
		case now.Sub(r.CreatedAt) > ruleUndoWindow:
			return ErrRuleUndoWindow
		}
		if err := d.endRuleTx(ctx, tx, r, "retired", "undo", now); err != nil {
			return err
		}
		if err := addRuleEvent(ctx, tx, r, "undone", now, by); err != nil {
			return err
		}
		if r.Supersedes == "" {
			return nil
		}
		old, err := getMemberRule(ctx, tx, member, r.Supersedes)
		if err != nil {
			return err
		}
		if old.State != "superseded" {
			return nil
		}
		if err = d.endRuleTx(ctx, tx, old, "active", "", now); err != nil {
			return err
		}
		if old.FromPreference {
			if err = d.entries().mirrorPreferenceTx(ctx, tx, member, old.EntryID, RuleMirror{Words: &old.Words, Workspace: &old.Workspace}); err != nil {
				return fmt.Errorf("store: rule %s preference: %w", old.ID, err)
			}
		}
		restored, err = getMemberRule(ctx, tx, member, old.ID)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return r, restored, nil
}

// LiftRuleHold ends a restriction member kept when they forgot its words.
func (d *DB) LiftRuleHold(ctx context.Context, member domain.MemberID, id string, by RuleActor) (*MemberRule, error) {
	now := time.Now().UTC()
	return d.ruleTx(ctx, member, id, func(tx *sql.Tx, r *MemberRule) error {
		if !r.Held || r.State != "active" {
			return fmt.Errorf("%w: rule %s is not a restriction you kept", ErrConflict, r.ID)
		}
		if err := d.setRuleState(ctx, tx, r, "retired", "lifted", now); err != nil {
			return err
		}
		return addRuleEvent(ctx, tx, r, "lifted", now, by)
	})
}

// KeepLapsedRule is Keep on a lapsed rule: the rule applies again as it
// was, enforced or judged, until the new end (nil and "" for none).
func (d *DB) KeepLapsedRule(ctx context.Context, member domain.MemberID, id string, expected time.Time, untilAt *time.Time, untilEvent string, by RuleActor, now time.Time) (*MemberRule, error) {
	return d.ruleTx(ctx, member, id, func(tx *sql.Tx, r *MemberRule) error {
		switch {
		case r.State != "retired" || r.EndedReason != "lapsed":
			return fmt.Errorf("%w: rule %s has not lapsed", ErrConflict, r.ID)
		case !r.ChangedAt.Equal(expected):
			return fmt.Errorf("%w: rule %s changed since it was read", ErrConflict, r.ID)
		case untilAt != nil && !untilAt.After(now):
			return ErrRuleEnded{At: *untilAt}
		case untilEvent != "" && untilEvent == r.UntilEvent:
			return fmt.Errorf("%w: rule %s lapsed at %s; keep it with a new end or none", ErrConflict, r.ID, r.UntilEvent)
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_rules WHERE member_id = ? AND state = 'active'`, member).Scan(&active); err != nil {
			return err
		}
		if active >= maxActiveRules {
			return ErrRuleLimit
		}
		until, err := encodeTimePtr(untilAt)
		if err != nil {
			return err
		}
		at, err := encodeTime(now)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET state = 'active', ended_reason = '', until_at = ?,
			left_out = 0,
			until_event = NULLIF(?, ''), reviewed_at = NULL, changed_at = ? WHERE member_id = ? AND id = ?`,
			until, untilEvent, at, member, r.ID); err != nil {
			return fmt.Errorf("store: keep rule %s: %w", r.ID, err)
		}
		if r.EntryID != "" {
			ew := RuleEntryWrite{Body: r.Words, Workspace: r.Workspace, SourceKind: r.Source, SourceRef: r.SourceRef, SaidAt: r.SaidAt,
				Reason: r.Reason, ReasonBy: r.ReasonBy, UntilAt: untilAt, UntilEvent: untilEvent}
			if _, err = d.entries().putRuleEntryTx(ctx, tx, member, r.ID, ew); err != nil {
				return fmt.Errorf("store: rule %s entry: %w", r.ID, err)
			}
			if err = d.entries().setRuleEntryStateTx(ctx, tx, member, r.EntryID, "active"); err != nil {
				return fmt.Errorf("store: rule %s entry: %w", r.ID, err)
			}
		}
		if err = d.mirrorEnabled(ctx, tx, r, true); err != nil {
			return err
		}
		if err = addRuleEvent(ctx, tx, r, "edited", now, by); err != nil {
			return err
		}
		if r.Direction == "widen" {
			if err = approveWideningTx(ctx, tx, r, by, now); err != nil {
				return err
			}
		}
		return addAudit(ctx, tx, &AuditEntry{At: now, Member: member, Via: by.Via, Method: AuditRuleEdit,
			WorkspaceID: string(r.Workspace), Target: r.ID, Security: true})
	})
}

// RemoveLapsedRule marks a lapsed rule reviewed; it stays in History.
func (d *DB) RemoveLapsedRule(ctx context.Context, member domain.MemberID, id string, by RuleActor, now time.Time) (*MemberRule, error) {
	return d.ruleTx(ctx, member, id, func(tx *sql.Tx, r *MemberRule) error {
		if r.State != "retired" || r.EndedReason != "lapsed" {
			return fmt.Errorf("%w: rule %s has not lapsed", ErrConflict, r.ID)
		}
		at, err := encodeTime(now)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE member_rules SET reviewed_at = ? WHERE member_id = ? AND id = ?`, at, member, id); err != nil {
			return err
		}
		return addRuleEvent(ctx, tx, r, "dismissed", now, by)
	})
}

// EnforcedNarrowings are member's active enforced narrowings, kept
// restrictions included: what the narrowing gate matches a call against.
func (d *DB) EnforcedNarrowings(ctx context.Context, member domain.MemberID, now time.Time) ([]MemberRule, error) {
	if err := d.lapse(ctx, member, now); err != nil {
		return nil, err
	}
	return queryMemberRules(ctx, d.db, `SELECT `+memberRuleColumns+` FROM member_rules
		WHERE member_id = ? AND state = 'active' AND enforcement = 'enforced' AND direction = 'narrow' ORDER BY created_at, id`, member)
}

// CountRuleApplied records that one of member's rules turned a call into
// a card.
func (d *DB) CountRuleApplied(ctx context.Context, member domain.MemberID, id string, at time.Time) error {
	n, err := encodeTime(at)
	if err != nil {
		return err
	}
	res, err := d.db.ExecContext(ctx, `UPDATE member_rules SET applied_count = applied_count + 1, last_applied_at = ? WHERE member_id = ? AND id = ?`,
		n, member, id)
	if err != nil {
		return err
	}
	if k, err := res.RowsAffected(); err != nil || k == 0 {
		return errors.Join(err, fmt.Errorf("%w: rule %s", ErrNotFound, id))
	}
	return nil
}

// RulesForMemory is every active rule of member, held ones included, as
// MEMORY.md shows it; memfile.FitRules decides which of them load. left
// are the ids the latest MEMORY.md left out.
func (d *DB) RulesForMemory(ctx context.Context, member domain.MemberID, now time.Time) (rules []memfile.Rule, left []string, err error) {
	if err = d.lapse(ctx, member, now); err != nil {
		return nil, nil, err
	}
	active, err := queryMemberRules(ctx, d.db, `SELECT `+memberRuleColumns+` FROM member_rules WHERE member_id = ? AND state = 'active' ORDER BY id`, member)
	if err != nil {
		return nil, nil, fmt.Errorf("store: rules for MEMORY.md: %w", err)
	}
	rules = make([]memfile.Rule, 0, len(active))
	for i := range active {
		r := &active[i]
		fr := memfile.Rule{ID: r.ID, Enforced: r.Enforcement == "enforced", Held: r.Held, FromPreference: r.FromPreference,
			Words: r.Words, Workspace: r.Workspace, SaidAt: r.SaidAt, Reason: r.Reason, ReasonBy: r.ReasonBy}
		if r.UntilAt != nil {
			fr.UntilAt = *r.UntilAt
		}
		if r.UntilEvent != "" {
			u, perr := memstore.ParseUntilEvent(r.UntilEvent)
			if perr != nil {
				return nil, nil, fmt.Errorf("store: rule %s: %w", r.ID, perr)
			}
			fr.UntilEvent = &u
		}
		if r.EntryID != "" {
			e, gerr := d.GetMemoryEntry(ctx, member, r.EntryID, memstore.AudiencePage)
			if gerr != nil {
				return nil, nil, fmt.Errorf("store: rule %s: %w", r.ID, gerr)
			}
			fr.Path = e.Path()
		}
		rules = append(rules, fr)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id FROM member_rules WHERE member_id = ? AND state = 'active' AND left_out = 1 ORDER BY id`, member)
	if err != nil {
		return nil, nil, fmt.Errorf("store: rules left out of MEMORY.md: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, nil, fmt.Errorf("store: rules left out of MEMORY.md: %w", err)
		}
		left = append(left, id)
	}
	return rules, left, rows.Err()
}

// HoldRuleForForgetTx runs in the transaction that forgets member's entry
// entryID. An active enforced narrowing, or a judged one the latest
// MEMORY.md left out (which held every call in its scope), keeps its
// restriction with no words until the member lifts it; any other rule is
// retired with its words cleared. Run again, it does the same.
func HoldRuleForForgetTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string) error {
	r, err := scanMemberRule(tx.QueryRowContext(ctx, `SELECT `+memberRuleColumns+` FROM member_rules WHERE member_id = ? AND entry_id = ?`, member, entryID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	at, err := encodeTime(now)
	if err != nil {
		return err
	}
	var leftOut bool
	if err := tx.QueryRowContext(ctx, `SELECT left_out FROM member_rules WHERE member_id = ? AND id = ?`, member, r.ID).Scan(&leftOut); err != nil {
		return fmt.Errorf("store: keep rule %s: %w", r.ID, err)
	}
	overflow := r.Enforcement == "judged" && leftOut && !r.FromPreference
	if r.State == "active" && r.Direction == "narrow" && (r.Enforcement == "enforced" || overflow) {
		if _, err := tx.ExecContext(ctx, `UPDATE member_rules SET held = 1, words = '', reason = '', entry_id = NULL, changed_at = ?,
			enforcement = 'enforced', predicate = COALESCE(predicate, '{}')
			WHERE member_id = ? AND id = ?`, at, member, r.ID); err != nil {
			return fmt.Errorf("store: keep rule %s: %w", r.ID, err)
		}
		return addRuleEvent(ctx, tx, r, "held", now, RuleActor{})
	}
	if _, err := tx.ExecContext(ctx, `UPDATE member_rules SET state = 'retired', ended_reason = 'forgotten', words = '', reason = '',
		entry_id = NULL, changed_at = ? WHERE member_id = ? AND id = ?`, at, member, r.ID); err != nil {
		return fmt.Errorf("store: forget rule %s: %w", r.ID, err)
	}
	return nil
}

// lapse retires member's rules whose end has come, each with its entry, in
// one transaction. A rule ends at its time, when its session reaches a
// terminal status, or when its session's work is merged.
func (d *DB) lapse(ctx context.Context, member domain.MemberID, now time.Time) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := d.lapseDue(ctx, tx, member, now); err != nil {
		return err
	}
	return tx.Commit()
}

// lapseDue is lapse inside the caller's transaction.
func (d *DB) lapseDue(ctx context.Context, tx *sql.Tx, member domain.MemberID, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return err
	}
	terminal := `'completed', 'merged', 'abandoned', 'failed', 'interrupted'`
	due, err := queryMemberRules(ctx, tx, `SELECT `+memberRuleColumns+` FROM member_rules r WHERE member_id = ? AND state = 'active' AND held = 0 AND (
		until_at <= ?
		OR (until_event GLOB 'session_ended:*' AND EXISTS (SELECT 1 FROM visible_runs WHERE id = substr(r.until_event, 15) AND status IN (`+terminal+`)))
		OR (until_event GLOB 'session_merged:*' AND EXISTS (SELECT 1 FROM visible_runs WHERE id = substr(r.until_event, 16) AND status = 'merged')))`,
		member, at)
	if err != nil {
		return fmt.Errorf("store: rules due to lapse: %w", err)
	}
	for i := range due {
		if err := d.endRuleTx(ctx, tx, &due[i], "retired", "lapsed", now); err != nil {
			return err
		}
		if err := addRuleEvent(ctx, tx, &due[i], "lapsed", now, RuleActor{}); err != nil {
			return err
		}
	}
	return nil
}

// SetUnloadedRules records which of member's active rules the latest
// MEMORY.md left out.
func (d *DB) SetUnloadedRules(ctx context.Context, member domain.MemberID, ids []string) error {
	list, err := json.Marshal(append([]string{}, ids...))
	if err != nil {
		return err
	}
	if _, err = d.db.ExecContext(ctx, `UPDATE member_rules SET left_out = id IN (SELECT value FROM json_each(?))
		WHERE member_id = ? AND state = 'active'`, string(list), member); err != nil {
		return fmt.Errorf("store: record rules left out: %w", err)
	}
	return nil
}
