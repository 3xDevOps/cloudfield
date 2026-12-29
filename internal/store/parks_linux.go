package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ParkCheckout keeps every image until an explicit discard, a verified
// subsequent carry or deletion of the session. A retry of the same park
// never replaces an earlier disk.
func (d *DB) ParkCheckout(ctx context.Context, objects *artifact.Folder, candidate artifact.Park, disk io.Reader) (artifact.Receipt, error) {
	defer objects.Hold()()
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
		result, err := tx.ExecContext(ctx, `INSERT INTO parked_checkouts(run_id, checkout, manifest, park, conversation)
			SELECT id, ?, ?, ?, harness_session_id FROM visible_runs WHERE id = ? AND vm_generation = ?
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

// SelectParks makes a complete set available to a re-created sandbox.
// The caller holds the stopped VM through selection. A partial retry must
// never mix two snapshots of the same session.
func (d *DB) SelectParks(ctx context.Context, run domain.RunID, generation int64, wake uint64, keys []domain.RunID, receipts []artifact.Receipt) error {
	if len(keys) != len(receipts) {
		return ErrConflict
	}
	if err := artifact.VerifyDelete(run, generation, wake, artifact.Digest{}, keys, receipts); err != nil {
		return err
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE parked_checkouts SET selected = 0 WHERE run_id = ? AND selected = 1", run); err != nil {
			return err
		}
		for _, r := range receipts {
			var raw []byte
			err := tx.QueryRowContext(ctx, `UPDATE parked_checkouts SET selected = 1
				WHERE run_id = ? AND checkout = ? AND manifest = ?
				AND EXISTS (SELECT 1 FROM visible_runs WHERE id = ? AND vm_generation = ?)
				RETURNING park`, run, r.Checkout, r.Manifest[:], run, generation).Scan(&raw)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			var p artifact.Park
			if err = json.Unmarshal(raw, &p); err != nil {
				return err
			}
			if p.Run != run || p.Checkout != r.Checkout || p.Generation != generation || p.Wake != wake ||
				r.Kind != "park" || p.Manifest != r.Manifest || p.Size != r.Size || !p.At.Equal(r.At) || p.Clean != r.Clean {
				return ErrConflict
			}
		}
		return nil
	})
}

// UnselectParks keeps the images of keys but stops a reopen from
// restoring them over a checkout that holds more.
func (d *DB) UnselectParks(ctx context.Context, run domain.RunID, keys []domain.RunID) error {
	if len(keys) == 0 {
		return nil
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		for _, key := range keys {
			if _, err := tx.ExecContext(ctx, "UPDATE parked_checkouts SET selected = 0 WHERE run_id = ? AND checkout = ? AND selected = 1", run, key); err != nil {
				return err
			}
		}
		return nil
	})
}

// HasParkedCheckouts reports whether run keeps any checkout image.
func (d *DB) HasParkedCheckouts(ctx context.Context, run domain.RunID) (bool, error) {
	var kept bool
	err := d.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM parked_checkouts WHERE run_id = ?)", run).Scan(&kept)
	return kept, err
}

// SupersedeParks forgets every readable image of keys, selected or not,
// once a verified carry holds their work. An image no guest could read
// stays for export.
func (d *DB) SupersedeParks(ctx context.Context, run domain.RunID, keys []domain.RunID) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT checkout, manifest, park FROM parked_checkouts WHERE run_id = ?", run)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		type row struct {
			key      domain.RunID
			manifest []byte
		}
		var superseded []row
		for rows.Next() {
			var r row
			var raw []byte
			if err = rows.Scan(&r.key, &r.manifest, &raw); err != nil {
				return err
			}
			var p artifact.Park
			if err = json.Unmarshal(raw, &p); err != nil {
				return err
			}
			if p.Readable && slices.Contains(keys, r.key) {
				superseded = append(superseded, r)
			}
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, r := range superseded {
			if _, err = tx.ExecContext(ctx, `DELETE FROM parked_checkouts
				WHERE run_id = ? AND checkout = ? AND manifest = ?`, run, r.key, r.manifest); err != nil {
				return err
			}
		}
		return nil
	})
}

// ShownParks lists the images run's member may export or discard: the
// selected set a reopen restores, and every image no reader could open,
// which no later selection or carry replaces.
func (d *DB) ShownParks(ctx context.Context, run domain.RunID) ([]artifact.Park, error) {
	return shownParks(ctx, d.db, run)
}

func shownParks(ctx context.Context, q queryer, run domain.RunID) ([]artifact.Park, error) {
	rows, err := q.QueryContext(ctx, "SELECT checkout, manifest, park, selected FROM parked_checkouts WHERE run_id = ?", run)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var parks []artifact.Park
	for rows.Next() {
		var key domain.RunID
		var raw, manifest []byte
		var selected bool
		if err = rows.Scan(&key, &manifest, &raw, &selected); err != nil {
			return nil, err
		}
		var p artifact.Park
		if err = json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Run != run || p.Checkout != key || !bytes.Equal(p.Manifest[:], manifest) {
			return nil, errors.New("store: parked checkout does not match its record")
		}
		if selected || !p.Readable {
			parks = append(parks, p)
		}
	}
	return parks, rows.Err()
}

func (d *DB) SelectedParks(ctx context.Context, run domain.RunID) (map[domain.RunID]artifact.Park, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT checkout, manifest, park FROM parked_checkouts WHERE run_id = ? AND selected = 1", run)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	parks := make(map[domain.RunID]artifact.Park)
	for rows.Next() {
		var key domain.RunID
		var raw, manifest []byte
		if err = rows.Scan(&key, &manifest, &raw); err != nil {
			return nil, err
		}
		var p artifact.Park
		if err = json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Run != run || p.Checkout != key || !bytes.Equal(p.Manifest[:], manifest) {
			return nil, errors.New("store: parked checkout does not match selection")
		}
		parks[key] = p
	}
	return parks, rows.Err()
}
