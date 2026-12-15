package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const connectionSchema = `
CREATE TABLE connections (
	id TEXT PRIMARY KEY,
	generation INTEGER NOT NULL CHECK (generation > 0),
	label TEXT NOT NULL,
	transport TEXT NOT NULL CHECK (transport IN ('http','stdio')),
	endpoint TEXT NOT NULL,
	runner_ref TEXT NOT NULL,
	auth_kind TEXT NOT NULL CHECK (auth_kind IN ('oauth','bearer','none')),
	oauth_mode TEXT NOT NULL,
	oauth_digest TEXT NOT NULL,
	disabled INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE connection_members (
	connection_id TEXT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
	member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	generation INTEGER NOT NULL,
	epoch TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('active','needs_signin')),
	list_revision INTEGER NOT NULL DEFAULT 0,
	listed_at INTEGER,
	PRIMARY KEY (connection_id, member_id)
);
CREATE INDEX connection_members_member ON connection_members(member_id);

CREATE TABLE connection_tools (
	connection_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	name TEXT NOT NULL,
	pin TEXT NOT NULL,
	tool_revision INTEGER NOT NULL,
	PRIMARY KEY (connection_id, member_id, name),
	FOREIGN KEY (connection_id, member_id) REFERENCES connection_members ON DELETE CASCADE
);

CREATE TABLE connection_reviews (
	connection_id TEXT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	pin TEXT NOT NULL,
	generation INTEGER NOT NULL,
	review_revision INTEGER NOT NULL CHECK (review_revision > 0),
	class TEXT NOT NULL CHECK (class IN ('read','write')),
	reviewed_by TEXT NOT NULL,
	reviewed_at INTEGER NOT NULL,
	PRIMARY KEY (connection_id, name, pin)
);

CREATE TABLE connection_review_requests (
	id TEXT PRIMARY KEY,
	connection_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	generation INTEGER NOT NULL,
	epoch TEXT NOT NULL,
	name TEXT NOT NULL,
	tool_revision INTEGER NOT NULL,
	pin TEXT NOT NULL,
	descriptor BLOB NOT NULL CHECK (length(descriptor) BETWEEN 1 AND 1048576),
	expires_at INTEGER NOT NULL,
	UNIQUE (connection_id, member_id, name),
	FOREIGN KEY (connection_id, member_id, name) REFERENCES connection_tools ON DELETE CASCADE
);
CREATE INDEX connection_requests_expiry ON connection_review_requests(expires_at);
`

var connectionDigest = regexp.MustCompile("^[a-f0-9]{64}$")

func validConnection(c domain.ConnectionConfig) bool {
	if strings.TrimSpace(c.Label) == "" {
		return false
	}
	if c.Transport == "stdio" {
		digest, ok := strings.CutPrefix(c.RunnerRef, "sha256:")
		return ok && connectionDigest.MatchString(digest) && c.Endpoint == "" && c.AuthKind == "none" && c.OAuthDigest == "" && c.OAuthMode == ""
	}
	u, err := url.Parse(c.Endpoint)
	if c.Transport != "http" || c.RunnerRef != "" || err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(c.Endpoint, "?#") {
		return false
	}
	if c.AuthKind == "oauth" {
		return (c.OAuthMode == "registered" || c.OAuthMode == "dynamic") && connectionDigest.MatchString(c.OAuthDigest)
	}
	return (c.AuthKind == "none" || c.AuthKind == "bearer") && c.OAuthMode == "" && c.OAuthDigest == ""
}

func connectionError(reason string) error {
	var action string
	switch reason {
	case "forbidden":
		action = "Use an approved account with permission for this action."
	case "invalid":
		action = "Check the connection settings and tool definition."
	case "connection_changed":
		action = "Reload the connection and sign in again."
	case "disabled":
		action = "Ask a super admin to enable the connection."
	case "signin_required":
		action = "Open the connection and sign in again."
	case "refresh_required":
		action = "Refresh the connection's tool list and try again."
	case "target_changed":
		action = "Check the current tool definition and start a new call."
	case "review_needed":
		action = "Request a super admin review of this tool, then start a new call."
	case "no_reviewer":
		action = "Choose another connection."
	case "request_changed":
		action = "Reload the review requests or ask the member to share the tool again."
	}
	return &domain.ConnectionError{Reason: reason, Action: action}
}

func connectionActor(ctx context.Context, tx *sql.Tx, actor domain.MemberID, admin bool) error {
	if actor == "" {
		return connectionError("forbidden")
	}
	if admin {
		err := requireSuperAdmin(ctx, tx, actor)
		if errors.Is(err, ErrConflict) {
			return fmt.Errorf("%w: %w", connectionError("forbidden"), err)
		}
		return err
	}
	var approved bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM members WHERE id=? AND pending=0 AND merged_into='')`, actor).Scan(&approved); err != nil {
		return err
	}
	if !approved {
		return connectionError("forbidden")
	}
	return nil
}

func connectionAudit(ctx context.Context, tx *sql.Tx, actor domain.MemberID, method, target string) error {
	return addAudit(ctx, tx, &AuditEntry{At: time.Now(), Member: actor, Method: "connection." + method, Target: target, Security: true})
}

const connectionColumns = `id,generation,label,transport,endpoint,runner_ref,auth_kind,oauth_mode,oauth_digest,disabled,updated_at`

func scanConnection(row interface{ Scan(...any) error }) (domain.Connection, error) {
	var c domain.Connection
	var at int64
	err := row.Scan(&c.ID, &c.Generation, &c.Label, &c.Transport, &c.Endpoint, &c.RunnerRef, &c.AuthKind, &c.OAuthMode, &c.OAuthDigest, &c.Disabled, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return c, connectionError("connection_changed")
	}
	c.UpdatedAt = decodeTime(at)
	return c, err
}

func connections(ctx context.Context, tx *sql.Tx) ([]domain.Connection, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+connectionColumns+` FROM connections ORDER BY label,id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Connection
	for rows.Next() {
		c, e := scanConnection(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *DB) ListConnections(ctx context.Context, actor domain.MemberID) ([]domain.Connection, error) {
	var out []domain.Connection
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := connectionActor(ctx, tx, actor, false); err != nil {
			return err
		}
		var err error
		out, err = connections(ctx, tx)
		return err
	})
	return out, err
}

func (d *DB) GetConnection(ctx context.Context, actor domain.MemberID, id string) (domain.Connection, error) {
	var c domain.Connection
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := connectionActor(ctx, tx, actor, false); err != nil {
			return err
		}
		var err error
		c, err = scanConnection(tx.QueryRowContext(ctx, `SELECT `+connectionColumns+` FROM connections WHERE id=?`, id))
		return err
	})
	return c, err
}

func (d *DB) CreateConnection(ctx context.Context, actor domain.MemberID, cfg domain.ConnectionConfig) (domain.Connection, error) {
	id, err := newID("conn")
	if err != nil {
		return domain.Connection{}, err
	}
	return d.writeConnection(ctx, actor, id, 0, cfg)
}

func (d *DB) UpdateConnection(ctx context.Context, actor domain.MemberID, id string, generation int64, cfg domain.ConnectionConfig) (domain.Connection, error) {
	if generation < 1 {
		return domain.Connection{}, connectionError("connection_changed")
	}
	return d.writeConnection(ctx, actor, id, generation, cfg)
}

func (d *DB) writeConnection(ctx context.Context, actor domain.MemberID, id string, generation int64, cfg domain.ConnectionConfig) (domain.Connection, error) {
	c := domain.Connection{ID: id, Generation: generation + 1, ConnectionConfig: cfg}
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := connectionActor(ctx, tx, actor, true); err != nil {
			return err
		}
		if !validConnection(cfg) {
			return connectionError("invalid")
		}
		c.UpdatedAt = time.Now().UTC()
		method := "create"
		query := `INSERT INTO connections (` + connectionColumns + `) VALUES (?,?,?,?,?,?,?,?,?,?,?)`
		if generation > 0 {
			method = "update"
			query = `UPDATE connections SET generation=?2,label=?3,transport=?4,endpoint=?5,runner_ref=?6,
				auth_kind=?7,oauth_mode=?8,oauth_digest=?9,disabled=?10,updated_at=?11 WHERE id=?1 AND generation=?2-1`
		}
		err := notFoundOnZeroRows(tx.ExecContext(ctx, query, id, c.Generation, c.Label, c.Transport, c.Endpoint, c.RunnerRef, c.AuthKind, c.OAuthMode, c.OAuthDigest, c.Disabled, c.UpdatedAt.UnixNano()))
		if errors.Is(err, ErrNotFound) {
			return connectionError("connection_changed")
		}
		if err != nil {
			return err
		}
		if generation > 0 {
			if _, err = tx.ExecContext(ctx, `DELETE FROM connection_members WHERE connection_id=?`, id); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM connection_reviews WHERE connection_id=?`, id); err != nil {
				return err
			}
		}
		return connectionAudit(ctx, tx, actor, method, fmt.Sprintf("%s/%d", id, c.Generation))
	})
	if err != nil {
		return domain.Connection{}, fmt.Errorf("store: save connection: %w", err)
	}
	return c, nil
}

const connectionMemberColumns = `connection_id,member_id,generation,epoch,state,list_revision,listed_at`

func scanConnectionMember(row interface{ Scan(...any) error }) (domain.ConnectionMember, error) {
	var m domain.ConnectionMember
	var at *int64
	err := row.Scan(&m.ConnectionID, &m.MemberID, &m.Generation, &m.Epoch, &m.State, &m.ListRevision, &at)
	if at != nil {
		m.ListedAt = decodeTime(*at)
	}
	return m, err
}

// ConnectionFiles gives server-side credential reconciliation one snapshot of
// all configured connections and retained sign-in epochs.
func (d *DB) ConnectionFiles(ctx context.Context) ([]domain.Connection, []domain.ConnectionMember, error) {
	var configs []domain.Connection
	var members []domain.ConnectionMember
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		configs, err = connections(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+connectionMemberColumns+` FROM connection_members`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			m, e := scanConnectionMember(rows)
			if e != nil {
				return e
			}
			members = append(members, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, fmt.Errorf("store: connection files: %w", err)
	}
	return configs, members, nil
}

func connectionMember(ctx context.Context, tx *sql.Tx, actor domain.MemberID, id string, generation int64) (domain.ConnectionMember, error) {
	var empty domain.ConnectionMember
	if err := connectionActor(ctx, tx, actor, false); err != nil {
		return empty, err
	}
	var disabled bool
	err := tx.QueryRowContext(ctx, `SELECT disabled FROM connections WHERE id=? AND generation=?`, id, generation).Scan(&disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, connectionError("connection_changed")
	}
	if err != nil {
		return empty, err
	}
	if disabled {
		return empty, connectionError("disabled")
	}
	m, err := scanConnectionMember(tx.QueryRowContext(ctx, `SELECT `+connectionMemberColumns+` FROM connection_members WHERE connection_id=? AND member_id=?`, id, actor))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ConnectionMember{ConnectionID: id, MemberID: actor, Generation: generation}, nil
	}
	if err == nil && m.Generation != generation {
		return empty, connectionError("connection_changed")
	}
	return m, err
}

func (d *DB) GetConnectionMember(ctx context.Context, actor domain.MemberID, id string, generation int64) (domain.ConnectionMember, error) {
	var m domain.ConnectionMember
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		m, err = connectionMember(ctx, tx, actor, id, generation)
		return err
	})
	return m, err
}

// SignInConnection commits the initial tool list with the epoch. A nil list
// means no fetch, while a non-nil empty list records a completed fetch.
func (d *DB) SignInConnection(ctx context.Context, actor domain.MemberID, id string, generation int64, expectedEpoch, newEpoch string, tools ...domain.ConnectionTool) (domain.ConnectionMember, error) {
	m := domain.ConnectionMember{ConnectionID: id, MemberID: actor, Generation: generation, Epoch: newEpoch, State: "active"}
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		current, err := connectionMember(ctx, tx, actor, id, generation)
		if err != nil {
			return err
		}
		if current.Epoch != expectedEpoch {
			return connectionError("signin_required")
		}
		if newEpoch == "" || newEpoch == expectedEpoch {
			return connectionError("invalid")
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM connection_members WHERE connection_id=? AND member_id=?`, id, actor); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO connection_members(connection_id,member_id,generation,epoch,state)
			VALUES (?,?,?,?,'active')`, id, actor, generation, newEpoch); err != nil {
			return err
		}
		if tools != nil {
			if err := publishConnectionTools(ctx, tx, &m, tools); err != nil {
				return err
			}
		}
		return connectionAudit(ctx, tx, actor, "signin", fmt.Sprintf("%s/%d", id, generation))
	})
	if err != nil {
		return domain.ConnectionMember{}, fmt.Errorf("store: connection sign-in: %w", err)
	}
	return m, nil
}

func (d *DB) SignOutConnection(ctx context.Context, actor domain.MemberID, id, expectedEpoch string) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if actor == "" {
			return connectionError("forbidden")
		}
		var generation int64
		var epoch string
		err := tx.QueryRowContext(ctx, `SELECT generation,epoch FROM connection_members WHERE connection_id=? AND member_id=?`, id, actor).Scan(&generation, &epoch)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if epoch != expectedEpoch {
			return connectionError("signin_required")
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM connection_members WHERE connection_id=? AND member_id=?`, id, actor); err != nil {
			return err
		}
		return connectionAudit(ctx, tx, actor, "signout", fmt.Sprintf("%s/%d", id, generation))
	})
}

func activeConnection(ctx context.Context, tx *sql.Tx, actor domain.MemberID, m domain.ConnectionMember) (domain.ConnectionMember, error) {
	if m.MemberID != actor {
		return domain.ConnectionMember{}, connectionError("forbidden")
	}
	current, err := connectionMember(ctx, tx, actor, m.ConnectionID, m.Generation)
	if err != nil {
		return domain.ConnectionMember{}, err
	}
	if current.State != "active" || current.Epoch != m.Epoch {
		return domain.ConnectionMember{}, connectionError("signin_required")
	}
	return current, nil
}

func requireConnectionList(ctx context.Context, tx *sql.Tx, actor domain.MemberID, m domain.ConnectionMember, publishing bool) error {
	current, err := activeConnection(ctx, tx, actor, m)
	if err != nil {
		return err
	}
	if current.ListRevision != m.ListRevision || (!publishing && current.ListRevision > 0 && current.ListedAt.IsZero()) {
		return connectionError("refresh_required")
	}
	return nil
}

func (d *DB) ConnectionNeedsSignIn(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := activeConnection(ctx, tx, actor, m); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE connection_members SET state='needs_signin',listed_at=NULL WHERE connection_id=? AND member_id=?`, m.ConnectionID, actor); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM connection_tools WHERE connection_id=? AND member_id=?`, m.ConnectionID, actor); err != nil {
			return err
		}
		return connectionAudit(ctx, tx, actor, "needs_signin", fmt.Sprintf("%s/%d", m.ConnectionID, m.Generation))
	})
}

// InvalidateConnectionTools stops use until the next complete fetch. Retain
// the previous pins to compare revisions and bound consent across retries.
func (d *DB) InvalidateConnectionTools(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireConnectionList(ctx, tx, actor, m, true); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE connection_members SET list_revision=list_revision+1,listed_at=NULL WHERE connection_id=? AND member_id=?`, m.ConnectionID, actor)
		return err
	})
}

// ReplaceConnectionTools publishes a complete fetch, including an empty list.
// Each changed tool adopts the new list revision.
func (d *DB) ReplaceConnectionTools(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember, tools []domain.ConnectionTool) (domain.ConnectionMember, error) {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireConnectionList(ctx, tx, actor, m, true); err != nil {
			return err
		}
		return publishConnectionTools(ctx, tx, &m, tools)
	})
	if err != nil {
		return domain.ConnectionMember{}, fmt.Errorf("store: replace connection tools: %w", err)
	}
	return m, nil
}

func publishConnectionTools(ctx context.Context, tx *sql.Tx, m *domain.ConnectionMember, tools []domain.ConnectionTool) error {
	current, err := connectionTargets(ctx, tx, *m)
	if err != nil {
		return err
	}
	next := make(map[string]string, len(tools))
	for _, tool := range tools {
		if tool.Name == "" || !connectionDigest.MatchString(tool.Pin) || next[tool.Name] != "" {
			return connectionError("invalid")
		}
		next[tool.Name] = tool.Pin
	}
	for _, old := range current {
		if next[old.Name] == old.Pin {
			delete(next, old.Name)
			continue
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM connection_tools WHERE connection_id=? AND member_id=? AND name=?`, m.ConnectionID, m.MemberID, old.Name); err != nil {
			return err
		}
	}
	m.ListRevision++
	for name, pin := range next {
		if _, err = tx.ExecContext(ctx, `INSERT INTO connection_tools(connection_id,member_id,name,pin,tool_revision) VALUES (?,?,?,?,?)`,
			m.ConnectionID, m.MemberID, name, pin, m.ListRevision); err != nil {
			return err
		}
	}
	m.ListedAt = time.Now().UTC()
	_, err = tx.ExecContext(ctx, `UPDATE connection_members SET list_revision=?,listed_at=? WHERE connection_id=? AND member_id=?`, m.ListRevision, m.ListedAt.UnixNano(), m.ConnectionID, m.MemberID)
	return err
}

const connectionTargetSQL = `SELECT t.member_id,t.connection_id,m.generation,m.epoch,t.name,t.tool_revision,t.pin,
	COALESCE(r.review_revision,0),COALESCE(r.class,'write')
	FROM connection_tools t JOIN connection_members m USING(connection_id,member_id)
	LEFT JOIN connection_reviews r ON r.connection_id=t.connection_id AND r.generation=m.generation AND r.name=t.name AND r.pin=t.pin
	WHERE t.connection_id=? AND t.member_id=?`

func scanConnectionTarget(row interface{ Scan(...any) error }) (domain.ConnectionTarget, error) {
	var t domain.ConnectionTarget
	err := row.Scan(&t.MemberID, &t.ConnectionID, &t.Generation, &t.Epoch, &t.Name, &t.ToolRevision, &t.Pin, &t.ReviewRevision, &t.Class)
	return t, err
}

func connectionTargets(ctx context.Context, tx *sql.Tx, m domain.ConnectionMember) ([]domain.ConnectionTarget, error) {
	rows, err := tx.QueryContext(ctx, connectionTargetSQL+` ORDER BY t.name`, m.ConnectionID, m.MemberID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.ConnectionTarget
	for rows.Next() {
		t, e := scanConnectionTarget(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (d *DB) ListConnectionTools(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember) ([]domain.ConnectionTarget, error) {
	var out []domain.ConnectionTarget
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireConnectionList(ctx, tx, actor, m, false); err != nil {
			return err
		}
		var err error
		out, err = connectionTargets(ctx, tx, m)
		return err
	})
	return out, err
}

func matchConnectionTarget(ctx context.Context, tx *sql.Tx, actor domain.MemberID, m domain.ConnectionMember, want domain.ConnectionTarget) error {
	if err := requireConnectionList(ctx, tx, actor, m, false); err != nil {
		return err
	}
	got, err := scanConnectionTarget(tx.QueryRowContext(ctx, connectionTargetSQL+` AND t.name=?`, m.ConnectionID, actor, want.Name))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && got != want) {
		return connectionError("target_changed")
	}
	return err
}

// CheckConnectionTarget takes the member revision returned by the dispatch fetch.
func (d *DB) CheckConnectionTarget(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember, target domain.ConnectionTarget) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := matchConnectionTarget(ctx, tx, actor, m, target); err != nil {
			return err
		}
		if target.ReviewRevision == 0 {
			return connectionError("review_needed")
		}
		return nil
	})
}

func validConnectionDescriptor(descriptor []byte, pin string) bool {
	return len(descriptor) > 0 && len(descriptor) <= 1<<20 && fmt.Sprintf("%x", sha256.Sum256(descriptor)) == pin
}

func (d *DB) RequestConnectionReview(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember, target domain.ConnectionTarget, descriptor []byte, reviewers []domain.MemberID) (domain.ConnectionReviewRequest, error) {
	var r domain.ConnectionReviewRequest
	candidates, marshalErr := json.Marshal(reviewers)
	if marshalErr != nil {
		return r, marshalErr
	}
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := matchConnectionTarget(ctx, tx, actor, m, target); err != nil {
			return err
		}
		if !validConnectionDescriptor(descriptor, target.Pin) {
			return connectionError("invalid")
		}
		var off, eligible bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM assistant_settings WHERE member_id=? AND assistant_off=1), EXISTS (
			SELECT 1 FROM members m LEFT JOIN assistant_settings s ON s.member_id=m.id
			WHERE m.id IN (SELECT value FROM json_each(?))
			AND m.role='super_admin' AND m.pending=0 AND m.merged_into=''
			AND COALESCE(s.assistant_off,0)=0)`, actor, string(candidates)).Scan(&off, &eligible); err != nil {
			return err
		}
		if off {
			return connectionError("forbidden")
		}
		if !eligible {
			return connectionError("no_reviewer")
		}
		id, err := newID("review")
		if err != nil {
			return err
		}
		r = domain.ConnectionReviewRequest{ID: id, Target: target, Descriptor: descriptor, ExpiresAt: time.Now().UTC().Add(24 * time.Hour)}
		_, err = tx.ExecContext(ctx, `INSERT INTO connection_review_requests
			(id,connection_id,member_id,generation,epoch,name,tool_revision,pin,descriptor,expires_at)
			VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT(connection_id,member_id,name)
			DO UPDATE SET id=excluded.id,descriptor=excluded.descriptor,expires_at=excluded.expires_at`,
			id, target.ConnectionID, actor, target.Generation, target.Epoch, target.Name, target.ToolRevision, target.Pin, descriptor, r.ExpiresAt.UnixNano())
		if err != nil {
			return err
		}
		return connectionAudit(ctx, tx, actor, "request", id)
	})
	if err != nil {
		return domain.ConnectionReviewRequest{}, fmt.Errorf("store: request connection review: %w", err)
	}
	return r, nil
}

func (d *DB) WithdrawConnectionReview(ctx context.Context, actor domain.MemberID, requestID string) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := connectionActor(ctx, tx, actor, false); err != nil {
			return err
		}
		err := notFoundOnZeroRows(tx.ExecContext(ctx, `DELETE FROM connection_review_requests WHERE id=? AND member_id=?`, requestID, actor))
		if errors.Is(err, ErrNotFound) {
			return connectionError("request_changed")
		}
		if err != nil {
			return err
		}
		return connectionAudit(ctx, tx, actor, "withdraw", requestID)
	})
}

// ExpireConnectionReviewRequests returns the next deadline, or zero when idle.
func (d *DB) ExpireConnectionReviewRequests(ctx context.Context) (time.Time, error) {
	next := func() (time.Time, error) {
		var expiry int64
		err := d.db.QueryRowContext(ctx, `SELECT expires_at FROM connection_review_requests ORDER BY expires_at LIMIT 1`).Scan(&expiry)
		if errors.Is(err, sql.ErrNoRows) {
			return time.Time{}, nil
		}
		if err != nil {
			return time.Time{}, err
		}
		return decodeTime(expiry), nil
	}
	expiry, err := next()
	now := time.Now()
	if err != nil || expiry.IsZero() || expiry.After(now) {
		return expiry, err
	}
	if _, err := d.db.ExecContext(ctx, `DELETE FROM connection_review_requests WHERE expires_at<=?`, now.UnixNano()); err != nil {
		return time.Time{}, err
	}
	return next()
}

const connectionRequestSQL = `SELECT q.id,q.member_id,q.connection_id,q.generation,q.epoch,q.name,q.tool_revision,q.pin,
	COALESCE(r.review_revision,0),COALESCE(r.class,'write'),q.descriptor,q.expires_at
	FROM connection_review_requests q
	JOIN members a ON a.id=q.member_id AND a.pending=0 AND a.merged_into=''
	JOIN connections c ON c.id=q.connection_id AND c.generation=q.generation AND c.disabled=0
	JOIN connection_members m ON m.connection_id=q.connection_id AND m.member_id=q.member_id
		AND m.generation=q.generation AND m.epoch=q.epoch AND m.state='active'
	JOIN connection_tools t ON t.connection_id=q.connection_id AND t.member_id=q.member_id
		AND t.name=q.name AND t.tool_revision=q.tool_revision AND t.pin=q.pin
	LEFT JOIN connection_reviews r ON r.connection_id=q.connection_id AND r.generation=q.generation AND r.name=q.name AND r.pin=q.pin
	WHERE q.expires_at>?`

func scanConnectionRequest(row interface{ Scan(...any) error }) (domain.ConnectionReviewRequest, error) {
	var request domain.ConnectionReviewRequest
	var expires int64
	t := &request.Target
	err := row.Scan(&request.ID, &t.MemberID, &t.ConnectionID, &t.Generation, &t.Epoch, &t.Name, &t.ToolRevision, &t.Pin, &t.ReviewRevision, &t.Class, &request.Descriptor, &expires)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !validConnectionDescriptor(request.Descriptor, t.Pin)) {
		return domain.ConnectionReviewRequest{}, connectionError("request_changed")
	}
	request.ExpiresAt = decodeTime(expires)
	return request, err
}

func (d *DB) ListConnectionReviewRequests(ctx context.Context, actor domain.MemberID) ([]domain.ConnectionReviewRequest, error) {
	return d.connectionRequests(ctx, actor, true)
}

func (d *DB) ListOwnConnectionReviewRequests(ctx context.Context, actor domain.MemberID) ([]domain.ConnectionReviewRequest, error) {
	return d.connectionRequests(ctx, actor, false)
}

func (d *DB) connectionRequests(ctx context.Context, actor domain.MemberID, admin bool) ([]domain.ConnectionReviewRequest, error) {
	var out []domain.ConnectionReviewRequest
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := connectionActor(ctx, tx, actor, admin); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, connectionRequestSQL+` AND (CASE WHEN ? THEN m.listed_at IS NOT NULL ELSE q.member_id=? END) ORDER BY q.expires_at,q.id`, time.Now().UnixNano(), admin, actor)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r, e := scanConnectionRequest(rows)
			if e != nil {
				return e
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list connection review requests: %w", err)
	}
	return out, nil
}

// ReviewConnectionTool requires either the reviewer's freshly listed target
// or the exact target of an unexpired request the member still shares.
func (d *DB) ReviewConnectionTool(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember, target domain.ConnectionTarget, requestID, class string) (domain.ConnectionTarget, error) {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		if err := connectionActor(ctx, tx, actor, true); err != nil {
			return err
		}
		if class != "read" && class != "write" {
			return connectionError("invalid")
		}
		if requestID == "" {
			if err := matchConnectionTarget(ctx, tx, actor, m, target); err != nil {
				return err
			}
		} else {
			r, err := scanConnectionRequest(tx.QueryRowContext(ctx, connectionRequestSQL+` AND m.listed_at IS NOT NULL AND q.id=?`, time.Now().UnixNano(), requestID))
			if err != nil {
				return err
			}
			if r.Target != target {
				return connectionError("request_changed")
			}
		}
		target.ReviewRevision++
		target.Class = class
		_, err := tx.ExecContext(ctx, `INSERT INTO connection_reviews
			(connection_id,name,pin,generation,review_revision,class,reviewed_by,reviewed_at) VALUES (?,?,?,?,?,?,?,?)
			ON CONFLICT(connection_id,name,pin) DO UPDATE SET review_revision=excluded.review_revision,
				class=excluded.class,reviewed_by=excluded.reviewed_by,reviewed_at=excluded.reviewed_at`,
			target.ConnectionID, target.Name, target.Pin, target.Generation, target.ReviewRevision, class, actor, time.Now().UnixNano())
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM connection_review_requests WHERE connection_id=? AND name=? AND pin=?`, target.ConnectionID, target.Name, target.Pin); err != nil {
			return err
		}
		key := fmt.Sprintf("%s/%d/%s/%d", target.ConnectionID, target.Generation, target.Pin, target.ReviewRevision)
		return connectionAudit(ctx, tx, actor, "review."+class, key)
	})
	if err != nil {
		return domain.ConnectionTarget{}, fmt.Errorf("store: review connection tool: %w", err)
	}
	return target, nil
}
