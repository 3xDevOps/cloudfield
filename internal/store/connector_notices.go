package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	connectorWarning = 7 * 24 * time.Hour
	keepSignOuts     = 30 * 24 * time.Hour
	// Revoking a device cuts off its grants but leaves their rows in place.
	connectorDeviceActive = `(device_id IS NULL OR EXISTS (
		SELECT 1 FROM member_devices d WHERE d.id = connectors.device_id AND d.status <> 'revoked'))`
)

type ConnectorSignOut struct {
	ID, ClientName, RedirectHost, Reason string
	At                                   time.Time
}

func expireConnectors(ctx context.Context, tx *sql.Tx, now int64) error {
	cutoff := now - int64(keepSignOuts)
	if _, err := tx.ExecContext(ctx, `DELETE FROM connector_signouts WHERE signed_out_at <= ?`, cutoff); err != nil {
		return fmt.Errorf("store: forget old connector sign-outs: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO connector_signouts (id, member_id, client_name, redirect_host, signed_out_at, reason)
		SELECT id, member_id, client_name, redirect_host, refresh_expires_at, 'expired' FROM connectors
		WHERE refresh_expires_at > ? AND refresh_expires_at <= ? AND `+connectorDeviceActive, cutoff, now); err != nil {
		return fmt.Errorf("store: record expired connectors: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM connectors WHERE refresh_expires_at <= ?`, now); err != nil {
		return fmt.Errorf("store: delete lapsed connectors: %w", err)
	}
	return nil
}

// RevokeConnectorByAdmin records the involuntary sign-out for the grant's
// owner. Removing one's own connector uses DeleteConnector.
func (d *DB) RevokeConnectorByAdmin(ctx context.Context, owner domain.MemberID, id string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin revoke connector: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	at := time.Now().UnixNano()
	if _, err = tx.ExecContext(ctx, `INSERT INTO connector_signouts (id, member_id, client_name, redirect_host, signed_out_at, reason)
		SELECT id, member_id, client_name, redirect_host, ?1, '' FROM connectors
		WHERE id = ?2 AND member_id = ?3 AND refresh_expires_at > ?1 AND `+connectorDeviceActive, at, id, owner); err != nil {
		return fmt.Errorf("store: record connector sign-out: %w", err)
	}
	if err = notFoundOnZeroRows(tx.ExecContext(ctx, `DELETE FROM connectors WHERE id = ? AND member_id = ?`, id, owner)); err != nil {
		return fmt.Errorf("store: revoke connector: %w", err)
	}
	return tx.Commit()
}

// ListConnectorSignOuts includes deadlines reached since the last sweep.
func (d *DB) ListConnectorSignOuts(ctx context.Context, member domain.MemberID, now time.Time) ([]*ConnectorSignOut, error) {
	at, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: list connector sign-outs: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id, client_name, redirect_host, signed_out_at, reason FROM connector_signouts
		WHERE member_id = ?1 AND signed_out_at > ?2
		UNION ALL SELECT id, client_name, redirect_host, refresh_expires_at, 'expired' FROM connectors
		WHERE member_id = ?1 AND refresh_expires_at > ?2 AND refresh_expires_at <= ?3 AND `+connectorDeviceActive+
		` ORDER BY signed_out_at DESC, id`, member, at-int64(keepSignOuts), at)
	if err != nil {
		return nil, fmt.Errorf("store: list connector sign-outs: %w", err)
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*ConnectorSignOut, error) {
		var out ConnectorSignOut
		var signedOut int64
		err := row.Scan(&out.ID, &out.ClientName, &out.RedirectHost, &signedOut, &out.Reason)
		out.At = decodeTime(signedOut)
		return &out, err
	})
}

func (d *DB) DismissConnectorSignOut(ctx context.Context, member domain.MemberID, id string, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: dismiss connector sign-out: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin dismiss connector sign-out: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = expireConnectors(ctx, tx, at); err != nil {
		return err
	}
	if err = notFoundOnZeroRows(tx.ExecContext(ctx, `DELETE FROM connector_signouts WHERE member_id = ? AND id = ?`, member, id)); err != nil {
		return fmt.Errorf("store: dismiss connector sign-out: %w", err)
	}
	return tx.Commit()
}

// ConnectorNotice is due once on each channel for this deadline. SignedOut
// distinguishes a loss from a warning about the same deadline.
type ConnectorNotice struct {
	ID                            string
	Member                        domain.MemberID
	At                            time.Time
	SignedOut, PushDone, SinkDone bool
}

func (d *DB) PendingConnectorNotices(ctx context.Context, now time.Time) ([]*ConnectorNotice, error) {
	at, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: pending connector notices: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin expire connectors: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = expireConnectors(ctx, tx, at); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit expire connectors: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id, member_id, refresh_expires_at, 0, notice_push, notice_sink FROM connectors
		WHERE refresh_expires_at > ? AND refresh_expires_at <= ? AND (notice_push = 0 OR notice_sink = 0) AND `+connectorDeviceActive+
		` UNION ALL SELECT id, member_id, signed_out_at, 1, notice_push, notice_sink FROM connector_signouts
		WHERE notice_push = 0 OR notice_sink = 0`, at, at+int64(connectorWarning))
	if err != nil {
		return nil, fmt.Errorf("store: pending connector notices: %w", err)
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*ConnectorNotice, error) {
		var n ConnectorNotice
		var deadline int64
		err := row.Scan(&n.ID, &n.Member, &deadline, &n.SignedOut, &n.PushDone, &n.SinkDone)
		n.At = decodeTime(deadline)
		return &n, err
	})
}

// SetConnectorNoticeDone claims one delivery before sending it, or releases
// it for retry. A renewal, revocation or change of owner cancels the claim.
func (d *DB) SetConnectorNoticeDone(ctx context.Context, n *ConnectorNotice, push, done bool, now time.Time) (bool, error) {
	column := "notice_sink"
	if push {
		column = "notice_push"
	}
	table, current := "connectors", "refresh_expires_at = ?4 AND refresh_expires_at > ?5 AND "+connectorDeviceActive
	if n.SignedOut {
		table, current = "connector_signouts", "signed_out_at = ?4 AND signed_out_at > ?5"
		now = now.Add(-keepSignOuts)
	}
	result, err := d.db.ExecContext(ctx, `UPDATE `+table+` SET `+column+` = ?1 WHERE `+column+` <> ?1
		AND id = ?2 AND member_id = ?3 AND `+current, done, n.ID, n.Member, n.At.UnixNano(), now.UnixNano())
	if err != nil {
		return false, fmt.Errorf("store: mark connector notice: %w", err)
	}
	changed, err := result.RowsAffected()
	return changed != 0, err
}
