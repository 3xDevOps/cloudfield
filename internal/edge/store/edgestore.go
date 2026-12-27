// Package edgestore is the edge's SQLite store: accounts, browser sessions,
// device authorizations, devices, claimed servers with their owners and
// directories, the account deletions owed to servers, the relay's monthly
// egress, and the servers and accounts the operator blocked. It stores
// bearer secrets only as edgeproto.HashToken values.
package edgestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"time"

	sqlite "modernc.org/sqlite" // pure-Go sqlite driver
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrNotFound reports a missing, expired or already used row.
var ErrNotFound = errors.New("edgestore: not found")

// ErrConflict reports a row whose unique key is taken.
var ErrConflict = errors.New("edgestore: already exists")

// ErrServerBlocked and ErrAccountBlocked report a server id or an account
// the edge's operator blocked.
var (
	ErrServerBlocked  = errors.New("edgestore: server is blocked")
	ErrAccountBlocked = errors.New("edgestore: account is blocked")
)

// ErrNoAccount reports an owner that has no account at this edge,
// ErrHasOwner a claim of a server that has an owner, and ErrNotOwner a
// removal by an account that does not own the server.
var (
	ErrNoAccount = errors.New("edgestore: no account at this edge")
	ErrHasOwner  = errors.New("edgestore: server has an owner")
	ErrNotOwner  = errors.New("edgestore: server has another owner")
)

// ErrBusy reports a write that waited busyTimeout for the writer
// connection, as SQLite's busy timeout bounds the wait for its write lock.
var ErrBusy = errors.New("edgestore: database busy")

const busyTimeout = 5 * time.Second

// Store is the edge database. Every write goes through db, which holds one
// connection, so writers wait for it in Go, at most busyTimeout as SQLite
// would, rather than each holding a connection that polls SQLite's write
// lock; reads go through rdb, a pool of read-only connections, so they
// never wait behind a write. No method
// may use db while it holds a transaction on db: that would wait forever.
type Store struct {
	db         *sql.DB
	rdb        *sql.DB
	writerWait time.Duration
	// directoryTx, when set, runs before a directory store begins its
	// transaction; tests commit a write there.
	directoryTx func()
	// writeHook, when set, sees the writer connection each write holds,
	// set to its synchronous level, before the write uses it; tests read
	// the level there.
	writeHook func(c *sql.Conn, name string)
}

// Open opens (creating if necessary) the database at path and applies
// pending migrations, after a verified backup into the backups directory
// beside it. The file is created 0600 before SQLite sees it, because SQLite
// copies its mode onto the -wal and -shm files. A database a newer binary
// migrated opens unmigrated when its compat floor allows this binary.
func Open(path string) (*Store, error) {
	return open(path, migrations)
}

func open(path string, steps []migration) (*Store, error) {
	db, err := openRW(path)
	if err != nil {
		return nil, err
	}
	if err := prepare(db, path, steps); err != nil {
		db.Close() //nolint:errcheck // the migration error takes precedence
		return nil, err
	}
	return withReaders(db, path)
}

// OpenCurrent opens the existing database at path without migrating it,
// and refuses one this binary would migrate or cannot run on: the operator
// commands use it beside a running edge, which owns the schema.
func OpenCurrent(path string) (*Store, error) {
	db, err := openRW(path)
	if err != nil {
		return nil, err
	}
	s, err := readSchema(db)
	if err == nil && (s.Version < SchemaVersion() || s.CompatFloor > SchemaVersion()) {
		err = fmt.Errorf("edgestore: %s is at schema version %d with compat floor %d, and this binary supports %d",
			path, s.Version, s.CompatFloor, SchemaVersion())
	}
	if err != nil {
		db.Close() //nolint:errcheck // the schema error takes precedence
		return nil, err
	}
	return withReaders(db, path)
}

// withReaders limits the writer db to one connection and opens the read
// pool on path, once db has migrated it. modernc's SQLite runs on the
// calling goroutine, so readers beyond GOMAXPROCS add contention, not
// throughput; idle readers stay open, because a new connection reads the
// schema again.
func withReaders(db *sql.DB, path string) (*Store, error) {
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	rdb, err := openRO(path)
	if err != nil {
		db.Close() //nolint:errcheck // the open error takes precedence
		return nil, err
	}
	n := runtime.GOMAXPROCS(0)
	rdb.SetMaxOpenConns(n)
	rdb.SetMaxIdleConns(n)
	return &Store{db: db, rdb: rdb, writerWait: busyTimeout}, nil
}

// writer waits at most writerWait, or until ctx ends if that is sooner,
// for the writer connection, set to commit at w's level. Only the wait is
// bounded: the write that follows runs under ctx alone. The caller calls
// done, which returns the connection.
func (s *Store) writer(ctx context.Context, w write) (c *sql.Conn, done func(), err error) {
	wctx, cancel := context.WithTimeout(ctx, s.writerWait)
	defer cancel()
	c, err = s.db.Conn(wctx)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, fmt.Errorf("%w: waited %s for the writer connection", ErrBusy, s.writerWait)
		}
		return nil, nil, err
	}
	if err = syncFor(ctx, c, w); err != nil {
		release(ctx, c, w)
		return nil, nil, err
	}
	if s.writeHook != nil {
		s.writeHook(c, w.name)
	}
	return c, func() { release(ctx, c, w) }, nil
}

func (s *Store) exec(ctx context.Context, w write, query string, args ...any) (sql.Result, error) {
	c, done, err := s.writer(ctx, w)
	if err != nil {
		return nil, err
	}
	defer done()
	return c.ExecContext(ctx, query, args...)
}

// begin starts a transaction on the writer connection; end rolls it back
// unless it committed, and returns the connection.
func (s *Store) begin(ctx context.Context, w write) (tx *sql.Tx, end func(), err error) {
	c, done, err := s.writer(ctx, w)
	if err != nil {
		return nil, nil, err
	}
	if tx, err = c.BeginTx(ctx, nil); err != nil {
		done()
		return nil, nil, err
	}
	return tx, func() {
		tx.Rollback() //nolint:errcheck // no-op after Commit
		done()
	}, nil
}

func openRW(path string) (*sql.DB, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("edgestore: create %s: %w", path, err)
	}
	if err = f.Close(); err != nil {
		return nil, fmt.Errorf("edgestore: create %s: %w", path, err)
	}
	// temp_store(memory): the edge may run on a read-only root, where
	// SQLite could not create its temporary files outside the data
	// directory.
	dsn := "file:" + url.PathEscape(path) +
		"?_pragma=busy_timeout(" + strconv.FormatInt(busyTimeout.Milliseconds(), 10) + ")&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(memory)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("edgestore: open %s: %w", path, err)
	}
	return db, nil
}

// HasIdentities reports whether the database holds an account or a
// claimed server, which the edge's signing key vouches for.
func (s *Store) HasIdentities(ctx context.Context) (bool, error) {
	var has bool
	if err := s.rdb.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM accounts) OR EXISTS (SELECT 1 FROM servers)`).Scan(&has); err != nil {
		return false, fmt.Errorf("edgestore: read accounts and servers: %w", err)
	}
	return has, nil
}

// Ping checks that the database answers a read.
func (s *Store) Ping(ctx context.Context) error {
	var v int
	if err := s.rdb.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		return fmt.Errorf("edgestore: ping: %w", err)
	}
	return nil
}

// Close closes the database. The writer closes last: SQLite's final
// checkpoint needs a connection that may write.
func (s *Store) Close() error {
	if err := errors.Join(s.rdb.Close(), s.db.Close()); err != nil {
		return fmt.Errorf("edgestore: close: %w", err)
	}
	return nil
}

// migration is one step of the schema history, applied in its own
// transaction. floor is the lowest schema version a binary must support to
// run correctly on the database after this step. A step keeps the previous
// step's floor only when it is additive (a new table, a nullable or
// defaulted column, an index) and an older binary stays correct without
// reading or maintaining what it adds; any step an older binary must know
// about, such as a new revocation or block, sets the floor to its own
// version.
type migration struct {
	floor int
	sql   string
}

// SchemaVersion is the schema version this binary migrates to.
func SchemaVersion() int { return len(migrations) }

// CompatFloor is the lowest schema version a binary must support to run on
// a database at SchemaVersion.
func CompatFloor() int { return migrations[len(migrations)-1].floor }

// migrations is the append-only schema history; entry i is version i+1.
var migrations = []migration{{floor: 1, sql: `
CREATE TABLE accounts (
	id          INTEGER PRIMARY KEY,
	public_id   TEXT NOT NULL UNIQUE,
	provider    TEXT NOT NULL,
	subject     TEXT NOT NULL,
	email       TEXT NOT NULL,
	login       TEXT NOT NULL,
	name        TEXT NOT NULL,
	created_at  INTEGER NOT NULL,
	identity_at INTEGER NOT NULL,
	UNIQUE (provider, subject)
);

CREATE TABLE web_sessions (
	id         TEXT PRIMARY KEY,
	token_hash TEXT NOT NULL UNIQUE,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX web_sessions_expiry ON web_sessions(expires_at);

CREATE TABLE device_authorizations (
	code_hash      TEXT PRIMARY KEY,
	user_code_hash TEXT NOT NULL UNIQUE,
	label          TEXT NOT NULL,
	public_key     TEXT NOT NULL,
	client_addr    TEXT NOT NULL,
	status         TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'denied')),
	account_id     INTEGER REFERENCES accounts(id) ON DELETE CASCADE,
	created_at     INTEGER NOT NULL,
	expires_at     INTEGER NOT NULL,
	last_poll_at   INTEGER NOT NULL
);
CREATE INDEX device_authorizations_expiry ON device_authorizations(expires_at);

CREATE TABLE devices (
	id           TEXT PRIMARY KEY,
	token_hash   TEXT NOT NULL UNIQUE,
	account_id   INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	public_key   TEXT NOT NULL,
	label        TEXT NOT NULL,
	created_at   INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL
);
CREATE INDEX devices_account ON devices(account_id);

CREATE TABLE servers (
	id               TEXT PRIMARY KEY,
	name             TEXT NOT NULL,
	kind             TEXT NOT NULL CHECK (kind IN ('self-hosted', 'hosted')),
	access_policy    TEXT NOT NULL CHECK (access_policy IN ('account', 'approved-devices')),
	owner_type       TEXT CHECK (owner_type IN ('account')),
	owner_account_id INTEGER REFERENCES accounts(id),
	claimed_at       INTEGER NOT NULL,
	CHECK ((owner_type IS NULL) = (owner_account_id IS NULL))
);
CREATE INDEX servers_owner ON servers(owner_account_id);

CREATE TABLE directory_entries (
	server_id  TEXT NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	login      TEXT NOT NULL,
	email      TEXT NOT NULL,
	role       TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX directory_server ON directory_entries(server_id);
CREATE INDEX directory_member ON directory_entries(provider, subject) WHERE kind = 'member';
CREATE INDEX directory_login ON directory_entries(lower(login)) WHERE login <> '';
CREATE INDEX directory_email ON directory_entries(lower(email)) WHERE email <> '';

CREATE TABLE egress (
	month TEXT PRIMARY KEY,
	bytes INTEGER NOT NULL
);

CREATE TABLE blocked_servers (
	id         TEXT PRIMARY KEY,
	blocked_at INTEGER NOT NULL
);

CREATE TABLE blocked_accounts (
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	blocked_at INTEGER NOT NULL,
	PRIMARY KEY (provider, subject)
);

CREATE TABLE pending_account_deletions (
	server_id  TEXT NOT NULL,
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (server_id, provider, subject)
);

CREATE TABLE account_reach (
	provider  TEXT NOT NULL,
	subject   TEXT NOT NULL,
	server_id TEXT NOT NULL,
	PRIMARY KEY (provider, subject, server_id)
) WITHOUT ROWID;
`}, {floor: 1, sql: `
ALTER TABLE servers ADD COLUMN relay_origin TEXT;
ALTER TABLE servers ADD COLUMN enrolled_at INTEGER;
ALTER TABLE servers ADD COLUMN agent_version TEXT;
ALTER TABLE device_authorizations ADD COLUMN signin_origin TEXT;
ALTER TABLE devices ADD COLUMN signin_origin TEXT;
ALTER TABLE devices ADD COLUMN signin_origin_seen INTEGER;
ALTER TABLE web_sessions ADD COLUMN signin_origin TEXT;
ALTER TABLE web_sessions ADD COLUMN signin_origin_seen INTEGER;

CREATE TABLE connector_use (
	server_id    TEXT NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
	relay_origin TEXT NOT NULL,
	last_used_at INTEGER NOT NULL,
	PRIMARY KEY (server_id, relay_origin)
) WITHOUT ROWID;

CREATE TABLE origin_pairs (
	relay_origin  TEXT PRIMARY KEY,
	signin_origin TEXT NOT NULL,
	served_at     INTEGER NOT NULL
);

CREATE TABLE origin_recording (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	since      INTEGER NOT NULL,
	started_at INTEGER NOT NULL,
	stopped_at INTEGER
);
`}, {floor: 1, sql: `
CREATE TABLE origin_pair_history (
	relay_origin    TEXT NOT NULL,
	signin_origin   TEXT NOT NULL,
	first_served_at INTEGER NOT NULL,
	served_at       INTEGER NOT NULL,
	seq             INTEGER NOT NULL,
	PRIMARY KEY (relay_origin, signin_origin)
) WITHOUT ROWID;

ALTER TABLE device_authorizations ADD COLUMN relay_origin TEXT;

INSERT INTO origin_pair_history (relay_origin, signin_origin, first_served_at, served_at, seq)
	SELECT relay_origin, signin_origin, served_at, served_at, ROW_NUMBER() OVER (ORDER BY served_at, relay_origin) FROM origin_pairs;

CREATE TRIGGER origin_pair_history_insert AFTER INSERT ON origin_pairs BEGIN
	UPDATE origin_pair_history SET served_at = NEW.served_at,
		seq = (SELECT COALESCE(MAX(seq), 0) + 1 FROM origin_pair_history)
		WHERE relay_origin = NEW.relay_origin AND signin_origin = NEW.signin_origin;
	INSERT INTO origin_pair_history (relay_origin, signin_origin, first_served_at, served_at, seq)
		SELECT NEW.relay_origin, NEW.signin_origin, NEW.served_at, NEW.served_at,
			(SELECT COALESCE(MAX(seq), 0) + 1 FROM origin_pair_history)
		WHERE NOT EXISTS (SELECT 1 FROM origin_pair_history
			WHERE relay_origin = NEW.relay_origin AND signin_origin = NEW.signin_origin);
END;

CREATE TRIGGER origin_pair_history_update AFTER UPDATE ON origin_pairs BEGIN
	UPDATE origin_pair_history SET served_at = NEW.served_at,
		seq = (SELECT COALESCE(MAX(seq), 0) + 1 FROM origin_pair_history)
		WHERE relay_origin = NEW.relay_origin AND signin_origin = NEW.signin_origin;
	INSERT INTO origin_pair_history (relay_origin, signin_origin, first_served_at, served_at, seq)
		SELECT NEW.relay_origin, NEW.signin_origin, NEW.served_at, NEW.served_at,
			(SELECT COALESCE(MAX(seq), 0) + 1 FROM origin_pair_history)
		WHERE NOT EXISTS (SELECT 1 FROM origin_pair_history
			WHERE relay_origin = NEW.relay_origin AND signin_origin = NEW.signin_origin);
END;
`}, {floor: 1, sql: `
ALTER TABLE servers ADD COLUMN signs_since INTEGER;
`}, {floor: 1, sql: `
ALTER TABLE directory_entries ADD COLUMN join_by_sign_in INTEGER NOT NULL DEFAULT 0;
`}, {floor: 6, sql: `
CREATE TABLE provision_receipts (
 server_id TEXT PRIMARY KEY NOT NULL,
 installation_id TEXT NOT NULL UNIQUE,
 statement_id TEXT NOT NULL UNIQUE,
 provisioning_sha256 TEXT NOT NULL,
 issued_at INTEGER NOT NULL,
 not_after INTEGER NOT NULL,
 account_id INTEGER REFERENCES accounts(id) ON DELETE SET NULL
);
CREATE INDEX provision_account ON provision_receipts(account_id);

CREATE TRIGGER provision_remove AFTER DELETE ON servers BEGIN
 UPDATE provision_receipts SET account_id = NULL WHERE server_id = OLD.id;
END;
CREATE TRIGGER provision_replace AFTER INSERT ON servers BEGIN
 UPDATE provision_receipts SET account_id = NULL WHERE server_id = NEW.id;
END;
CREATE TRIGGER provision_change AFTER UPDATE OF id, kind, owner_type, owner_account_id, claimed_at ON servers
WHEN OLD.id IS NOT NEW.id OR OLD.kind IS NOT NEW.kind OR OLD.owner_type IS NOT NEW.owner_type
 OR OLD.owner_account_id IS NOT NEW.owner_account_id OR OLD.claimed_at IS NOT NEW.claimed_at BEGIN
 UPDATE provision_receipts SET account_id = NULL WHERE server_id = OLD.id;
END;
CREATE TRIGGER provision_identity AFTER UPDATE OF provider, subject ON accounts
WHEN OLD.provider IS NOT NEW.provider OR OLD.subject IS NOT NEW.subject BEGIN
 UPDATE provision_receipts SET account_id = NULL WHERE account_id = OLD.id;
END;
CREATE TRIGGER provision_account_block AFTER INSERT ON blocked_accounts BEGIN
 UPDATE provision_receipts SET account_id = NULL WHERE account_id =
  (SELECT id FROM accounts WHERE provider = NEW.provider AND subject = NEW.subject);
END;
CREATE TRIGGER provision_server_block AFTER INSERT ON blocked_servers BEGIN
 UPDATE provision_receipts SET account_id = NULL WHERE server_id = NEW.id;
END;
`}, {floor: 6, sql: `
CREATE TABLE edge_consent (
 account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 version TEXT NOT NULL,
 accepted_at INTEGER NOT NULL
);
`}}

// Schema is a database's schema version and the compat floor recorded
// with it.
type Schema struct {
	Version     int
	CompatFloor int
}

func prepare(db *sql.DB, path string, steps []migration) error {
	s, err := readSchema(db)
	if err != nil {
		return err
	}
	supported := len(steps)
	switch {
	case s.Version > supported && s.CompatFloor <= supported:
		slog.Warn("edgestore: the database was migrated by a newer binary; running on it unmigrated, as its compat floor allows",
			"path", path, "schema", s.Version, "compat_floor", s.CompatFloor, "supported", supported)
		return nil
	case s.Version > supported:
		return fmt.Errorf("edgestore: database schema version %d is newer than this binary supports (%d); %s",
			s.Version, supported, restoreHint(path, supported, s.CompatFloor))
	}
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("edgestore: migrate: %w", err)
	}
	if err = syncFor(ctx, c, wPrepare); err != nil {
		release(ctx, c, wPrepare)
		return err
	}
	defer release(ctx, c, wPrepare)
	if _, err = c.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version      INTEGER PRIMARY KEY,
		applied_at   INTEGER NOT NULL,
		compat_floor INTEGER
	)`); err != nil {
		return fmt.Errorf("edgestore: create schema_migrations: %w", err)
	}
	hasFloor, err := hasFloorColumn(db)
	if err != nil {
		return err
	}
	if s.Version > 0 && (s.Version < supported || !hasFloor) {
		if err := backupBeforeMigrating(path, s.Version, supported); err != nil {
			return err
		}
	}
	if !hasFloor {
		if _, err := c.ExecContext(ctx, `ALTER TABLE schema_migrations ADD COLUMN compat_floor INTEGER;
			UPDATE schema_migrations SET compat_floor = version`); err != nil {
			return fmt.Errorf("edgestore: add schema_migrations.compat_floor: %w", err)
		}
	}
	for v := s.Version + 1; v <= supported; v++ {
		tx, err := c.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("edgestore: begin migration %d: %w", v, err)
		}
		if _, err := tx.Exec(steps[v-1].sql); err != nil {
			tx.Rollback() //nolint:errcheck // the migration error takes precedence
			return fmt.Errorf("edgestore: apply migration %d: %w", v, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (version, applied_at, compat_floor) VALUES (?, unixepoch(), ?)`,
			v, steps[v-1].floor); err != nil {
			tx.Rollback() //nolint:errcheck // the migration error takes precedence
			return fmt.Errorf("edgestore: record migration %d: %w", v, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("edgestore: commit migration %d: %w", v, err)
		}
	}
	return nil
}

// hasFloorColumn reports whether schema_migrations records compat floors.
// In one made before they existed, each recorded step counts as its own
// version's floor.
func hasFloorColumn(db rowQuerier) (bool, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('schema_migrations') WHERE name = 'compat_floor'`).Scan(&n); err != nil {
		return false, fmt.Errorf("edgestore: read schema_migrations columns: %w", err)
	}
	return n == 1, nil
}

// readSchema reads the schema without changing the database. A step
// recorded without a floor counts as its own version.
// rowQuerier is a *sql.DB or a *sql.Tx.
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func readSchema(db rowQuerier) (Schema, error) {
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&tables); err != nil {
		return Schema{}, fmt.Errorf("edgestore: read schema version: %w", err)
	}
	if tables == 0 {
		return Schema{}, nil
	}
	floor := "version"
	if has, err := hasFloorColumn(db); err != nil {
		return Schema{}, err
	} else if has {
		floor = "COALESCE(compat_floor, version)"
	}
	var s Schema
	if err := db.QueryRow(`SELECT COALESCE(MAX(version), 0), COALESCE(MAX(`+floor+`), 0) FROM schema_migrations`).Scan(&s.Version, &s.CompatFloor); err != nil {
		return Schema{}, fmt.Errorf("edgestore: read schema version: %w", err)
	}
	return s, nil
}

func unix(t time.Time) int64 { return t.UnixNano() }

func fromUnix(n int64) time.Time { return time.Unix(0, n).UTC() }

// oneRow maps an exec result that touched no row to ErrNotFound.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// conflict maps a UNIQUE or PRIMARY KEY violation to ErrConflict.
func conflict(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && (se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || se.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY) {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return err
}
