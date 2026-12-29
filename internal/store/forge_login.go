package store

import (
	"context"
	"fmt"
	"strconv"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

var _ contextlevel.ForgeLogins = (*DB)(nil)

// ForgeMembers returns the members who signed in to the server with the
// forge account userID. A GitHub sign-in's subject is the numeric user id,
// so a renamed login keeps its member; an identity a session's account
// reports maps no one.
func (d *DB) ForgeMembers(ctx context.Context, forge string, userID int64) ([]domain.MemberID, error) {
	if forge != contextlevel.ForgeGitHub {
		return nil, fmt.Errorf("store: forge members: no sign-in through forge %q", forge)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT member_id FROM member_identities WHERE provider = ? AND subject = ? ORDER BY member_id`,
		edgeproto.ProviderGitHub, strconv.FormatInt(userID, 10))
	if err != nil {
		return nil, fmt.Errorf("store: forge members of %s user %d: %w", forge, userID, err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*domain.MemberID, error) {
		var m domain.MemberID
		return &m, row.Scan(&m)
	})
	if err != nil {
		return nil, fmt.Errorf("store: forge members of %s user %d: %w", forge, userID, err)
	}
	members := make([]domain.MemberID, len(out))
	for i, m := range out {
		members[i] = *m
	}
	return members, nil
}
