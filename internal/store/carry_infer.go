package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The states of a carry proposal and the effect its Yes has.
const (
	ProposalShown      = "shown"
	ProposalAccepted   = "accepted"
	ProposalKeptAsking = "kept_asking"
	ProposalWithdrawn  = "withdrawn"

	CarryEffectCarryTree = "carry_tree"
	CarryEffectRuleOff   = "rule_off"
)

// CarryProposal is a suggestion the server raised for a member: Key is
// agreement:<tree>, rule:<id> or tree:<root>; EffectRef the tree root or
// rule id Yes acts on; BesideKey the decision it names.
type CarryProposal struct {
	ID             string
	MemberID       domain.MemberID
	Key            string
	Effect         string
	EffectRef      string
	BesideKey      string
	Streak         int
	State          string
	CreatedAt      time.Time
	AnsweredAt     time.Time
	AnsweredDevice string
	Version        int
}

const carryProposalColumns = `id, member_id, key, effect, effect_ref, beside_key, streak, state, created_at,
	answered_at, answered_device, version`

func scanCarryProposal(row interface{ Scan(...any) error }) (*CarryProposal, error) {
	var p CarryProposal
	var created int64
	var answered sql.NullInt64
	if err := row.Scan(&p.ID, &p.MemberID, &p.Key, &p.Effect, &p.EffectRef, &p.BesideKey, &p.Streak, &p.State, &created,
		&answered, &p.AnsweredDevice, &p.Version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("store: read carry proposal: %w", err)
	}
	p.CreatedAt = time.Unix(0, created)
	if answered.Valid {
		p.AnsweredAt = time.Unix(0, answered.Int64)
	}
	return &p, nil
}

// CarryProposalBounds are what InsertCarryProposal checks in the
// transaction that writes: fewer than PerDay of the member's proposals
// raised at or after DaySince, no proposal for the key answered Keep
// asking at or after QuietSince and, with OncePerQuiet, none for the key
// raised at or after QuietSince.
type CarryProposalBounds struct {
	DaySince     time.Time
	PerDay       int
	QuietSince   time.Time
	OncePerQuiet bool
}

// InsertCarryProposal writes p shown at version 1, sets its id and
// reports true, when b allows it; false writes none. It returns
// ErrConflict when the member has a shown proposal for p.Key.
func (d *DB) InsertCarryProposal(ctx context.Context, p *CarryProposal, b CarryProposalBounds) (bool, error) {
	id, idErr := newID("cpr")
	if idErr != nil {
		return false, idErr
	}
	wrote := false
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		n, err := carryProposalsSince(ctx, tx, p.MemberID, b.DaySince)
		if err != nil || n >= b.PerDay {
			return err
		}
		_, err = lastKeptAsking(ctx, tx, p.MemberID, p.Key, b.QuietSince)
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if b.OncePerQuiet {
			if _, err = lastCarryProposal(ctx, tx, p.MemberID, p.Key, b.QuietSince); !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO carry_proposals (id, member_id, key, effect, effect_ref, beside_key, streak,
			state, created_at, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
			id, p.MemberID, p.Key, p.Effect, p.EffectRef, p.BesideKey, p.Streak, ProposalShown, p.CreatedAt.UnixNano()); err != nil {
			return fmt.Errorf("store: record carry proposal: %w", mapConstraint(err, ErrNotFound))
		}
		wrote = true
		return nil
	})
	if err != nil || !wrote {
		return false, err
	}
	p.ID, p.State, p.Version = id, ProposalShown, 1
	return true, nil
}

// OpenCarryProposal returns member's shown proposal for key, or
// ErrNotFound.
func (d *DB) OpenCarryProposal(ctx context.Context, member domain.MemberID, key string) (*CarryProposal, error) {
	return scanCarryProposal(d.db.QueryRowContext(ctx, `SELECT `+carryProposalColumns+` FROM carry_proposals
		WHERE member_id = ? AND key = ? AND state = 'shown'`, member, key))
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// carryProposalsSince counts member's proposals raised at or after since,
// in any state.
func carryProposalsSince(ctx context.Context, q rowQuerier, member domain.MemberID, since time.Time) (int, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM carry_proposals WHERE member_id = ? AND created_at >= ?`,
		member, since.UnixNano()).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count carry proposals: %w", err)
	}
	return n, nil
}

// lastKeptAsking returns member's latest proposal for key answered Keep
// asking at or after since, or ErrNotFound.
func lastKeptAsking(ctx context.Context, q rowQuerier, member domain.MemberID, key string, since time.Time) (*CarryProposal, error) {
	return scanCarryProposal(q.QueryRowContext(ctx, `SELECT `+carryProposalColumns+` FROM carry_proposals
		WHERE member_id = ? AND key = ? AND state = 'kept_asking' AND answered_at >= ?
		ORDER BY answered_at DESC LIMIT 1`, member, key, since.UnixNano()))
}

// lastCarryProposal returns member's latest proposal for key raised at or
// after since, in any state, or ErrNotFound.
func lastCarryProposal(ctx context.Context, q rowQuerier, member domain.MemberID, key string, since time.Time) (*CarryProposal, error) {
	return scanCarryProposal(q.QueryRowContext(ctx, `SELECT `+carryProposalColumns+` FROM carry_proposals
		WHERE member_id = ? AND key = ? AND created_at >= ?
		ORDER BY created_at DESC LIMIT 1`, member, key, since.UnixNano()))
}

// CarryProposalAnswer moves a member's shown proposal ID, seen at Version,
// to To: accepted, kept_asking or withdrawn.
type CarryProposalAnswer struct {
	Member  domain.MemberID
	ID      string
	To      string
	Device  string
	Version int
	At      time.Time
}

// AnswerCarryProposal applies a and returns the row. Another member's
// proposal is ErrNotFound; a proposal no longer shown or at another
// version returns the current row with ErrConflict.
func (d *DB) AnswerCarryProposal(ctx context.Context, a CarryProposalAnswer) (*CarryProposal, error) {
	switch a.To {
	case ProposalAccepted, ProposalKeptAsking, ProposalWithdrawn:
	default:
		return nil, fmt.Errorf("store: a carry proposal cannot move to %q", a.To)
	}
	var out *CarryProposal
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanCarryProposal(tx.QueryRowContext(ctx, `SELECT `+carryProposalColumns+` FROM carry_proposals
			WHERE id = ? AND member_id = ?`, a.ID, a.Member))
		if err != nil {
			return err
		}
		if cur.State != ProposalShown || cur.Version != a.Version {
			out = cur
			return ErrConflict
		}
		if _, err = tx.ExecContext(ctx, `UPDATE carry_proposals SET state = ?, answered_at = ?, answered_device = ?,
			version = version + 1 WHERE id = ? AND version = ?`, a.To, a.At.UnixNano(), a.Device, a.ID, a.Version); err != nil {
			return fmt.Errorf("store: answer carry proposal: %w", err)
		}
		cur.State, cur.AnsweredAt, cur.AnsweredDevice, cur.Version = a.To, a.At, a.Device, cur.Version+1
		out = cur
		return nil
	})
	return out, err
}
