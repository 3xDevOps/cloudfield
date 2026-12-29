package store

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The home manager imports store through profile, so its tests run in store_test.
var (
	LoginTestDBPath = templateDBPath
	OpenLoginTestDB = openTestDB
	LoginTestMember = mustCreateMember
	AddTestLogin    = addLogin
)

func (d *DB) SetLoginTestPending(ctx context.Context, member domain.MemberID, pending int) error {
	_, err := d.db.ExecContext(ctx, "UPDATE members SET pending=? WHERE id=?", pending, member)
	return err
}
