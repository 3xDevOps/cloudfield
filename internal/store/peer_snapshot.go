package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/peer"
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
	p, err := s.pending(ctx, tx, b, id, nil)
	if err != nil {
		return err
	}
	if err = read(tx, p); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: close peer snapshot: %w", err)
	}
	return nil
}

func (s PeerStore) pending(ctx context.Context, tx *sql.Tx, b peer.Binding, id string, reads []peer.Read) (peer.Record, error) {
	now := s.Now()
	p, err := peerByID(ctx, tx, b, id, now)
	if err != nil {
		return peer.Record{}, fmt.Errorf("store: peer snapshot: %w", err)
	}
	if p.revoked || p.Binding != b || p.State != "pending" || !now.Before(*p.ExpiresAt) {
		return peer.Record{}, peer.ErrUnavailable
	}
	a, owner, err := PeerActors(ctx, tx, b, p.Request)
	if err != nil {
		return peer.Record{}, err
	}
	if err = s.Check(ctx, tx, b, p.Record, a, owner, reads); err != nil {
		return peer.Record{}, err
	}
	if !s.Now().Before(*p.ExpiresAt) {
		return peer.Record{}, peer.ErrUnavailable
	}
	return p.Record, nil
}

// RecordOwnerRead commits the authorized run observation before the lease
// sample, which can consume the rest of the request's deadline.
func (s PeerStore) RecordOwnerRead(ctx context.Context, b peer.Binding, id string, reads []peer.Read) error {
	if s.Check == nil || len(reads) != 1 {
		return peer.ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		p, err := s.pending(ctx, tx, b, id, reads)
		if err != nil {
			return err
		}
		if p.EffectiveKind != "owner_of" {
			return peer.ErrInvalid
		}
		return savePeerReads(ctx, tx, p, reads, s.Now())
	})
}
