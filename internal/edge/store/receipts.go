package edgestore

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
)

// ProvisionReceipt identifies one signed order installed with a new claim.
type ProvisionReceipt struct {
	InstallationID string              `json:"installation_id"`
	ServerID       string              `json:"server_id"`
	Owner          edgeproto.Principal `json:"owner"`
	StatementID    string              `json:"statement_id"`
	Digest         string              `json:"provisioning_sha256"`
	IssuedAt       time.Time           `json:"issued_at"`
	NotAfter       time.Time           `json:"not_after"`
}

var (
	installationID = regexp.MustCompile("^[0-9a-f]{32}$")
	orderDigest    = regexp.MustCompile("^[0-9a-f]{64}$")
	githubSubject  = regexp.MustCompile("^[1-9][0-9]*$")
	errReceipt     = errors.New("edgestore: order receipt unavailable")
)

func validOrderOwner(p edgeproto.Principal) bool {
	return p.Validate() == nil && p.Provider == edgeproto.ProviderGitHub && githubSubject.MatchString(p.Subject)
}

func (r ProvisionReceipt) current(now time.Time) bool {
	return installationID.MatchString(r.InstallationID) && edgeproto.ValidServerID(r.ServerID) &&
		edgeproto.ValidServerID(r.StatementID) && validOrderOwner(r.Owner) && orderDigest.MatchString(r.Digest) &&
		r.IssuedAt.Nanosecond() == 0 && r.NotAfter.Nanosecond() == 0 && !now.Before(r.IssuedAt) &&
		now.Before(r.NotAfter) && r.NotAfter.Sub(r.IssuedAt) <= provision.OwnerStatementTTL
}

func checkReceiptSchema(tx *sql.Tx) error {
	schema, err := readSchema(tx)
	if err != nil {
		return err
	}
	if schema.Version != SchemaVersion() || schema.CompatFloor != CompatFloor() {
		return errReceipt
	}
	return nil
}

func readOrder(ctx context.Context, path string, read func(*sql.Tx) error) (err error) {
	db, err := openRO(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkReceiptSchema(tx); err != nil {
		return err
	}
	if err = read(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func eligibleOrder(ctx context.Context, tx *sql.Tx, installation, id string, owner edgeproto.Principal) (int64, error) {
	if !installationID.MatchString(installation) || !edgeproto.ValidServerID(id) || !validOrderOwner(owner) {
		return 0, errReceipt
	}
	account, err := ownerAccount(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	var used bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE id = ?)
 OR EXISTS (SELECT 1 FROM blocked_servers WHERE id = ?)
 OR EXISTS (SELECT 1 FROM provision_receipts WHERE server_id = ? OR installation_id = ?)`, id, id, id, installation).Scan(&used)
	if err != nil {
		return 0, err
	}
	if used {
		return 0, errReceipt
	}
	return account, nil
}

// CheckProvision checks eligibility in one snapshot. It reserves nothing.
func CheckProvision(ctx context.Context, path, installation, id string, owner edgeproto.Principal) error {
	return readOrder(ctx, path, func(tx *sql.Tx) error {
		_, err := eligibleOrder(ctx, tx, installation, id, owner)
		return err
	})
}

// InstallProvision records the verified order and a new claim together.
// A retry, even with identical input, must use ReadProvision instead.
func (s *Store) InstallProvision(ctx context.Context, r ProvisionReceipt) error {
	tx, end, err := s.begin(ctx, wInstallProvision)
	if err != nil {
		return err
	}
	defer end()
	if err = checkReceiptSchema(tx); err != nil {
		return err
	}
	account, err := eligibleOrder(ctx, tx, r.InstallationID, r.ServerID, r.Owner)
	if err != nil {
		return err
	}
	now := time.Now()
	if !r.current(now) {
		return errReceipt
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO servers (id,name,kind,access_policy,owner_type,owner_account_id,claimed_at)
 VALUES (?, '', ?, ?, ?, ?, ?)`, r.ServerID, edgeproto.ServerHosted, edgeproto.PolicyApprovedDevices, r.Owner.Type, account, unix(now)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO provision_receipts
 (server_id, installation_id, statement_id, provisioning_sha256, issued_at, not_after, account_id)
 VALUES (?, ?, ?, ?, ?, ?, ?)`, r.ServerID, r.InstallationID, r.StatementID, r.Digest, r.IssuedAt.Unix(), r.NotAfter.Unix(), account); err != nil {
		return err
	}
	return tx.Commit()
}

// ReadProvision returns a receipt only while the original claim remains
// eligible. It never adds evidence to a server that has none.
func ReadProvision(ctx context.Context, path, installation, id string) (ProvisionReceipt, error) {
	r := ProvisionReceipt{InstallationID: installation, ServerID: id}
	err := readOrder(ctx, path, func(tx *sql.Tx) error {
		var issued, expires int64
		err := tx.QueryRowContext(ctx, `SELECT s.owner_type, a.provider, a.subject, r.statement_id, r.provisioning_sha256, r.issued_at, r.not_after
 FROM provision_receipts r JOIN servers s ON s.id = r.server_id AND s.owner_account_id = r.account_id
 JOIN accounts a ON a.id = r.account_id
 WHERE r.installation_id = ? AND r.server_id = ? AND s.kind = ? AND s.owner_type = ?
 AND NOT EXISTS (SELECT 1 FROM blocked_servers WHERE id = s.id)
 AND NOT EXISTS (SELECT 1 FROM blocked_accounts WHERE provider = a.provider AND subject = a.subject)`,
			installation, id, edgeproto.ServerHosted, edgeproto.PrincipalAccount).Scan(&r.Owner.Type, &r.Owner.Provider, &r.Owner.Subject, &r.StatementID, &r.Digest, &issued, &expires)
		r.IssuedAt = time.Unix(issued, 0).UTC()
		r.NotAfter = time.Unix(expires, 0).UTC()
		return err
	})
	if err != nil {
		return ProvisionReceipt{}, err
	}
	if !r.current(time.Now()) {
		return ProvisionReceipt{}, errReceipt
	}
	return r, nil
}
