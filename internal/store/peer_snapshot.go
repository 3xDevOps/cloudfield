package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/peer"
)

// Snapshot reads a reservation and its sources together without holding the
// writer lock. Finish revalidates the evidence before publication.
func (s PeerStore) Snapshot(ctx context.Context, b peer.Binding, id string, read func(*sql.Tx, peer.Record) error) error {
	if s.Check == nil {
		return peer.ErrInvalid
	}
	tx, err := s.DB.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("store: begin peer snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := s.Now()
	p, err := peerByID(ctx, tx, b, id, now)
	if err != nil {
		return fmt.Errorf("store: peer snapshot: %w", err)
	}
	if p.revoked || p.Binding != b || p.State != "pending" || !now.Before(*p.ExpiresAt) {
		return peer.ErrUnavailable
	}
	a, owner, err := PeerActors(ctx, tx, b, p.Request)
	if err != nil {
		return err
	}
	if err = s.Check(ctx, tx, b, p.Record, a, owner, nil); err != nil {
		return err
	}
	if err = read(tx, p.Record); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: close peer snapshot: %w", err)
	}
	return nil
}
