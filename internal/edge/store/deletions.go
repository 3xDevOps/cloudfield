package edgestore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// Bound the read, not the debt. Only an acknowledgment or retirement of
// the server can remove a pending notice.
const deletionBatch = 64

// oweDeletion records one notice per server and identity.
func oweDeletion(ctx context.Context, tx *sql.Tx, serverID, provider, subject string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO pending_account_deletions (server_id, provider, subject, created_at)
		VALUES (?, ?, ?, ?) ON CONFLICT (server_id, provider, subject) DO UPDATE SET created_at = excluded.created_at`,
		serverID, provider, subject, unix(now))
	return err
}

// PendingDeletions returns a batch of deletions owed to serverID, oldest
// first. A deletion a build from the v0.5.2-alpha.3 tag owed for a Google
// account is left out: no server accepts it, and sending it would hold up the
// rest.
func (s *Store) PendingDeletions(ctx context.Context, serverID string) ([]edgeproto.AccountDeleted, error) {
	rows, err := s.rdb.QueryContext(ctx, `SELECT provider, subject FROM pending_account_deletions
		WHERE server_id = ? AND provider = ? ORDER BY created_at, rowid LIMIT ?`, serverID, edgeproto.ProviderGitHub, deletionBatch)
	if err != nil {
		return nil, fmt.Errorf("edgestore: read deletions owed to %s: %w", serverID, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []edgeproto.AccountDeleted
	for rows.Next() {
		var d edgeproto.AccountDeleted
		if err := rows.Scan(&d.Provider, &d.Subject); err != nil {
			return nil, fmt.Errorf("edgestore: read deletions owed to %s: %w", serverID, err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("edgestore: read deletions owed to %s: %w", serverID, err)
	}
	return out, nil
}

// retireServer forgets the notices and admission history of a removed
// server. A later claim of the same key starts with neither.
func retireServer(ctx context.Context, tx *sql.Tx, serverID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM pending_account_deletions WHERE server_id = ?`, serverID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM account_reach WHERE server_id = ?`, serverID)
	return err
}

// DeletionApplied forgets a deletion owed to serverID once the server
// applied it.
func (s *Store) DeletionApplied(ctx context.Context, serverID string, d edgeproto.AccountDeleted) error {
	if _, err := s.exec(ctx, wDeletionApplied, `DELETE FROM pending_account_deletions
		WHERE server_id = ? AND provider = ? AND subject = ?`, serverID, d.Provider, d.Subject); err != nil {
		return fmt.Errorf("edgestore: forget deletion applied by %s: %w", serverID, err)
	}
	return nil
}

// RecordReach records that the relay admitted account a to serverID, which
// may then hold a's identity: DeleteAccount owes that server the
// deletion. Do not let a returning account relink before the previous
// deletion is durably acknowledged: a replay would unlink it again.
func (s *Store) RecordReach(ctx context.Context, serverID string, a edgeproto.Account) error {
	tx, end, err := s.begin(ctx, wRecordReach)
	if err != nil {
		return fmt.Errorf("edgestore: record admission: %w", err)
	}
	defer end()
	var pending bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pending_account_deletions
		WHERE server_id = ? AND provider = ? AND subject = ?)`, serverID, a.Provider, a.Subject).Scan(&pending); err != nil {
		return fmt.Errorf("edgestore: check pending deletion: %w", err)
	}
	if pending {
		return edgeproto.RefusalBusy
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO account_reach (provider, subject, server_id) VALUES (?, ?, ?)
		ON CONFLICT DO NOTHING`, a.Provider, a.Subject, serverID); err != nil {
		return fmt.Errorf("edgestore: record admission: %w", err)
	}
	return tx.Commit()
}
