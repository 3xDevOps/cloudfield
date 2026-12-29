package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Membership is the role an account's member holds, with the revision of
// that binding: an opaque value replaced in the transaction of every
// write that binds or moves the account, or changes its member's role,
// approval or merge state.
type Membership struct {
	Member   domain.MemberID
	Role     domain.Role
	Revision string
}

// ErrMembershipUncertain is a membership the database cannot state: the
// member is pending or merged, or a stored value is not valid.
var ErrMembershipUncertain = errors.New("store: membership is not certain")

type MembershipStore interface {
	// LookupMembership returns the membership of (provider, subject), read
	// in one statement, and nil when no member has that account.
	LookupMembership(ctx context.Context, provider, subject string) (*Membership, error)
}

var _ MembershipStore = (*DB)(nil)

// Errors never carry the account: the caller may log them.
func (d *DB) LookupMembership(ctx context.Context, provider, subject string) (*Membership, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT i.member_id, COALESCE(m.role, ''), COALESCE(m.pending, 1), COALESCE(m.merged_into, ''), i.revision
		 FROM member_identities i LEFT JOIN members m ON m.id = i.member_id
		 WHERE i.provider = ? AND i.subject = ? LIMIT 2`, provider, subject)
	if err != nil {
		return nil, fmt.Errorf("store: lookup membership: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		found      *Membership
		pending    bool
		mergedInto string
	)
	for rows.Next() {
		if found != nil {
			return nil, ErrMembershipUncertain
		}
		found = &Membership{}
		if err = rows.Scan(&found.Member, &found.Role, &pending, &mergedInto, &found.Revision); err != nil {
			return nil, fmt.Errorf("store: lookup membership: %w", err)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: lookup membership: %w", err)
	}
	if found == nil {
		return nil, nil
	}
	if pending || mergedInto != "" || !found.Role.Valid() || !validRevision(found.Revision) {
		return nil, ErrMembershipUncertain
	}
	return found, nil
}

func validRevision(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
