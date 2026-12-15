package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
	if err := f(tx, r); err != nil {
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
		case state == "off" && r.State == "active":
			if err := d.endRuleTx(ctx, tx, r, "off", "off", now); err != nil {
				return err
			}
			return addRuleEvent(ctx, tx, r, "off", now, by)
		case state == "active" && r.State == "off":
			if r.UntilAt != nil && !r.UntilAt.After(now) {
				return ErrRuleEnded{At: *r.UntilAt}
			}
			var active int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_rules WHERE member_id = ? AND state = 'active'`, member).Scan(&active); err != nil {
				return err
			}
			if active >= maxActiveRules {
				return ErrRuleLimit
			}
			if err := d.endRuleTx(ctx, tx, r, "active", "", now); err != nil {
				return err
			}
			return addRuleEvent(ctx, tx, r, "on", now, by)
		}
		return fmt.Errorf("%w: rule %s is %s, not %s", ErrConflict, r.ID, r.State, map[string]string{"off": "active", "active": "off"}[state])
	})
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
		if err := d.endRuleTx(ctx, tx, old, "active", "", now); err != nil {
			return err
		}
		if old.FromPreference {
			if err := d.entries().mirrorPreferenceTx(ctx, tx, member, old.EntryID, RuleMirror{Words: &old.Words}); err != nil {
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

// RulesBudget is the part of MEMORY.md that rules fill before they take
// index space.
const RulesBudget = 6144

// ruleLineBytes is what a rule takes in the rules part: its words and a
// line end. A kept restriction has no words; MEMORY.md renders it as one
// server line, counted here by its predicate.
func ruleLineBytes(r MemberRule) int {
	if r.Held {
		return len(r.Predicate) + 1
	}
	return len(r.Words) + 1
}

// RulesForMemory orders member's active rules for the rules part of
// MEMORY.md: enforced rules oldest first, then judged rules newest first,
// then rules that came from preferences newest first. loaded fills
// RulesBudget in that order; left are the rest.
func (d *DB) RulesForMemory(ctx context.Context, member domain.MemberID, now time.Time) (loaded, left []MemberRule, bytes int, err error) {
	rules, err := queryMemberRules(ctx, d.db, `SELECT `+memberRuleColumns+` FROM member_rules WHERE member_id = ? AND state = 'active'
		ORDER BY CASE WHEN enforcement = 'enforced' THEN 0 WHEN from_preference = 0 THEN 1 ELSE 2 END,
			CASE WHEN enforcement = 'enforced' THEN created_at ELSE -created_at END, id`, member)
	if err != nil {
		return nil, nil, 0, err
	}
	for i, r := range rules {
		n := ruleLineBytes(r)
		if bytes+n > RulesBudget {
			return loaded, rules[i:], bytes, nil
		}
		loaded, bytes = append(loaded, r), bytes+n
	}
	return loaded, nil, bytes, nil
}
