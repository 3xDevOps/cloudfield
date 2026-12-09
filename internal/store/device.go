package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// approvalAlphabet has 32 letters, so a hash byte modulo its length is
// unbiased.
const approvalAlphabet = edgeproto.ApprovalAlphabet

// approvalCodeLength is 8 characters, 40 bits.
const approvalCodeLength = 8

const approvalContext = "aether-device-approval-v1\x00"

// ApprovalCode is the approval code of a device key, an authorized_keys
// line: 8 characters of a domain-separated SHA-256 of the line, shown as
// XXXX-XXXX. A registered device stores it, as the schema requires of a
// device no person approved; nothing looks a device up by it.
func ApprovalCode(credential string) string {
	sum := sha256.Sum256([]byte(approvalContext + credential))
	return approvalCodeOf(sum[:])
}

// RandomApprovalCode returns 40 random bits spelled as an approval code,
// for a one-use code a person carries from one screen to another.
func RandomApprovalCode() (string, error) {
	var b [approvalCodeLength]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("store: generate code: %w", err)
	}
	return approvalCodeOf(b[:]), nil
}

// approvalCodeOf spells the first approvalCodeLength bytes of b as
// XXXX-XXXX.
func approvalCodeOf(b []byte) string {
	var code [approvalCodeLength]byte
	for i := range code {
		code[i] = approvalAlphabet[int(b[i])%len(approvalAlphabet)]
	}
	return string(code[:4]) + "-" + string(code[4:])
}

// NormalizeApprovalCode returns code, as a person typed it, in its stored
// form, or "" when it cannot be one.
func NormalizeApprovalCode(code string) string {
	code = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if len(code) != approvalCodeLength {
		return ""
	}
	for i := 0; i < len(code); i++ {
		if !strings.ContainsRune(approvalAlphabet, rune(code[i])) {
			return ""
		}
	}
	return code[:4] + "-" + code[4:]
}

// IsApprovalCode reports whether s has the shape of an approval code: its
// alphabet in either case, dash optional. Device ids never do: older rows
// carry 26-character ids without the dev- prefix.
func IsApprovalCode(s string) bool {
	return NormalizeApprovalCode(s) != ""
}

const deviceCols = `id, member_id, provider, subject, email, login, name, credential, label, status,
	approval_code, created_at, last_seen_at, approved_by, signed_out_at, signed_in_at`

func scanDevice(row interface{ Scan(...any) error }) (*domain.Device, error) {
	var (
		dev       domain.Device
		createdAt int64
		lastSeen  *int64
		signedOut int64
		signedIn  int64
	)
	if err := row.Scan(&dev.ID, &dev.Member, &dev.Provider, &dev.Subject, &dev.Email, &dev.Login, &dev.Name,
		&dev.Credential, &dev.Label, &dev.Status, &dev.ApprovalCode, &createdAt, &lastSeen, &dev.ApprovedBy, &signedOut, &signedIn); err != nil {
		return nil, err
	}
	dev.CreatedAt = decodeTime(createdAt)
	dev.LastSeenAt = decodeTimePtr(lastSeen)
	if signedOut != 0 {
		dev.SignedOutAt = decodeTime(signedOut)
	}
	if signedIn != 0 {
		dev.SignedInAt = decodeTime(signedIn)
	}
	return &dev, nil
}

func (d *DB) RegisterDevice(ctx context.Context, dev *domain.Device) error {
	switch {
	case dev.Member == "" || dev.Provider == "" || dev.Subject == "" || dev.Credential == "":
		return errors.New("store: register device: member, identity and credential are required")
	case dev.Status != domain.DeviceApproved && !dev.Status.AwaitsApproval():
		return fmt.Errorf("store: register device: a new device cannot be %q", dev.Status)
	case dev.Status != domain.DeviceApproved && dev.ApprovedBy != "":
		return errors.New("store: register device: only an approved device has an approver")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin register device: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Nothing is inserted unless the identity is the member's.
	err = insertDevice(ctx, tx, dev,
		`EXISTS (SELECT 1 FROM member_identities WHERE provider = ? AND subject = ? AND member_id = ?)`,
		dev.Provider, dev.Subject, dev.Member)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: register device: %s %s is not an identity of member %s: %w",
			dev.Provider, dev.Subject, dev.Member, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit register device: %w", err)
	}
	return nil
}

// insertDevice inserts dev when the condition cond, with args, holds, and
// returns ErrNotFound when it does not.
func insertDevice(ctx context.Context, q *sql.Tx, dev *domain.Device, cond string, args ...any) error {
	key := dev.Credential
	if canonical, err := normalizePublicKey(key); err == nil {
		key = canonical
	}
	if err := refuseKeyHeld(ctx, q, "member_devices", key); err != nil {
		return fmt.Errorf("store: register device: %w", err)
	}
	id, ts, err := prepareCreate("dev", dev.CreatedAt)
	if err != nil {
		return err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return fmt.Errorf("store: register device: %w", err)
	}
	code := ""
	if dev.Status.AwaitsApproval() {
		code = ApprovalCode(dev.Credential)
	}
	err = notFoundOnZeroRows(q.ExecContext(ctx,
		`INSERT INTO member_devices (id, member_id, provider, subject, email, login, name, credential,
		                             label, status, approval_code, created_at, approved_by)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE `+cond,
		append([]any{id, dev.Member, dev.Provider, dev.Subject, dev.Email, dev.Login, dev.Name, dev.Credential,
			dev.Label, dev.Status, code, createdAt, dev.ApprovedBy}, args...)...,
	))
	switch {
	case errors.Is(err, ErrNotFound):
		return err
	case err != nil:
		return fmt.Errorf("store: register device: %w", mapConstraint(err, ErrNotFound))
	}
	dev.ID, dev.ApprovalCode, dev.CreatedAt, dev.LastSeenAt = domain.DeviceID(id), code, ts, nil
	return nil
}

func (d *DB) getDevice(ctx context.Context, op, where string, arg any) (*domain.Device, error) {
	dev, err := scanDevice(d.db.QueryRowContext(ctx,
		`SELECT `+deviceCols+` FROM member_devices WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	return dev, nil
}

func (d *DB) GetDevice(ctx context.Context, id domain.DeviceID) (*domain.Device, error) {
	return d.getDevice(ctx, "get device", `id = ?`, id)
}

func (d *DB) GetDeviceByCredential(ctx context.Context, credential string) (*domain.Device, error) {
	return d.getDevice(ctx, "get device by credential", `credential = ?`, credential)
}

func (d *DB) ListDevices(ctx context.Context, member domain.MemberID) ([]*domain.Device, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+deviceCols+` FROM member_devices
		 WHERE (? = '' OR member_id = ?) ORDER BY created_at, id`, member, member)
	if err != nil {
		return nil, fmt.Errorf("store: list devices: %w", err)
	}
	return collect(rows, scanDevice)
}

func (d *DB) RevokeDevice(ctx context.Context, id domain.DeviceID, from domain.DeviceStatus) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE member_devices SET status = 'revoked', approval_code = ''
		 WHERE id = ?1 AND status <> 'revoked' AND (?2 = '' OR status = ?2)`, id, from))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: revoke device: %w", err)
	}
	return err
}

func (d *DB) TouchDevice(ctx context.Context, id domain.DeviceID, at, issuedAt time.Time) error {
	seen, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: touch device: %w", err)
	}
	issued, err := encodeTime(issuedAt)
	if err != nil {
		return fmt.Errorf("store: touch device: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE member_devices SET last_seen_at = ?1, signed_in_at = MAX(signed_in_at, ?2)
		 WHERE id = ?3 AND NOT (signed_out_at > signed_in_at AND signed_out_at >= ?2)`, seen, issued, id))
	if errors.Is(err, ErrNotFound) {
		if _, gerr := d.GetDevice(ctx, id); gerr == nil {
			return fmt.Errorf("store: touch device: %s is signed out: %w", id, ErrConflict)
		}
		return err
	}
	if err != nil {
		return fmt.Errorf("store: touch device: %w", err)
	}
	return nil
}

func (d *DB) MarkDeviceSignedOut(ctx context.Context, credential, provider, subject string, at time.Time) (*domain.Device, error) {
	if at.IsZero() {
		return nil, errors.New("store: sign device out: no time")
	}
	n, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: sign device out: %w", err)
	}
	dev, err := scanDevice(d.db.QueryRowContext(ctx,
		`UPDATE member_devices SET signed_out_at = MAX(signed_out_at, ?) WHERE credential = ? AND provider = ? AND subject = ?
		 RETURNING `+deviceCols, n, credential, provider, subject))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: sign device out: %w", err)
	}
	return dev, nil
}
