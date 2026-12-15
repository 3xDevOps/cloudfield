package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// The mark holds while private_read_session names the conversation's
// current harness session, so New conversation, an agent switch and a
// replaced session each clear it without a write.
const privateReadHolds = `private_read_session <> '' AND private_read_session = harness_session_id`

// MarkPrivateRead marks the member's current conversation as one that read
// a private or private-touched entry. A member with no conversation
// session cannot be marked, and the read that asked fails.
func (d *DB) MarkPrivateRead(ctx context.Context, member domain.MemberID) error {
	res, err := d.db.ExecContext(ctx, `UPDATE assistant_sessions SET private_read_session = harness_session_id
		WHERE member_id = ? AND harness_session_id <> ''`, member)
	if err != nil {
		return fmt.Errorf("store: mark a private read: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: mark a private read: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("store: mark a private read: member %s has no Assistant conversation session", member)
	}
	return nil
}

// PrivateRead reports whether the member's current conversation read a
// private or private-touched entry.
func (d *DB) PrivateRead(ctx context.Context, member domain.MemberID) (bool, error) {
	return privateReadTx(ctx, d.db, member)
}

func privateReadTx(ctx context.Context, q queryRower, member domain.MemberID) (bool, error) {
	var marked bool
	err := q.QueryRowContext(ctx, `SELECT `+privateReadHolds+` FROM assistant_sessions WHERE member_id = ?`, member).Scan(&marked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: read the private mark: %w", err)
	}
	return marked, nil
}

// touchedPrivateTx is whether write w is stored touched_private: it says
// so, or it comes from a conversation that is marked.
func touchedPrivateTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, w memstore.Write) (bool, error) {
	if w.TouchedPrivate || !w.FromConversation {
		return w.TouchedPrivate, nil
	}
	return privateReadTx(ctx, tx, member)
}

// markIfPrivate marks the member's conversation when a conversation read
// returns a private or private-touched entry; the read fails if the mark
// cannot be written.
func (d *DB) markIfPrivate(ctx context.Context, member domain.MemberID, a memstore.Audience, read ...memstore.Entry) error {
	if a.Kind != memstore.AudienceKindConversation {
		return nil
	}
	for _, e := range read {
		if e.Kind == memstore.KindPrivate || e.TouchedPrivate {
			return d.MarkPrivateRead(ctx, member)
		}
	}
	return nil
}
