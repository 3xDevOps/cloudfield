package store

import (
	"context"
	"database/sql"
)

// AttachDraftJournal opens the controller journal on the same durable
// database as membership. Its transactions must see both sets of records.
func (d *DB) AttachDraftJournal(ctx context.Context, open func(*sql.DB) error) error {
	if err := d.inTx(ctx, func(tx *sql.Tx) error { return requireDurableWriter(ctx, tx) }); err != nil {
		return err
	}
	return open(d.db)
}
