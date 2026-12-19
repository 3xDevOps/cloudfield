package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// auditKeep is how many call entries, and separately how many security
// entries, the store keeps per member; adding one drops that member's
// oldest of its kind beyond it, so no member's calls evict another's and
// no flood of calls evicts a security change. A var so tests can flood
// past it quickly.
var auditKeep = 10_000

// The via and method of the entry recording a connector's deletion along
// with its member or its device, which the deletion's transaction writes.
const (
	AuditViaConnector     = "connector"
	AuditConnectorRemoved = "connector.removed"
)

// AuditEntry is one durable record of who changed what and how. Via is
// how the call arrived (dashboard, cli, connector or assistant);
// ConnectorID and Client name the connector of a connector call or of
// an event that befell a connector; a sign-ins export from the CLI keeps
// the client's release in Client. Target is the run, connector,
// member, device, Slack user or merge proposal the call acted on. Code
// is 0 for a call that succeeded and its protocol error code otherwise.
// Security marks a connector, account-share, member or Slack link change
// that took effect, whatever Code says; such entries are kept apart from
// the rest. Entries never hold tokens, message bodies or other params.
type AuditEntry struct {
	Seq         int64
	At          time.Time
	Member      domain.MemberID
	Via         string
	ConnectorID string
	Client      string
	Method      string
	WorkspaceID string
	Target      string
	Code        int
	Security    bool
	// Origin, NeedKey and Approval (grant, rule, auto or card) say where a
	// delegate's call came from, the need it answered and what let it
	// pass; GrantID and GrantVersion name the grant version it passed
	// under or a grant change wrote, CardID the card a person decided.
	Origin       string
	NeedKey      string
	Approval     string
	GrantID      string
	GrantVersion int
	CardID       string
	// Pending marks an entry written before its call ran, whose outcome
	// FinishAudit has not recorded yet.
	Pending bool
}

// AuditQuery selects audit entries, newest first: Member's alone unless
// empty, ConnectorID's calls and its revocation alone unless empty,
// Method's alone unless empty, the security entries alone when Security
// is set, and only those before seq Before unless it is 0.
// AuditQuery selects audit entries. A set Member keeps that member's
// entries and those in Workspaces.
type AuditQuery struct {
	Member      domain.MemberID
	Workspaces  []domain.WorkspaceID
	ConnectorID string
	Method      string
	Security    bool
	Before      int64
	Limit       int
	// QuestionMethods, with Reach set, keep another member's entry of one
	// of those methods only when the question it names belongs to a session
	// that still exists and whose every workspace is in Reach. A nil Reach
	// keeps them all.
	QuestionMethods []string
	Reach           []domain.WorkspaceID
}

type AuditStore interface {
	AddAudit(ctx context.Context, e *AuditEntry) error
	// FinishAudit records the outcome of the pending entry seq: e's
	// fields, with Pending cleared.
	FinishAudit(ctx context.Context, seq int64, e *AuditEntry) error
	ListAudit(ctx context.Context, q AuditQuery) ([]*AuditEntry, error)
}

var _ AuditStore = (*DB)(nil)

func (d *DB) AddAudit(ctx context.Context, e *AuditEntry) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin add audit: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err = addAudit(ctx, tx, e); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit add audit: %w", err)
	}
	return nil
}

func (d *DB) FinishAudit(ctx context.Context, seq int64, e *AuditEntry) error {
	res, err := d.db.ExecContext(ctx, `UPDATE audit SET workspace_id = ?, target = ?, code = ?, security = ?,
		origin = ?, need_key = ?, approval = ?, grant_id = ?, grant_version = ?, card_id = ?, pending = 0
		WHERE seq = ? AND pending = 1`,
		e.WorkspaceID, e.Target, e.Code, e.Security, e.Origin, e.NeedKey, e.Approval, e.GrantID, e.GrantVersion, e.CardID, seq)
	if err != nil {
		return fmt.Errorf("store: finish audit %d: %w", seq, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("store: finish audit %d: no pending entry (%d rows, %v)", seq, n, err)
	}
	return nil
}

func addAudit(ctx context.Context, q execer, e *AuditEntry) error {
	at, err := encodeTime(e.At)
	if err != nil {
		return fmt.Errorf("store: add audit: %w", err)
	}
	res, err := q.ExecContext(ctx, `INSERT INTO audit (ts, member_id, via, connector_id, client, method, workspace_id, target, code, security,
		origin, need_key, approval, grant_id, grant_version, card_id, pending)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		at, e.Member, e.Via, e.ConnectorID, e.Client, e.Method, e.WorkspaceID, e.Target, e.Code, e.Security,
		e.Origin, e.NeedKey, e.Approval, e.GrantID, e.GrantVersion, e.CardID, e.Pending)
	if err != nil {
		return fmt.Errorf("store: add audit: %w", err)
	}
	if e.Seq, err = res.LastInsertId(); err != nil {
		return fmt.Errorf("store: add audit: %w", err)
	}
	return trimAudit(ctx, q, e)
}

func trimAudit(ctx context.Context, q execer, e *AuditEntry) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM audit WHERE member_id = ? AND security = ? AND seq <= (
		SELECT seq FROM audit WHERE member_id = ? AND security = ? ORDER BY seq DESC LIMIT 1 OFFSET ?)`,
		e.Member, e.Security, e.Member, e.Security, auditKeep); err != nil {
		return fmt.Errorf("store: trim audit: %w", err)
	}
	return nil
}

// removeConnectors deletes the connectors where selects and records each
// deletion in tx, so none created concurrently goes unrecorded.
func removeConnectors(ctx context.Context, tx *sql.Tx, where string, args ...any) error {
	rows, err := tx.QueryContext(ctx, `DELETE FROM connectors WHERE `+where+` RETURNING id, member_id, client_name`, args...)
	if err != nil {
		return fmt.Errorf("store: remove connectors: %w", err)
	}
	var removed []*AuditEntry
	for rows.Next() {
		e := &AuditEntry{At: time.Now(), Via: AuditViaConnector, Method: AuditConnectorRemoved, Security: true}
		if err = rows.Scan(&e.ConnectorID, &e.Member, &e.Client); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: remove connectors: %w", err)
		}
		e.Target = e.ConnectorID
		removed = append(removed, e)
	}
	if err = rows.Close(); err != nil {
		return fmt.Errorf("store: remove connectors: %w", err)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("store: remove connectors: %w", err)
	}
	for _, e := range removed {
		if err = addAudit(ctx, tx, e); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) ListAudit(ctx context.Context, q AuditQuery) ([]*AuditEntry, error) {
	query, args := `SELECT seq, ts, member_id, via, connector_id, client, method, workspace_id, target, code, security,
		origin, need_key, approval, grant_id, grant_version, card_id, pending FROM audit WHERE 1 = 1`, []any{}
	if q.Member != "" {
		query += ` AND (member_id = ?` + strings.Repeat(` OR workspace_id = ?`, len(q.Workspaces)) + `)`
		args = append(args, q.Member)
		for _, ws := range q.Workspaces {
			args = append(args, ws)
		}
	}
	if q.ConnectorID != "" {
		query += ` AND (connector_id = ? OR (method = 'connector.revoke' AND target = ?))`
		args = append(args, q.ConnectorID, q.ConnectorID)
	}
	if q.Method != "" {
		query += ` AND method = ?`
		args = append(args, q.Method)
	}
	if q.Security {
		query += ` AND security = 1`
	}
	if q.Before > 0 {
		query += ` AND seq < ?`
		args = append(args, q.Before)
	}
	if q.Reach != nil && len(q.QuestionMethods) > 0 {
		reach, err := reachArgs(q.Reach)
		if err != nil {
			return nil, fmt.Errorf("store: list audit: %w", err)
		}
		query += ` AND (method NOT IN (?` + strings.Repeat(`, ?`, len(q.QuestionMethods)-1) + `) OR member_id = ? OR EXISTS (
			SELECT 1 FROM questions qq JOIN visible_runs r ON r.id = qq.run_id WHERE qq.id = audit.target AND ` + runReached + `))`
		for _, m := range q.QuestionMethods {
			args = append(args, m)
		}
		args = append(args, q.Member)
		args = append(args, reach...)
	}
	rows, err := d.db.QueryContext(ctx, query+` ORDER BY seq DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []*AuditEntry
	for rows.Next() {
		var (
			e  AuditEntry
			at int64
		)
		if err := rows.Scan(&e.Seq, &at, &e.Member, &e.Via, &e.ConnectorID, &e.Client, &e.Method, &e.WorkspaceID, &e.Target, &e.Code, &e.Security,
			&e.Origin, &e.NeedKey, &e.Approval, &e.GrantID, &e.GrantVersion, &e.CardID, &e.Pending); err != nil {
			return nil, fmt.Errorf("store: scan audit: %w", err)
		}
		e.At = decodeTime(at)
		out = append(out, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	return out, nil
}
