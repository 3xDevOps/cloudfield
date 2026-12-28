package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ErrKeyHeld refuses a host's public key, removed hosts included, as a
// member's or a device's, and a member's or a device's as a host's. It is
// not an ErrConflict: callers read that as a row a concurrent call of
// theirs created, and read it back.
var ErrKeyHeld = errors.New("store: this key already signs in a member, a device or a host")

// Why a host's name was refused.
var (
	ErrHostNameReserved = errors.New("that name is reserved for a machine selector")
	ErrHostNameTaken    = errors.New("another machine has that name")
	ErrHostName         = errors.New("a machine's name is 1 to 64 characters, on one line")
)

const maxHostName = 64

func validHostName(name string) error {
	if domain.ReservedMachineName(name) {
		return ErrHostNameReserved
	}
	if name != strings.TrimSpace(name) || name == "" || utf8.RuneCountInString(name) > maxHostName || strings.ContainsFunc(name, unicode.IsControl) {
		return ErrHostName
	}
	return nil
}

// hostNameFree refuses a name another host that is not removed has. It is
// no index: a database from before may hold two hosts of one name.
func hostNameFree(ctx context.Context, tx *sql.Tx, id domain.HostID, name string) error {
	var taken bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM hosts WHERE name = ? COLLATE NOCASE AND id != ? AND removed_at IS NULL)`, name, id).Scan(&taken); err != nil {
		return fmt.Errorf("store: look for the machine's name: %w", err)
	}
	if taken {
		return ErrHostNameTaken
	}
	return nil
}

// Why JoinHost refused a join code.
var (
	ErrNoJoinCode        = errors.New("store: no host join code is waiting")
	ErrJoinCodeExpired   = errors.New("store: the host join code expired")
	ErrJoinCodeExhausted = errors.New("store: the host join code has no attempts left")
	ErrJoinCodeWrong     = errors.New("store: wrong host join code")
)

// HostStore holds the hosts, the machines that run session VMs for this
// server, the one code a new host joins with, and who lets each host serve
// what. A removed host keeps its row, so its key is never accepted again,
// and is left out of every list.
type HostStore interface {
	// SetHostJoinCode makes hash the hash of the one join code, good until
	// expiresAt and for attempts tries, replacing any earlier code.
	SetHostJoinCode(ctx context.Context, hash string, expiresAt time.Time, attempts int, by domain.MemberID) error
	// JoinHost spends one attempt of the join code and, when hash is its
	// hash, creates h from its Name, PublicKey and JoinedAddr in mode
	// joined and deletes the code, in one transaction. The name may be
	// empty: the first SetHostHello gives it. A refused code is one of
	// the ErrJoinCode errors or ErrNoJoinCode; the wrong try that spends
	// the last attempt is ErrJoinCodeExhausted. A key that is a member's,
	// a device's or another host's is ErrKeyHeld, and leaves the code as
	// it was, as a refused name does.
	JoinHost(ctx context.Context, hash string, h *domain.Host, now time.Time) error
	// GetHost and GetHostByPublicKey return removed hosts too.
	GetHost(ctx context.Context, id domain.HostID) (*domain.Host, error)
	GetHostByPublicKey(ctx context.Context, publicKey string) (*domain.Host, error)
	// ListHosts returns the hosts not removed, oldest first.
	ListHosts(ctx context.Context) ([]*domain.Host, error)
	// UpdateHost applies change on behalf of by and returns the host. The
	// first change of mode records by as the one who enabled it. A mode
	// never goes back to joined. ErrConflict unless by is an approved
	// super admin; an empty by is the machine administrator.
	UpdateHost(ctx context.Context, id domain.HostID, change domain.HostChange, by domain.MemberID, now time.Time) (*domain.Host, error)
	// RemoveIdleHost removes a host only if no placement is in progress
	// or active. Authority is decided as for UpdateHost.
	RemoveIdleHost(ctx context.Context, id domain.HostID, by domain.MemberID, now time.Time) error
	// SetHostHello records what a host said when it connected from addr,
	// and names a host that has no name yet after hostname, with the end of
	// its ID added where another host has that name.
	SetHostHello(ctx context.Context, id domain.HostID, hostname, release string, protocol int, addr string) error
	// TouchHost records that the host was last heard from at at.
	TouchHost(ctx context.Context, id domain.HostID, at time.Time) error
	// SetHostWorkspace keeps sessions of ws off the host, or no longer
	// does, on behalf of by, whose authority is decided as for UpdateHost.
	// Setting what is already so is a no-op.
	SetHostWorkspace(ctx context.Context, id domain.HostID, ws domain.WorkspaceID, allowed bool, by domain.MemberID, now time.Time) error
	// HostWorkspaces returns the workspaces not kept off each host that is
	// not removed.
	HostWorkspaces(ctx context.Context) (map[domain.HostID][]domain.WorkspaceID, error)
	// SetHostMember keeps member's sessions off the host, or no longer
	// does. Setting what is already so is a no-op.
	SetHostMember(ctx context.Context, id domain.HostID, member domain.MemberID, allowed bool, now time.Time) error
	// MemberHosts returns the hosts not removed that member did not refuse.
	MemberHosts(ctx context.Context, member domain.MemberID) ([]domain.HostID, error)
}

// keyHolders are the tables whose column holds a public key that signs a
// principal in, all in the form normalizePublicKey returns. A host's key,
// removed hosts included, is no member's and no device's.
var keyHolders = [][2]string{{"members", "public_key"}, {"member_devices", "credential"}, {"hosts", "public_key"}}

// keyFree is the SQL condition that the key bound to param, about to be
// written to own, keeps hosts apart from members and devices: a host's key
// is in neither of the other tables, and a member's or a device's is no
// host's. A member's key may be a device's, as before there were hosts, so
// with no host row a member or device write is never refused. Each table's
// own index keeps a key unique within it; this is checked in the statement
// or transaction that writes the key.
func keyFree(own, param string) string {
	var conds []string
	for _, h := range keyHolders {
		if h[0] != own && (own == "hosts" || h[0] == "hosts") {
			conds = append(conds, fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s WHERE %s = %s)", h[0], h[1], param))
		}
	}
	return "(" + strings.Join(conds, " AND ") + ")"
}

// refuseKeyHeld returns ErrKeyHeld when keyFree does not hold for key.
func refuseKeyHeld(ctx context.Context, tx *sql.Tx, own, key string) error {
	var free bool
	if err := tx.QueryRowContext(ctx, `SELECT `+keyFree(own, "?1"), key).Scan(&free); err != nil {
		return fmt.Errorf("store: look for the key elsewhere: %w", err)
	}
	if !free {
		return ErrKeyHeld
	}
	return nil
}

func (d *DB) SetHostJoinCode(ctx context.Context, hash string, expiresAt time.Time, attempts int, by domain.MemberID) error {
	if hash == "" || attempts < 1 {
		return errors.New("store: set host join code: a hash and at least one attempt are required")
	}
	expires, err := encodeTime(expiresAt)
	if err != nil {
		return fmt.Errorf("store: set host join code: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin set host join code: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireSuperAdmin(ctx, tx, by); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO host_join_codes (id, hash, expires_at, attempts_left) VALUES (1, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET hash = excluded.hash, expires_at = excluded.expires_at,
		   attempts_left = excluded.attempts_left`, hash, expires, attempts); err != nil {
		return fmt.Errorf("store: set host join code: %w", err)
	}
	return tx.Commit()
}

func (d *DB) JoinHost(ctx context.Context, hash string, h *domain.Host, now time.Time) error {
	key, err := normalizePublicKey(h.PublicKey)
	if err != nil {
		return fmt.Errorf("store: join host: %w", err)
	}
	id, err := newID("host")
	if err != nil {
		return err
	}
	nowNS, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: join host: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin join host: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var (
		stored   string
		expires  int64
		attempts int
	)
	err = tx.QueryRowContext(ctx, `SELECT hash, expires_at, attempts_left FROM host_join_codes WHERE id = 1`).
		Scan(&stored, &expires, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoJoinCode
	}
	if err != nil {
		return fmt.Errorf("store: join host: read the join code: %w", err)
	}
	// A refused try is committed: it deletes an expired code or counts
	// against the attempts.
	refuse := func(reason error, query string) error {
		if _, eerr := tx.ExecContext(ctx, query); eerr != nil {
			return fmt.Errorf("store: join host: %w", eerr)
		}
		if cerr := tx.Commit(); cerr != nil {
			return fmt.Errorf("store: commit join host: %w", cerr)
		}
		return reason
	}
	switch {
	case expires <= nowNS:
		return refuse(ErrJoinCodeExpired, `DELETE FROM host_join_codes`)
	case attempts <= 0:
		return ErrJoinCodeExhausted
	case subtle.ConstantTimeCompare([]byte(stored), []byte(hash)) != 1:
		// The last wrong try also forgets the hash.
		reason := ErrJoinCodeWrong
		if attempts == 1 {
			reason = ErrJoinCodeExhausted
		}
		return refuse(reason, `UPDATE host_join_codes SET attempts_left = attempts_left - 1,
			hash = CASE WHEN attempts_left <= 1 THEN '' ELSE hash END`)
	}
	if err = refuseKeyHeld(ctx, tx, "hosts", key); err != nil {
		return fmt.Errorf("store: join host: %w", err)
	}
	if h.Name != "" {
		if err = validHostName(h.Name); err == nil {
			err = hostNameFree(ctx, tx, "", h.Name)
		}
		if err != nil {
			return fmt.Errorf("store: join host: %w", err)
		}
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO hosts (id, name, public_key, joined_at, joined_addr) VALUES (?, ?, ?, ?, ?)`,
		id, h.Name, key, nowNS, h.JoinedAddr); err != nil {
		if errors.Is(mapConstraint(err, ErrNotFound), ErrConflict) {
			err = ErrKeyHeld
		}
		return fmt.Errorf("store: join host: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM host_join_codes`); err != nil {
		return fmt.Errorf("store: join host: delete the join code: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit join host: %w", err)
	}
	*h = domain.Host{ID: domain.HostID(id), Name: h.Name, PublicKey: key, Mode: domain.HostJoined,
		JoinedAt: decodeTime(nowNS), JoinedAddr: h.JoinedAddr}
	return nil
}

const hostCols = `id, name, public_key, mode, session_cap, joined_at, joined_addr, enabled_by, enabled_at,
	release, protocol, last_seen_at, last_addr, removed_at, lost_at`

func scanHost(row interface{ Scan(...any) error }) (*domain.Host, error) {
	var (
		h                                  domain.Host
		joined                             int64
		enabled, lastSeen, removed, lostAt *int64
	)
	if err := row.Scan(&h.ID, &h.Name, &h.PublicKey, &h.Mode, &h.SessionCap, &joined, &h.JoinedAddr, &h.EnabledBy,
		&enabled, &h.Release, &h.Protocol, &lastSeen, &h.LastAddr, &removed, &lostAt); err != nil {
		return nil, err
	}
	h.JoinedAt = decodeTime(joined)
	h.EnabledAt, h.LastSeenAt = decodeTimePtr(enabled), decodeTimePtr(lastSeen)
	h.RemovedAt, h.LostAt = decodeTimePtr(removed), decodeTimePtr(lostAt)
	return &h, nil
}

func getHost(ctx context.Context, q queryRower, op, where string, arg any) (*domain.Host, error) {
	h, err := scanHost(q.QueryRowContext(ctx, `SELECT `+hostCols+` FROM hosts WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	return h, nil
}

func (d *DB) GetHost(ctx context.Context, id domain.HostID) (*domain.Host, error) {
	return getHost(ctx, d.db, "get host", `id = ?`, id)
}

func (d *DB) GetHostByPublicKey(ctx context.Context, publicKey string) (*domain.Host, error) {
	key, err := normalizePublicKey(publicKey)
	if err != nil {
		return nil, fmt.Errorf("store: get host by public key: %w", err)
	}
	return getHost(ctx, d.db, "get host by public key", `public_key = ?`, key)
}

func (d *DB) ListHosts(ctx context.Context) ([]*domain.Host, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+hostCols+` FROM hosts WHERE removed_at IS NULL ORDER BY joined_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list hosts: %w", err)
	}
	return collect(rows, scanHost)
}

func (d *DB) UpdateHost(ctx context.Context, id domain.HostID, change domain.HostChange, by domain.MemberID, now time.Time) (*domain.Host, error) {
	switch {
	case change.Mode != nil && (!change.Mode.Valid() || *change.Mode == domain.HostJoined):
		return nil, fmt.Errorf("store: update host: a host is set to named, on or off, not %q", *change.Mode)
	case change.SessionCap != nil && *change.SessionCap < 0:
		return nil, fmt.Errorf("store: update host: session cap %d is below zero", *change.SessionCap)
	}
	nowNS, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: update host: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin update host: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireSuperAdmin(ctx, tx, by); err != nil {
		return nil, err
	}
	h, err := getHost(ctx, tx, "update host", `removed_at IS NULL AND id = ?`, id)
	if err != nil {
		return nil, err
	}
	if change.Name != nil {
		if err = validHostName(*change.Name); err == nil {
			err = hostNameFree(ctx, tx, id, *change.Name)
		}
		if err != nil {
			return nil, fmt.Errorf("store: update host: %w", err)
		}
		h.Name = *change.Name
	}
	if change.SessionCap != nil {
		h.SessionCap = *change.SessionCap
	}
	if change.Mode != nil {
		if h.Mode == domain.HostJoined {
			at := decodeTime(nowNS)
			h.EnabledBy, h.EnabledAt = by, &at
		}
		h.Mode = *change.Mode
	}
	enabled, err := encodeTimePtr(h.EnabledAt)
	if err != nil {
		return nil, fmt.Errorf("store: update host: %w", err)
	}
	if _, err = tx.ExecContext(ctx,
		`UPDATE hosts SET name = ?, mode = ?, session_cap = ?, enabled_by = ?, enabled_at = ? WHERE id = ?`,
		h.Name, h.Mode, h.SessionCap, h.EnabledBy, enabled, id); err != nil {
		return nil, fmt.Errorf("store: update host: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit update host: %w", err)
	}
	return h, nil
}

func (d *DB) RemoveHost(ctx context.Context, id domain.HostID, by domain.MemberID, now time.Time) error {
	return d.removeHost(ctx, id, by, now, false)
}

// HostBusyError counts sessions whose placement has begun and has not ended.
type HostBusyError struct{ Sessions int }

func (e *HostBusyError) Error() string {
	return fmt.Sprintf("store: host still has %d sessions", e.Sessions)
}
func (e *HostBusyError) Unwrap() error { return ErrConflict }

// RemoveIdleHost is for callers that cannot save or move a session.
// The count and the removal share the write lock with ReserveWorkerGeneration.
func (d *DB) RemoveIdleHost(ctx context.Context, id domain.HostID, by domain.MemberID, now time.Time) error {
	return d.removeHost(ctx, id, by, now, true)
}

func (d *DB) removeHost(ctx context.Context, id domain.HostID, by domain.MemberID, now time.Time, idleOnly bool) error {
	nowNS, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: remove host: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin remove host: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireSuperAdmin(ctx, tx, by); err != nil {
		return err
	}
	if idleOnly {
		var n int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_machines m JOIN worker_placements p ON p.run_id = m.run_id
			 WHERE m.machine = ? AND p.state != 'unplaced'`, id).Scan(&n); err != nil {
			return fmt.Errorf("store: count sessions before removing host: %w", err)
		}
		if n > 0 {
			return &HostBusyError{Sessions: n}
		}
	}
	err = notFoundOnZeroRows(tx.ExecContext(ctx,
		`UPDATE hosts SET removed_at = ? WHERE id = ? AND removed_at IS NULL`, nowNS, id))
	if errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("store: remove host: %w", err)
	}
	for _, table := range []string{"host_workspaces", "host_members"} {
		if _, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE host_id = ?`, id); err != nil {
			return fmt.Errorf("store: remove host: empty %s: %w", table, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit remove host: %w", err)
	}
	return nil
}

func (d *DB) SetHostHello(ctx context.Context, id domain.HostID, hostname, release string, protocol int, addr string) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE hosts SET name = CASE WHEN name != '' THEN name
			WHEN EXISTS (SELECT 1 FROM hosts o WHERE o.name = substr(?1, 1, 64) COLLATE NOCASE AND o.id != ?5 AND o.removed_at IS NULL)
				THEN substr(?1, 1, 59) || '-' || substr(?5, -4)
			ELSE substr(?1, 1, 64) END, release = ?2, protocol = ?3, last_addr = ?4
		 WHERE id = ?5 AND removed_at IS NULL`,
		hostname, release, protocol, addr, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set host hello: %w", err)
	}
	return err
}

func (d *DB) TouchHost(ctx context.Context, id domain.HostID, at time.Time) error {
	seen, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: touch host: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx, `UPDATE hosts SET last_seen_at = ? WHERE id = ?`, seen, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: touch host: %w", err)
	}
	return err
}

// setHostAllowed writes whether one workspace or member is kept off a host
// that is not removed, after authorize passed in the same transaction.
func (d *DB) setHostAllowed(ctx context.Context, op string, id domain.HostID,
	authorize func(*sql.Tx) error, query string, args ...any) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin %s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = authorize(tx); err != nil {
		return err
	}
	if _, err = getHost(ctx, tx, op, `removed_at IS NULL AND id = ?`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("store: %s: %w", op, mapConstraint(err, ErrNotFound))
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit %s: %w", op, err)
	}
	return nil
}

func (d *DB) SetHostWorkspace(ctx context.Context, id domain.HostID, ws domain.WorkspaceID, allowed bool, by domain.MemberID, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: set host workspace: %w", err)
	}
	return d.setHostAllowed(ctx, "set host workspace", id,
		func(tx *sql.Tx) error { return requireSuperAdmin(ctx, tx, by) },
		`INSERT INTO host_workspaces (host_id, workspace_id, allowed_by, created_at, refused) VALUES (?1, ?2, ?3, ?4, ?5)
		 ON CONFLICT (host_id, workspace_id) DO UPDATE SET refused = excluded.refused, allowed_by = excluded.allowed_by`, id, ws, by, at, !allowed)
}

func (d *DB) SetHostMember(ctx context.Context, id domain.HostID, member domain.MemberID, allowed bool, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: set host member: %w", err)
	}
	return d.setHostAllowed(ctx, "set host member", id,
		func(*sql.Tx) error { return nil },
		`INSERT INTO host_members (host_id, member_id, created_at, refused) VALUES (?1, ?2, ?3, ?4)
		 ON CONFLICT (host_id, member_id) DO UPDATE SET refused = excluded.refused`, id, member, at, !allowed)
}

func (d *DB) HostWorkspaces(ctx context.Context) (map[domain.HostID][]domain.WorkspaceID, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT h.id, w.id FROM hosts h JOIN workspaces w WHERE h.removed_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM host_workspaces k WHERE k.host_id = h.id AND k.workspace_id = w.id AND k.refused = 1)
		 ORDER BY h.id, w.created_at, w.id`)
	if err != nil {
		return nil, fmt.Errorf("store: host workspaces: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	out := map[domain.HostID][]domain.WorkspaceID{}
	for rows.Next() {
		var (
			host domain.HostID
			ws   domain.WorkspaceID
		)
		if err := rows.Scan(&host, &ws); err != nil {
			return nil, fmt.Errorf("store: host workspaces: %w", err)
		}
		out[host] = append(out[host], ws)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: host workspaces: %w", err)
	}
	return out, nil
}

func (d *DB) MemberHosts(ctx context.Context, member domain.MemberID) ([]domain.HostID, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT h.id FROM hosts h WHERE h.removed_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM host_members m WHERE m.host_id = h.id AND m.member_id = ? AND m.refused = 1)
		 ORDER BY h.joined_at, h.id`, member)
	if err != nil {
		return nil, fmt.Errorf("store: member hosts: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.HostID
	for rows.Next() {
		var host domain.HostID
		if err := rows.Scan(&host); err != nil {
			return nil, fmt.Errorf("store: member hosts: %w", err)
		}
		out = append(out, host)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: member hosts: %w", err)
	}
	return out, nil
}
