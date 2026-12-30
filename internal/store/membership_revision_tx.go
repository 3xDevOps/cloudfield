package store

import (
	"context"
	"database/sql"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// MembershipRevisionTx returns the latest sequence for this binding in
// the caller's snapshot. The caller supplies an independently observed
// membership and must also check the installation, writer and action grant.
// The sequence is meaningful only within this installation's retained
// stream. It is neither the opaque binding revision nor a grant.
func MembershipRevisionTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, provider, subject string, expected Membership) (int64, error) {
	if tx == nil || member == "" || provider != "github" || !canonicalMembershipSubject(subject) ||
		!expected.Role.Valid() || !validRevision(expected.Revision) {
		return 0, ErrMembershipUncertain
	}
	checkpoint, _, err := readMembershipHistory(ctx, tx, nil, false)
	if err != nil {
		return 0, err
	}
	if current, ok := checkpoint.Roster[subject]; !ok || current != expected {
		return 0, ErrMembershipUncertain
	}

	// The checked roster already binds the role and opaque revision to
	// this subject. Bind that exact identity to the caller's member too.
	var seq, count int64
	err = tx.QueryRowContext(ctx, `
		SELECT (SELECT MAX(seq) FROM membership_history WHERE subject = ?),
		       COUNT(*) FROM member_identities
		WHERE provider = ? AND subject = ? AND member_id = ? AND revision = ?`,
		subject, provider, subject, member, expected.Revision).Scan(&seq, &count)
	if err != nil {
		return 0, err
	}
	if count != 1 || seq <= 0 || seq > checkpoint.Sequence {
		return 0, ErrMembershipUncertain
	}
	return seq, nil
}
