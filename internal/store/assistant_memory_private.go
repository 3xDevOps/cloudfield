package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ErrNoPrivateMark refuses a private read whose mark could not be stored:
// the member's conversation is not the one that read.
var ErrNoPrivateMark = errors.New("store: the conversation that read a private entry has no stored session")

// MarkPrivateRead marks the member's conversation harnessSession as having
// read a private entry. The mark holds while that session is the stored
// one, so a new conversation clears it.
func (d *DB) MarkPrivateRead(ctx context.Context, member domain.MemberID, harnessSession string) error {
	if harnessSession == "" {
		return ErrNoPrivateMark
	}
	res, err := d.db.ExecContext(ctx, `UPDATE assistant_sessions SET private_read_session = ?
		WHERE member_id = ? AND harness_session_id = ?`, harnessSession, member, harnessSession)
	if err != nil {
		return fmt.Errorf("store: mark private read: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: mark private read: %w", err)
	}
	if n == 0 {
		return ErrNoPrivateMark
	}
	return nil
}
