package store

import (
	"context"
	"database/sql"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ParkImage names one parked image: a checkout can have a selected image
// and older ones no reader could open.
type ParkImage struct {
	Checkout domain.RunID
	Manifest artifact.Digest
}

// ForgetShownParks drops the images ShownParks lists for run only when
// they are exactly shown, the set its member acted on, so a discard made
// from an old view removes nothing of a later park. ErrConflict otherwise.
func (d *DB) ForgetShownParks(ctx context.Context, run domain.RunID, shown map[ParkImage]bool) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		parks, err := shownParks(ctx, tx, run)
		if err != nil {
			return err
		}
		if len(parks) == 0 || len(parks) != len(shown) {
			return ErrConflict
		}
		for _, p := range parks {
			if !shown[ParkImage{p.Checkout, p.Manifest}] {
				return ErrConflict
			}
		}
		for _, p := range parks {
			if _, err = tx.ExecContext(ctx, `DELETE FROM parked_checkouts
				WHERE run_id = ? AND checkout = ? AND manifest = ?`, run, p.Checkout, p.Manifest[:]); err != nil {
				return err
			}
		}
		return nil
	})
}
