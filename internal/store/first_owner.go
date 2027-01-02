package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type FirstOwnerClaim struct {
	ServerID, Team, StatementID, ProvisioningSHA256 string
	IssuedAt, NotAfter                              time.Time
}

type AcceptedOwner struct {
	ServerID, Team, StatementID, ProvisioningSHA256 string
	Provider, Subject                               string
	ClaimedAt                                       time.Time
}

func (o AcceptedOwner) verifySoleMember(ctx context.Context, tx *sql.Tx) error {
	at, err := firstOwnerAcceptance(ctx, tx, o.ServerID, o.Team, o.StatementID, o.ProvisioningSHA256, o.Provider, o.Subject)
	if err != nil {
		return err
	}
	var sole bool
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM members) = 1
		AND (SELECT count(*) FROM member_identities) = 1`).Scan(&sole); err != nil {
		return err
	}
	if !sole || o.Provider != "github" || !at.Equal(o.ClaimedAt) {
		return ErrMembershipUncertain
	}
	return nil
}

type FirstOwnerStore interface {
	ClaimFirstOwner(context.Context, *domain.Member, *domain.Identity, FirstOwnerClaim) error
	FirstOwnerAcceptance(ctx context.Context, serverID, team, statementID, digest, provider, subject string) (time.Time, error)
}

func (d *DB) ClaimFirstOwner(ctx context.Context, m *domain.Member, identity *domain.Identity, claim FirstOwnerClaim) error {
	return d.claimMember(ctx, m, identity, &claim)
}

func (c FirstOwnerClaim) record(ctx context.Context, tx *sql.Tx, i *domain.Identity) error {
	var revision string
	if err := tx.QueryRowContext(ctx,
		`SELECT revision FROM member_identities WHERE member_id = ? AND provider = ? AND subject = ?`,
		i.Member, i.Provider, i.Subject).Scan(&revision); err != nil {
		return fmt.Errorf("store: read first owner revision: %w", err)
	}
	if !validRevision(revision) {
		return ErrMembershipUncertain
	}
	// Sample after the identity write. Time waiting for the writer lock
	// cannot extend the signed interval.
	now := time.Now().UTC()
	if now.Before(c.IssuedAt) || !now.Before(c.NotAfter) {
		return errors.New("store: first owner claim outside the statement interval")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO first_owner_claim
		(id, server_id, team, statement_id, provisioning_sha256, member_id, provider, subject, revision, claimed_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ServerID, c.Team, c.StatementID, c.ProvisioningSHA256, i.Member, i.Provider, i.Subject, revision, now.Unix())
	if err != nil {
		return fmt.Errorf("store: record first owner claim: %w", err)
	}
	return nil
}

// FirstOwnerAcceptance reads the original claim and the still-eligible
// binding in one database snapshot. The revision never leaves the store.
func (d *DB) FirstOwnerAcceptance(ctx context.Context, serverID, team, statementID, digest, provider, subject string) (time.Time, error) {
	return firstOwnerAcceptance(ctx, d.db, serverID, team, statementID, digest, provider, subject)
}

func firstOwnerAcceptance(ctx context.Context, q queryRower, serverID, team, statementID, digest, provider, subject string) (time.Time, error) {
	var sec int64
	var revision string
	err := q.QueryRowContext(ctx, `SELECT c.claimed_at, c.revision FROM first_owner_claim c
		JOIN member_identities i ON i.provider = c.provider AND i.subject = c.subject
			AND i.member_id = c.member_id AND i.revision = c.revision
		JOIN members m ON m.id = i.member_id
		WHERE c.id = 1 AND c.server_id = ? AND c.team = ? AND c.statement_id = ? AND c.provisioning_sha256 = ?
			AND c.provider = ? AND c.subject = ? AND m.role = ? AND m.pending = 0 AND m.merged_into = ''`,
		serverID, team, statementID, digest, provider, subject, domain.RoleSuperAdmin).Scan(&sec, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("store: read first owner claim: %w", err)
	}
	if !validRevision(revision) {
		return time.Time{}, ErrMembershipUncertain
	}
	return time.Unix(sec, 0).UTC(), nil
}
