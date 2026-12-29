package edgestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// Server is a claimed server: one that an account claimed at this edge.
// Owner is nil while it has none: its owner's account was deleted or it
// reported itself ownerless.
type Server struct {
	ID           string
	Name         string
	Kind         edgeproto.ServerKind
	AccessPolicy edgeproto.AccessPolicy
	Owner        *edgeproto.AccountInfo
}

// Server returns the claimed server id.
func (s *Store) Server(ctx context.Context, id string) (Server, error) {
	var srv Server
	var ownerID sql.NullInt64
	err := s.rdb.QueryRowContext(ctx, `SELECT id, name, kind, access_policy, owner_account_id
		FROM servers WHERE id = ?`, id).Scan(&srv.ID, &srv.Name, &srv.Kind, &srv.AccessPolicy, &ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return Server{}, ErrNotFound
	}
	if err != nil {
		return Server{}, fmt.Errorf("edgestore: get server: %w", err)
	}
	if ownerID.Valid {
		srv.Owner = new(edgeproto.AccountInfo)
		var rowID int64
		if err := s.rdb.QueryRowContext(ctx, `SELECT `+accountCols+` FROM accounts a WHERE a.id = ?`, ownerID.Int64).
			Scan(accountDest(&rowID, srv.Owner)...); err != nil {
			return Server{}, fmt.Errorf("edgestore: get server: owner: %w", err)
		}
	}
	return srv, nil
}

// OwnedBy reports whether owner owns server id. It reads the owner and
// the account in one statement: a deleted account's row id can be reused
// by the next sign-in.
func (s *Store) OwnedBy(ctx context.Context, id string, owner edgeproto.Principal) (bool, error) {
	var owned bool
	if err := s.rdb.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers s
		JOIN accounts a ON a.id = s.owner_account_id
		WHERE s.id = ? AND s.owner_type = ? AND a.provider = ? AND a.subject = ?)`,
		id, owner.Type, owner.Provider, owner.Subject).Scan(&owned); err != nil {
		return false, fmt.Errorf("edgestore: server owner: %w", err)
	}
	return owned, nil
}

// ProvisionedOwner returns the account that owns the hosted server id, a
// record made by ProvisionServer or InstallProvision, and nil when id has no such record,
// the record has no owner or the owner's account is blocked. Like OwnedBy
// it reads the record and the account in one statement.
func (s *Store) ProvisionedOwner(ctx context.Context, id string) (*edgeproto.Account, error) {
	var owner edgeproto.AccountInfo
	var rowID int64
	err := s.rdb.QueryRowContext(ctx, `SELECT `+accountCols+` FROM servers s
		JOIN accounts a ON a.id = s.owner_account_id
		WHERE s.id = ? AND s.kind = ? AND s.owner_type = ?
			AND NOT EXISTS (SELECT 1 FROM blocked_accounts b WHERE b.provider = a.provider AND b.subject = a.subject)`,
		id, edgeproto.ServerHosted, edgeproto.PrincipalAccount).Scan(accountDest(&rowID, &owner)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("edgestore: provisioned owner of server %s: %w", id, err)
	}
	return &owner.Account, nil
}

// Enrollment is where and when a server last enrolled, and the build it
// reported. A zero Enrollment records nothing.
type Enrollment struct {
	RelayOrigin  string
	AgentVersion string
	At           time.Time
}

// columns are e's values for servers.relay_origin, agent_version and
// enrolled_at: all NULL for a zero e.
func (e Enrollment) columns() (origin, build sql.NullString, at sql.NullInt64) {
	if e.RelayOrigin == "" {
		return
	}
	return sql.NullString{String: e.RelayOrigin, Valid: true}, sql.NullString{String: e.AgentVersion, Valid: true},
		sql.NullInt64{Int64: unix(e.At), Valid: true}
}

// enrolledInterval is how old a claimed server's stored enrollment time
// may grow before an enrollment that changed nothing else refreshes it.
const enrolledInterval = time.Hour

// EnrollServer records the name and access policy a claimed server
// announced when it enrolled, with its enrollment, and reports whether it
// is claimed and since when it signs its control messages to this edge,
// zero when it has not said so (RecordSigning). An unclaimed server
// records nothing, and neither does a server recorded as signing unless
// verified is set, the connection's first message having verified. Nor
// does an enrollment of a claimed server that would change nothing
// stored but its enrollment time: it reads on the read pool and does not
// wait for the writer. Such an enrollment reports stale when the stored
// time is more than enrolledInterval older than e.At, for the caller to
// record it with RefreshEnrolled. Any other outcome of that read, an
// unknown server included, takes the writer, so an enrollment during the
// server's first claim waits for that claim.
func (s *Store) EnrollServer(ctx context.Context, id, name string, policy edgeproto.AccessPolicy, e Enrollment, verified bool) (claimed, stale bool, signsSince time.Time, err error) {
	origin, build, at := e.columns()
	var storedName string
	var storedPolicy edgeproto.AccessPolicy
	var storedOrigin, storedBuild sql.NullString
	var storedAt, signs sql.NullInt64
	read := s.rdb.QueryRowContext(ctx, `SELECT name, access_policy, relay_origin, agent_version, enrolled_at, signs_since FROM servers WHERE id = ?`, id).
		Scan(&storedName, &storedPolicy, &storedOrigin, &storedBuild, &storedAt, &signs) == nil
	if read && signs.Valid && !verified {
		return true, false, nullTime(signs), nil
	}
	if read && storedName == name && storedPolicy == policy &&
		(!origin.Valid || storedOrigin == origin && storedBuild == build) {
		return true, origin.Valid && (!storedAt.Valid || storedAt.Int64 < unix(e.At.Add(-enrolledInterval))), nullTime(signs), nil
	}
	tx, end, err := s.begin(ctx, wEnrollServer.normalUnless(!read || storedPolicy != policy))
	if err != nil {
		return false, false, time.Time{}, fmt.Errorf("edgestore: enroll server: %w", err)
	}
	defer end()
	err = tx.QueryRowContext(ctx, `SELECT signs_since FROM servers WHERE id = ?`, id).Scan(&signs)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, false, time.Time{}, nil
	case err != nil:
		return false, false, time.Time{}, fmt.Errorf("edgestore: enroll server: %w", err)
	case signs.Valid && !verified:
		return true, false, nullTime(signs), nil
	}
	if _, err = tx.ExecContext(ctx, enrollQuery, name, policy, origin, build, at, id); err != nil {
		return false, false, time.Time{}, fmt.Errorf("edgestore: enroll server: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return false, false, time.Time{}, fmt.Errorf("edgestore: enroll server: %w", err)
	}
	return true, false, nullTime(signs), nil
}

// nullTime is the time a nullable time column holds, zero for NULL.
func nullTime(n sql.NullInt64) time.Time {
	if !n.Valid {
		return time.Time{}
	}
	return fromUnix(n.Int64)
}

// RecordSigning records that the claimed server id signs its control
// messages to this edge since now, and reports whether it wrote that: a
// server recorded already keeps its time. It returns ErrNotFound for a
// server that is not claimed.
func (s *Store) RecordSigning(ctx context.Context, id string, now time.Time) (written bool, err error) {
	tx, end, err := s.begin(ctx, wRecordSigning)
	if err != nil {
		return false, fmt.Errorf("edgestore: record signing of %s: %w", id, err)
	}
	defer end()
	var claimed bool
	err = oneRow(tx.ExecContext(ctx, `UPDATE servers SET signs_since = ? WHERE id = ? AND signs_since IS NULL`, unix(now), id))
	switch {
	case errors.Is(err, ErrNotFound):
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE id = ?)`, id).Scan(&claimed); err == nil && !claimed {
			return false, ErrNotFound
		}
	case err == nil:
		written = true
		err = tx.Commit()
	}
	if err != nil {
		return false, fmt.Errorf("edgestore: record signing of %s: %w", id, err)
	}
	return written, nil
}

// AcceptUnsigned forgets that server id signs its control messages, so
// that the edge accepts unsigned ones from it again from its next
// enrollment. It returns ErrNotFound when no such time is recorded.
func (s *Store) AcceptUnsigned(ctx context.Context, id string) error {
	err := oneRow(s.exec(ctx, wAcceptUnsigned, `UPDATE servers SET signs_since = NULL WHERE id = ? AND signs_since IS NOT NULL`, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("edgestore: accept unsigned messages from %s: %w", id, err)
	}
	return err
}

// Seen is an enrollment of a claimed server, by its id, that changed
// nothing stored but its enrollment time.
type Seen struct {
	ID          string
	RelayOrigin string
	At          time.Time
}

// RefreshEnrolled records, in one transaction, each enrollment time in
// seen that is more than enrolledInterval newer than the server's stored
// one, while the server's stored relay origin is still the one it
// enrolled at: a refresh that comes after a move, a newer enrollment or
// another refresh within the interval changes nothing.
func (s *Store) RefreshEnrolled(ctx context.Context, seen []Seen) error {
	if len(seen) == 0 {
		return nil
	}
	tx, end, err := s.begin(ctx, wRefreshEnrolled)
	if err != nil {
		return fmt.Errorf("edgestore: refresh enrollment times: %w", err)
	}
	defer end()
	for _, e := range seen {
		if _, err := tx.ExecContext(ctx, `UPDATE servers SET enrolled_at = ?
			WHERE id = ? AND relay_origin = ? AND (enrolled_at IS NULL OR enrolled_at < ?)`,
			unix(e.At), e.ID, e.RelayOrigin, unix(e.At.Add(-enrolledInterval))); err != nil {
			return fmt.Errorf("edgestore: refresh enrollment time of %s: %w", e.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("edgestore: refresh enrollment times: %w", err)
	}
	return nil
}

// enrollQuery runs at every enrollment that changes something stored
// other than the enrollment time.
const enrollQuery = `UPDATE servers SET name = ?, access_policy = ?,
	relay_origin = COALESCE(?, relay_origin), agent_version = COALESCE(?, agent_version), enrolled_at = COALESCE(?, enrolled_at)
	WHERE id = ?`

// ownerAccount returns the row id of the existing account a principal
// names, ErrNoAccount when it has none, or ErrAccountBlocked.
func ownerAccount(ctx context.Context, tx *sql.Tx, owner edgeproto.Principal) (int64, error) {
	if err := owner.Validate(); err != nil {
		return 0, err
	}
	var id int64
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT a.id,
			EXISTS (SELECT 1 FROM blocked_accounts b WHERE b.provider = a.provider AND b.subject = a.subject)
		FROM accounts a WHERE a.provider = ? AND a.subject = ?`, owner.Provider, owner.Subject).Scan(&id, &blocked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, ErrNoAccount
	case err != nil:
		return 0, err
	case blocked:
		return 0, ErrAccountBlocked
	}
	return id, nil
}

// RecordClaim records owner, an existing account, as the owner of server
// id, which has none: a server never claimed here, created with name and
// policy as a self-hosted server, or a claimed self-hosted server that is
// ownerless. It records the enrollment e the claim was made on, and
// fails, recording nothing, with ErrServerBlocked, ErrNoAccount,
// ErrAccountBlocked, or ErrHasOwner when another account owns it or it is
// a hosted server, whose owner comes from a signed order. A server
// owner already owns records nothing else and returns nil, so a repeated
// report succeeds.
// With signs set, the server sent a signed Signing on the connection the
// claim came on, and the claim records, as RecordSigning does, that it
// signs its control messages since now.
func (s *Store) RecordClaim(ctx context.Context, id, name string, policy edgeproto.AccessPolicy,
	owner edgeproto.Principal, e Enrollment, now time.Time, signs bool) error {
	tx, end, err := s.begin(ctx, wRecordClaim)
	if err != nil {
		return fmt.Errorf("edgestore: record claim: %w", err)
	}
	defer end()
	var blocked bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM blocked_servers WHERE id = ?)`, id).
		Scan(&blocked); err != nil {
		return fmt.Errorf("edgestore: record claim: %w", err)
	}
	if blocked {
		return ErrServerBlocked
	}
	ownerID, err := ownerAccount(ctx, tx, owner)
	if err != nil {
		return fmt.Errorf("edgestore: record claim: %w", err)
	}
	origin, build, at := e.columns()
	signsSince := sql.NullInt64{Int64: unix(now), Valid: signs}
	err = oneRow(tx.ExecContext(ctx, `INSERT INTO servers
			(id, name, kind, access_policy, owner_type, owner_account_id, claimed_at, relay_origin, agent_version, enrolled_at, signs_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			name = excluded.name, access_policy = excluded.access_policy, owner_type = excluded.owner_type,
			owner_account_id = excluded.owner_account_id, claimed_at = excluded.claimed_at,
			relay_origin = COALESCE(excluded.relay_origin, servers.relay_origin),
			agent_version = COALESCE(excluded.agent_version, servers.agent_version),
			enrolled_at = COALESCE(excluded.enrolled_at, servers.enrolled_at),
			signs_since = COALESCE(servers.signs_since, excluded.signs_since)
		WHERE servers.owner_account_id IS NULL AND servers.kind = excluded.kind`,
		id, name, edgeproto.ServerSelfHosted, policy, owner.Type, ownerID, unix(now), origin, build, at, signsSince))
	if errors.Is(err, ErrNotFound) {
		var same bool
		if err = tx.QueryRowContext(ctx, `SELECT owner_type IS ? AND owner_account_id IS ? FROM servers WHERE id = ?`,
			owner.Type, ownerID, id).Scan(&same); err != nil {
			return fmt.Errorf("edgestore: record claim: %w", err)
		}
		if !same {
			return ErrHasOwner
		}
		if !signs {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE servers SET signs_since = COALESCE(signs_since, ?) WHERE id = ?`, signsSince, id)
	}
	if err != nil {
		return fmt.Errorf("edgestore: record claim: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("edgestore: record claim: %w", err)
	}
	return nil
}

// ProvisionServer records server id, which has no record here, as a hosted
// server owner, an existing account, owns, before the server first
// enrolls. It fails, recording nothing, with ErrServerBlocked,
// ErrNoAccount, ErrAccountBlocked, or ErrHasOwner when the server has a
// record that is not this one. Repeating it for the same owner succeeds.
func (s *Store) ProvisionServer(ctx context.Context, id string, owner edgeproto.Principal, now time.Time) error {
	tx, end, err := s.begin(ctx, wProvisionServer)
	if err != nil {
		return fmt.Errorf("edgestore: provision server: %w", err)
	}
	defer end()
	var blocked bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM blocked_servers WHERE id = ?)`, id).
		Scan(&blocked); err != nil {
		return fmt.Errorf("edgestore: provision server: %w", err)
	}
	if blocked {
		return ErrServerBlocked
	}
	ownerID, err := ownerAccount(ctx, tx, owner)
	if err != nil {
		return fmt.Errorf("edgestore: provision server: %w", err)
	}
	err = oneRow(tx.ExecContext(ctx, `INSERT INTO servers (id, name, kind, access_policy, owner_type, owner_account_id, claimed_at)
		VALUES (?, '', ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		id, edgeproto.ServerHosted, edgeproto.PolicyApprovedDevices, owner.Type, ownerID, unix(now)))
	if errors.Is(err, ErrNotFound) {
		var same bool
		if err = tx.QueryRowContext(ctx, `SELECT kind = ? AND owner_type IS ? AND owner_account_id IS ? FROM servers WHERE id = ?`,
			edgeproto.ServerHosted, owner.Type, ownerID, id).Scan(&same); err != nil {
			return fmt.Errorf("edgestore: provision server: %w", err)
		}
		if !same {
			return ErrHasOwner
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("edgestore: provision server: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("edgestore: provision server: %w", err)
	}
	return nil
}

// TransferOwner records owner, an existing account, as the owner of the
// claimed server id. It fails with ErrNotFound for a server that is not
// claimed, ErrNoAccount or ErrAccountBlocked. A server whose owner is
// already owner, an account that is not blocked, records nothing: the
// server reports its owner at every enrollment. Only a read that proves
// it skips the writer.
func (s *Store) TransferOwner(ctx context.Context, id string, owner edgeproto.Principal) error {
	if owner.Validate() == nil {
		var same bool
		if s.rdb.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers s JOIN accounts a ON a.id = s.owner_account_id
			WHERE s.id = ? AND s.owner_type = ? AND a.provider = ? AND a.subject = ?
				AND NOT EXISTS (SELECT 1 FROM blocked_accounts b WHERE b.provider = a.provider AND b.subject = a.subject))`,
			id, owner.Type, owner.Provider, owner.Subject).Scan(&same) == nil && same {
			return nil
		}
	}
	tx, end, err := s.begin(ctx, wTransferOwner)
	if err != nil {
		return fmt.Errorf("edgestore: transfer owner: %w", err)
	}
	defer end()
	ownerID, err := ownerAccount(ctx, tx, owner)
	if err != nil {
		return fmt.Errorf("edgestore: transfer owner: %w", err)
	}
	err = oneRow(tx.ExecContext(ctx, `UPDATE servers SET owner_type = ?, owner_account_id = ? WHERE id = ?`,
		owner.Type, ownerID, id))
	if errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("edgestore: transfer owner: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("edgestore: transfer owner: %w", err)
	}
	return nil
}

// DropOwner records that the claimed server id has no owner, or returns
// ErrNotFound for a server that is not claimed. A server already
// ownerless records nothing: an ownerless server reports so at every
// enrollment. Only a read that proves it skips the writer.
func (s *Store) DropOwner(ctx context.Context, id string) error {
	var ownerless bool
	if s.rdb.QueryRowContext(ctx, `SELECT owner_account_id IS NULL FROM servers WHERE id = ?`, id).Scan(&ownerless) == nil && ownerless {
		return nil
	}
	err := oneRow(s.exec(ctx, wDropOwner, `UPDATE servers SET owner_type = NULL, owner_account_id = NULL WHERE id = ?`, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("edgestore: drop owner: %w", err)
	}
	return err
}

// ServerOwned reports whether a claim cannot give server id an owner: it
// has one, or it is a hosted server, whose owner comes from a signed
// order. A server that is not claimed has none.
func (s *Store) ServerOwned(ctx context.Context, id string) (bool, error) {
	var owned bool
	err := s.rdb.QueryRowContext(ctx, `SELECT owner_account_id IS NOT NULL OR kind = ? FROM servers WHERE id = ?`,
		edgeproto.ServerHosted, id).Scan(&owned)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("edgestore: read owner of server %s: %w", id, err)
	}
	return owned, nil
}

// DeleteServer forgets a server with its directory.
func (s *Store) DeleteServer(ctx context.Context, id string) error {
	tx, end, err := s.begin(ctx, wDeleteServer)
	if err != nil {
		return fmt.Errorf("edgestore: delete server: %w", err)
	}
	defer end()
	if err = oneRow(tx.ExecContext(ctx, `DELETE FROM servers WHERE id = ?`, id)); err != nil {
		return err
	}
	if err = retireServer(ctx, tx, id); err != nil {
		return fmt.Errorf("edgestore: delete server: %w", err)
	}
	return tx.Commit()
}

// DeleteOwnedServer forgets server id with its directory when the account
// owner owns it. It fails, forgetting nothing, with ErrNotFound for a
// server that is not claimed and ErrNotOwner for one owner does not own.
func (s *Store) DeleteOwnedServer(ctx context.Context, id string, owner edgeproto.Account) error {
	tx, end, err := s.begin(ctx, wDeleteOwned)
	if err != nil {
		return fmt.Errorf("edgestore: delete server: %w", err)
	}
	defer end()
	err = oneRow(tx.ExecContext(ctx, `DELETE FROM servers WHERE id = ?
		AND owner_account_id = (SELECT id FROM accounts WHERE provider = ? AND subject = ?)`,
		id, owner.Provider, owner.Subject))
	if errors.Is(err, ErrNotFound) {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE id = ?)`, id).Scan(&exists); err != nil {
			return fmt.Errorf("edgestore: delete server: %w", err)
		}
		if exists {
			return ErrNotOwner
		}
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("edgestore: delete server: %w", err)
	}
	if err = retireServer(ctx, tx, id); err != nil {
		return fmt.Errorf("edgestore: delete server: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("edgestore: delete server: %w", err)
	}
	return nil
}

// ReplaceDirectory replaces a claimed server's directory with entries in
// one transaction. The caller validates the entries. A member entry for
// an account whose deletion the server is owed (PendingDeletions) is not
// stored: the server has not removed it yet. A directory equal to the
// stored one, in the same order, records nothing unless the server also
// stores a member entry for an account whose deletion it is owed: the
// server pushes its directory at every enrollment. Only a read that
// proves it skips the writer.
func (s *Store) ReplaceDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry) error {
	return s.replaceDirectory(ctx, serverID, entries, nil)
}

// ErrDeletionOwed reports a retried directory that an account deletion
// owed to its server overtook.
var ErrDeletionOwed = errors.New("edgestore: an account deletion owed to the server came after this push")

// ReplaceRetriedDirectory is ReplaceDirectory for a directory serverID
// pushed at pushed whose store failed before. When an account deletion
// owed to serverID was recorded at or after pushed it stores nothing and
// returns ErrDeletionOwed: the deletion removed memberships the directory
// would bring back. The check runs in the transaction that stores.
func (s *Store) ReplaceRetriedDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry, pushed time.Time) error {
	return s.replaceDirectory(ctx, serverID, entries, &pushed)
}

func (s *Store) replaceDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry, pushed *time.Time) error {
	if same, err := s.sameDirectory(ctx, serverID, entries, pushed); err == nil && same {
		return nil
	}
	if s.directoryTx != nil {
		s.directoryTx()
	}
	tx, end, err := s.begin(ctx, wReplaceDirectory)
	if err != nil {
		return fmt.Errorf("edgestore: replace directory: %w", err)
	}
	defer end()
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM servers WHERE id = ?`, serverID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("edgestore: replace directory: %w", err)
	}
	if pushed != nil {
		var owed bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pending_account_deletions
			WHERE server_id = ? AND created_at >= ?)`, serverID, unix(*pushed)).Scan(&owed); err != nil {
			return fmt.Errorf("edgestore: replace directory: read deletions owed: %w", err)
		}
		if owed {
			return ErrDeletionOwed
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM directory_entries WHERE server_id = ?`, serverID); err != nil {
		return fmt.Errorf("edgestore: replace directory: %w", err)
	}
	// One prepared insert shortens the time this holds the database's
	// write lock, which every sign-in and connection also needs.
	insert, err := tx.PrepareContext(ctx, `INSERT INTO directory_entries
		(server_id, kind, provider, subject, login, email, role, expires_at, join_by_sign_in)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9 WHERE ?2 != 'member' OR NOT EXISTS (
			SELECT 1 FROM pending_account_deletions WHERE server_id = ?1 AND provider = ?3 AND subject = ?4)`)
	if err != nil {
		return fmt.Errorf("edgestore: replace directory: %w", err)
	}
	defer insert.Close() //nolint:errcheck // closed with the transaction
	for _, e := range entries {
		r := storedEntry(e)
		if _, err := insert.ExecContext(ctx, serverID, r.kind, r.provider, r.subject, r.login, r.email, r.role, r.expires, r.joinBySignIn); err != nil {
			return fmt.Errorf("edgestore: replace directory: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("edgestore: replace directory: %w", err)
	}
	return nil
}

// entryRow is a directory_entries row of one server.
type entryRow struct {
	kind, provider, subject, login, email, role string
	expires                                     int64
	joinBySignIn                                bool
}

func storedEntry(e edgeproto.DirectoryEntry) entryRow {
	r := entryRow{kind: e.Kind, provider: e.Provider, subject: e.Subject, login: e.Login, email: e.Email, role: e.Role,
		joinBySignIn: e.JoinBySignIn}
	if !e.ExpiresAt.IsZero() {
		r.expires = unix(e.ExpiresAt)
	}
	return r
}

// sameDirectory reports whether the claimed server serverID stores
// exactly entries, in their order: the first entry that matches an
// account gives its role, and rows are inserted, so numbered, in the
// order pushed. It reports false while serverID stores a member entry
// for an account whose deletion it is owed, or, for a retried push
// (pushed not nil), is owed a deletion recorded at or after pushed.
func (s *Store) sameDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry, pushed *time.Time) (bool, error) {
	var since sql.NullInt64
	if pushed != nil {
		since = sql.NullInt64{Int64: unix(*pushed), Valid: true}
	}
	rows, err := s.rdb.QueryContext(ctx, `SELECT e.kind, e.provider, e.subject, e.login, e.email, e.role, e.expires_at, e.join_by_sign_in
		FROM servers s LEFT JOIN directory_entries e ON e.server_id = s.id
		WHERE s.id = ? AND NOT EXISTS (SELECT 1 FROM pending_account_deletions d WHERE d.server_id = s.id
			AND (d.created_at >= ? OR EXISTS (SELECT 1 FROM directory_entries m WHERE m.server_id = s.id
				AND m.kind = 'member' AND m.provider = d.provider AND m.subject = d.subject)))
		ORDER BY e.rowid`, serverID, since)
	if err != nil {
		return false, err
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	claimed, n := false, 0
	for rows.Next() {
		claimed = true
		var kind, provider, subject, login, email, role sql.NullString
		var expires sql.NullInt64
		var joinBySignIn sql.NullBool
		if err := rows.Scan(&kind, &provider, &subject, &login, &email, &role, &expires, &joinBySignIn); err != nil {
			return false, err
		}
		if !kind.Valid {
			continue
		}
		if n == len(entries) || storedEntry(entries[n]) != (entryRow{kind.String, provider.String, subject.String, login.String, email.String, role.String,
			expires.Int64, joinBySignIn.Bool}) {
			return false, nil
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return claimed && n == len(entries), nil
}

// Access is what the store holds about one account and one claimed server:
// the server's kind and announced policy, whether the account owns it, and
// the directory entries that may name the account. Entries are
// candidates: the caller decides with edgeproto.DirectoryEntry.Matches.
type Access struct {
	ServerID     string
	Name         string
	Kind         edgeproto.ServerKind
	AccessPolicy edgeproto.AccessPolicy
	Owner        bool
	Entries      []edgeproto.DirectoryEntry
}

// ServerAccess returns a's access to the claimed server id.
func (s *Store) ServerAccess(ctx context.Context, id string, a edgeproto.Account) (Access, error) {
	out, err := s.access(ctx, a, `s.id = ?`, id)
	if err != nil {
		return Access{}, err
	}
	if len(out) == 0 {
		return Access{}, ErrNotFound
	}
	return out[0], nil
}

// AccountAccess returns every claimed server a owns or has a candidate
// directory entry on, ordered by server name.
func (s *Store) AccountAccess(ctx context.Context, a edgeproto.Account) ([]Access, error) {
	return s.access(ctx, a, accountServers, a.Provider, a.Subject, a.Provider, a.Subject, a.Login, a.Email)
}

// accountServers picks AccountAccess's servers through the owner and
// directory indexes. Every request that lists servers runs it, so its cost
// must follow the account's own servers, not every directory at the edge.
const accountServers = `s.id IN (
	SELECT id FROM servers WHERE owner_account_id = (SELECT id FROM accounts WHERE provider = ? AND subject = ?)
	UNION SELECT server_id FROM directory_entries WHERE kind = 'member' AND provider = ? AND subject = ?
	UNION SELECT server_id FROM directory_entries WHERE kind = 'invitation' AND login <> '' AND lower(login) = lower(?)
	UNION SELECT server_id FROM directory_entries WHERE kind = 'invitation' AND email <> '' AND lower(email) = lower(?))`

// accessQuery selects candidates in SQL; lower() folds ASCII only, like
// Matches.
func accessQuery(where string) string {
	return `SELECT s.id, s.name, s.kind, s.access_policy,
			COALESCE(o.provider = ? AND o.subject = ?, 0),
			e.kind, e.provider, e.subject, e.login, e.email, e.role, e.expires_at, e.join_by_sign_in
		FROM servers s
		LEFT JOIN accounts o ON o.id = s.owner_account_id
		LEFT JOIN directory_entries e ON e.server_id = s.id AND (
			(e.kind = 'member' AND e.provider = ? AND e.subject = ?)
			OR (e.kind = 'invitation' AND (
				(e.login <> '' AND lower(e.login) = lower(?)) OR (e.email <> '' AND lower(e.email) = lower(?)))))
		WHERE ` + where + `
		ORDER BY s.name, s.id`
}

func (s *Store) access(ctx context.Context, a edgeproto.Account, where string, whereArgs ...any) ([]Access, error) {
	args := append([]any{a.Provider, a.Subject, a.Provider, a.Subject, a.Login, a.Email}, whereArgs...)
	rows, err := s.rdb.QueryContext(ctx, accessQuery(where), args...)
	if err != nil {
		return nil, fmt.Errorf("edgestore: read access: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []Access
	for rows.Next() {
		var acc Access
		var kind, provider, subject, login, email, role sql.NullString
		var expires sql.NullInt64
		var joinBySignIn sql.NullBool
		if err := rows.Scan(&acc.ServerID, &acc.Name, &acc.Kind, &acc.AccessPolicy, &acc.Owner,
			&kind, &provider, &subject, &login, &email, &role, &expires, &joinBySignIn); err != nil {
			return nil, fmt.Errorf("edgestore: read access: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].ServerID != acc.ServerID {
			out = append(out, acc)
		}
		if !kind.Valid {
			continue
		}
		e := edgeproto.DirectoryEntry{Kind: kind.String, Provider: provider.String, Subject: subject.String,
			Login: login.String, Email: email.String, Role: role.String, JoinBySignIn: joinBySignIn.Bool}
		if expires.Int64 != 0 {
			e.ExpiresAt = fromUnix(expires.Int64)
		}
		last := &out[len(out)-1]
		last.Entries = append(last.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("edgestore: read access: %w", err)
	}
	return out, nil
}
