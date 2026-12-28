package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// BudgetKind is what a budget charge counts.
type BudgetKind string

const (
	BudgetWake   BudgetKind = "wake"
	BudgetAnswer BudgetKind = "answer"
	BudgetLaunch BudgetKind = "launch"
)

func (k BudgetKind) known() bool {
	return k == BudgetWake || k == BudgetAnswer || k == BudgetLaunch
}

// BudgetWindow is how long a charge counts toward its limit.
const BudgetWindow = 24 * time.Hour

// BudgetLimits are how many of each charge a member's Assistant may make
// in BudgetWindow, and how many sessions it launched alone may be live.
type BudgetLimits struct{ Wakes, AnswersPerTree, Launches, Live int }

// DefaultBudgetLimits are the limits every member has.
var DefaultBudgetLimits = BudgetLimits{Wakes: 100, AnswersPerTree: 24, Launches: 6, Live: 3}

// BudgetCharge is one counted thing: a wake (Ref the batch id), an answer
// (Ref the need key, TreeRoot its session tree) or a launch (Ref the run).
type BudgetCharge struct {
	Member   domain.MemberID
	Kind     BudgetKind
	Ref      string
	TreeRoot domain.RunID
	At       time.Time
}

// BudgetUse is a member's counts at At: the window's charges, Answers per
// tree root, Live counted now, and when the oldest wake leaves the window.
type BudgetUse struct {
	At                    time.Time
	Wakes, Launches, Live int
	Answers               map[domain.RunID]int
	WakeFrees             *time.Time
	// WakeLast is the newest wake charge in the window.
	WakeLast *time.Time
}

// AssistantBudgetStore keeps the charges of members' Assistants.
type AssistantBudgetStore interface {
	// ChargeBudget records c when fewer than limit charges of c.Kind (of
	// c.TreeRoot for answers) lie in the window before c.At, and reports
	// the charges counted after it; a charge already recorded for c.Ref
	// reports charged and records nothing.
	ChargeBudget(ctx context.Context, c BudgetCharge, limit int) (charged bool, used int, err error)
	BudgetUse(ctx context.Context, member domain.MemberID, at time.Time) (BudgetUse, error)
	// NoteOnce reports true and records topic when the member was not told
	// of topic in the BudgetWindow before at.
	NoteOnce(ctx context.Context, member domain.MemberID, topic string, at time.Time) (bool, error)
	// PruneBudgetCharges deletes charges older than before, except launch
	// charges whose run is still live.
	PruneBudgetCharges(ctx context.Context, before time.Time) (int64, error)
}

var _ AssistantBudgetStore = (*DB)(nil)

// liveLaunch matches a launch charge c whose run has not ended.
const liveLaunch = `c.kind = 'launch' AND EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = c.ref
	AND r.status NOT IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted'))`

func (d *DB) ChargeBudget(ctx context.Context, c BudgetCharge, limit int) (bool, int, error) {
	var charged bool
	var used int
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		charged, used, err = chargeBudget(ctx, tx, c, limit)
		return err
	})
	if err != nil {
		return false, 0, err
	}
	return charged, used, nil
}

// chargeBudget is ChargeBudget in tx. The count and the insert are one
// statement, so two callers cannot both take the last unit.
func chargeBudget(ctx context.Context, tx *sql.Tx, c BudgetCharge, limit int) (bool, int, error) {
	if limit < 1 {
		return false, 0, fmt.Errorf("store: budget limit must be at least 1, not %d", limit)
	}
	if !c.Kind.known() {
		return false, 0, fmt.Errorf("store: charge budget of %s: unknown kind %q", c.Member, c.Kind)
	}
	at, err := encodeTime(c.At)
	if err != nil {
		return false, 0, fmt.Errorf("store: charge %s budget: %w", c.Kind, err)
	}
	from := at - int64(BudgetWindow)
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_budget_charges WHERE member_id = ? AND kind = ? AND ref = ?`,
		c.Member, c.Kind, c.Ref).Scan(&exists)
	if err != nil {
		return false, 0, fmt.Errorf("store: charge %s budget: %w", c.Kind, err)
	}
	const counted = `SELECT COUNT(*) FROM assistant_budget_charges WHERE member_id = ?1 AND kind = ?2 AND at > ?3 AND (?2 <> 'answer' OR tree_root = ?4)`
	charged := exists == 1
	if !charged {
		res, insErr := tx.ExecContext(ctx, `INSERT INTO assistant_budget_charges (member_id, kind, ref, tree_root, at)
			SELECT ?1, ?2, ?5, ?4, ?6 WHERE (`+counted+`) < ?7
			ON CONFLICT (member_id, kind, ref) DO NOTHING`,
			c.Member, c.Kind, from, c.TreeRoot, c.Ref, at, limit)
		if insErr != nil {
			return false, 0, fmt.Errorf("store: charge %s budget of %s: %w", c.Kind, c.Member, mapConstraint(insErr, ErrNotFound))
		}
		n, insErr := res.RowsAffected()
		if insErr != nil {
			return false, 0, fmt.Errorf("store: charge %s budget of %s: %w", c.Kind, c.Member, insErr)
		}
		charged = n == 1
	}
	var used int
	if err = tx.QueryRowContext(ctx, counted, c.Member, c.Kind, from, c.TreeRoot).Scan(&used); err != nil {
		return false, 0, fmt.Errorf("store: count %s budget of %s: %w", c.Kind, c.Member, err)
	}
	return charged, used, nil
}

func refundBudget(ctx context.Context, ex execer, member domain.MemberID, kind BudgetKind, ref string) error {
	_, err := ex.ExecContext(ctx, `DELETE FROM assistant_budget_charges WHERE member_id = ? AND kind = ? AND ref = ?`, member, kind, ref)
	return err
}

func (d *DB) BudgetUse(ctx context.Context, member domain.MemberID, at time.Time) (BudgetUse, error) {
	use := BudgetUse{At: at, Answers: map[domain.RunID]int{}}
	now, err := encodeTime(at)
	if err != nil {
		return use, fmt.Errorf("store: budget use of %s: %w", member, err)
	}
	from := now - int64(BudgetWindow)
	rows, err := d.db.QueryContext(ctx, `SELECT kind, tree_root, COUNT(*), MIN(at), MAX(at) FROM assistant_budget_charges
		WHERE member_id = ? AND at > ? GROUP BY kind, tree_root`, member, from)
	if err != nil {
		return use, fmt.Errorf("store: budget use of %s: %w", member, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var kind BudgetKind
		var root domain.RunID
		var n int
		var oldest, newest int64
		if err = rows.Scan(&kind, &root, &n, &oldest, &newest); err != nil {
			return use, fmt.Errorf("store: budget use of %s: %w", member, err)
		}
		switch kind {
		case BudgetWake:
			use.Wakes += n
			frees := decodeTime(oldest).Add(BudgetWindow)
			last := decodeTime(newest)
			use.WakeFrees, use.WakeLast = &frees, &last
		case BudgetLaunch:
			use.Launches += n
		case BudgetAnswer:
			use.Answers[root] += n
		default:
			return use, fmt.Errorf("store: budget use of %s: unknown kind %q", member, kind)
		}
	}
	if err = rows.Err(); err != nil {
		return use, fmt.Errorf("store: budget use of %s: %w", member, err)
	}
	if err = d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_budget_charges c WHERE c.member_id = ? AND `+liveLaunch,
		member).Scan(&use.Live); err != nil {
		return use, fmt.Errorf("store: live launches of %s: %w", member, err)
	}
	return use, nil
}

func (d *DB) NoteOnce(ctx context.Context, member domain.MemberID, topic string, at time.Time) (bool, error) {
	now, err := encodeTime(at)
	if err != nil {
		return false, fmt.Errorf("store: note %s for %s: %w", topic, member, err)
	}
	res, err := d.db.ExecContext(ctx, `INSERT INTO assistant_wake_notices (member_id, topic, sent_at) VALUES (?1, ?2, ?3)
		ON CONFLICT (member_id, topic) DO UPDATE SET sent_at = excluded.sent_at WHERE sent_at <= ?4`,
		member, topic, now, now-int64(BudgetWindow))
	if err != nil {
		return false, fmt.Errorf("store: note %s for %s: %w", topic, member, mapConstraint(err, ErrNotFound))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: note %s for %s: %w", topic, member, err)
	}
	return n == 1, nil
}

// ForgetNote removes the note of topic NoteOnce recorded for member at
// at, so a push that was not delivered can be sent again.
func (d *DB) ForgetNote(ctx context.Context, member domain.MemberID, topic string, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: forget %s for %s: %w", topic, member, err)
	}
	if _, err = d.db.ExecContext(ctx, `DELETE FROM assistant_wake_notices WHERE member_id = ? AND topic = ? AND sent_at = ?`,
		member, topic, when); err != nil {
		return fmt.Errorf("store: forget %s for %s: %w", topic, member, err)
	}
	return nil
}

func (d *DB) PruneBudgetCharges(ctx context.Context, before time.Time) (int64, error) {
	at, err := encodeTime(before)
	if err != nil {
		return 0, fmt.Errorf("store: prune budget charges: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `DELETE FROM assistant_budget_charges AS c WHERE c.at < ? AND NOT (`+liveLaunch+`)`, at)
	if err != nil {
		return 0, fmt.Errorf("store: prune budget charges: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: prune budget charges: %w", err)
	}
	return n, nil
}
