package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ParkCheckout keeps every image until an explicit discard, a verified
// subsequent carry or deletion of the session. A retry of the same park
// never replaces an earlier disk.
func (d *DB) ParkCheckout(ctx context.Context, objects *artifact.Folder, candidate artifact.Park, disk io.Reader) (artifact.Receipt, error) {
	p, err := objects.SavePark(ctx, candidate, disk)
	if err != nil {
		return artifact.Receipt{}, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return artifact.Receipt{}, err
	}
	commitErr := d.inTx(ctx, func(tx *sql.Tx) error {
		if syncErr := requireDurableWriter(ctx, tx); syncErr != nil {
			return syncErr
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO parked_checkouts(run_id, checkout, manifest, park)
			SELECT id, ?, ?, ? FROM runs WHERE id = ? AND vm_generation = ?
			ON CONFLICT(run_id, checkout, manifest) DO UPDATE SET park = excluded.park
			WHERE parked_checkouts.park = excluded.park`,
			p.Checkout, p.Manifest[:], raw, p.Run, p.Generation)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
		return nil
	})
	if commitErr != nil {
		return artifact.Receipt{}, fmt.Errorf("store: record parked checkout: %w", commitErr)
	}
	return artifact.Receipt{
		Run: p.Run, Generation: p.Generation, Wake: p.Wake, Checkout: p.Checkout,
		Kind: "park", Manifest: p.Manifest, Size: p.Size, At: p.At, Clean: p.Clean,
	}, nil
}

func (d *DB) ParkedCheckout(ctx context.Context, run, key domain.RunID, manifest artifact.Digest) (artifact.Park, error) {
	var raw []byte
	err := d.db.QueryRowContext(ctx, `SELECT park FROM parked_checkouts
		WHERE run_id = ? AND checkout = ? AND manifest = ?`, run, key, manifest[:]).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return artifact.Park{}, ErrNotFound
	}
	if err != nil {
		return artifact.Park{}, fmt.Errorf("store: read parked checkout: %w", err)
	}
	var p artifact.Park
	if err = json.Unmarshal(raw, &p); err != nil {
		return artifact.Park{}, fmt.Errorf("store: decode parked checkout: %w", err)
	}
	if p.Run != run || p.Checkout != key || p.Manifest != manifest {
		return artifact.Park{}, errors.New("store: parked checkout does not match its record")
	}
	return p, nil
}

// ForgetPark takes the exact manifest shown to the member so a delayed
// discard cannot remove a more recent park of the same checkout.
func (d *DB) ForgetPark(ctx context.Context, run, key domain.RunID, manifest artifact.Digest) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM parked_checkouts
			WHERE run_id = ? AND checkout = ? AND manifest = ?`, run, key, manifest[:])
		return err
	})
}
