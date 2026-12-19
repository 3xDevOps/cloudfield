package store

import (
	"cmp"
	"context"
	"database/sql"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ForgetSelectedParks drops run's selected parks only when they are exactly
// shown, the set its member acted on, so a discard made from an old view
// removes nothing of a later park. ErrConflict otherwise.
func (d *DB) ForgetSelectedParks(ctx context.Context, run domain.RunID, shown map[domain.RunID]artifact.Digest) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT checkout, manifest FROM parked_checkouts WHERE run_id = ? AND selected = 1", run)
		if err != nil {
			return err
		}
		selected := 0
		for rows.Next() {
			var key domain.RunID
			var manifest []byte
			if err = rows.Scan(&key, &manifest); err != nil {
				break
			}
			if want, ok := shown[key]; !ok || string(manifest) != string(want[:]) {
				err = ErrConflict
				break
			}
			selected++
		}
		if err = cmp.Or(err, rows.Close(), rows.Err()); err != nil {
			return err
		}
		if selected == 0 || selected != len(shown) {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM parked_checkouts WHERE run_id = ? AND selected = 1", run)
		return err
	})
}
