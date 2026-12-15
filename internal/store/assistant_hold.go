package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// AuditAssistantResume is the method of the security audit entry a lifted
// hold writes.
const AuditAssistantResume = "assistant.resume"

// AssistantHold is what a member's hold keeps from passing, read in one
// transaction. Turning the Assistant off writes the hold; only a resume
// carrying the digest of this list lifts it.
type AssistantHold struct {
	// Since is when the hold was written; zero when nothing is held.
	Since time.Time
	// Generation is raised by every hold write.
	Generation  int
	AutoApprove bool
	Rules       []AssistantRule
	// Grants are the member's grants, neither revoked nor expired, that
	// hold a capability beyond observe.
	Grants []HeldGrant
	// Paused means the member's own Pause stops their grants.
	Paused bool
}

// HeldGrant is a grant, its workspace's name and the version of its
// workspace's ceiling.
type HeldGrant struct {
	Grant          *Grant
	WorkspaceName  string
	CeilingVersion int
}

// Held reports whether the hold stands.
func (h AssistantHold) Held() bool { return !h.Since.IsZero() }

// Digest is the sha256 of the hold generation, then one sorted line per
// item: its kind, id and version, a grant's with its ceiling's version.
func (h AssistantHold) Digest() string {
	var lines []string
	if h.AutoApprove {
		lines = append(lines, "auto_approve,auto_approve")
	}
	if h.Paused {
		lines = append(lines, "pause,pause")
	}
	for _, r := range h.Rules {
		lines = append(lines, "rule,"+r.ID)
	}
	for _, g := range h.Grants {
		lines = append(lines, fmt.Sprintf("grant,%s,%d,%d", g.Grant.ID, g.Grant.Version, g.CeilingVersion))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strconv.Itoa(h.Generation) + "\n" + strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// AssistantHoldStore keeps the hold turning the Assistant off writes.
// PutAssistantSettings writes it when it stores the switch off.
type AssistantHoldStore interface {
	// AssistantHold reads member's hold and what it keeps from passing.
	AssistantHold(ctx context.Context, member domain.MemberID) (AssistantHold, error)
	// AssistantHeld reports whether member's hold stands.
	AssistantHeld(ctx context.Context, member domain.MemberID) (bool, error)
	// ResumeAssistantHold lifts member's hold when digest equals the
	// digest of the hold read in the same write transaction, and records
	// a security audit entry. It returns the hold it read; with nothing
	// held it reports false, and with another digest it reports
	// ErrConflict and keeps the hold.
	ResumeAssistantHold(ctx context.Context, member domain.MemberID, digest string, w GrantWriter) (AssistantHold, bool, error)
}

var _ AssistantHoldStore = (*DB)(nil)

func (d *DB) AssistantHold(ctx context.Context, member domain.MemberID) (AssistantHold, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AssistantHold{}, fmt.Errorf("store: begin read assistant hold: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	h, err := readAssistantHold(ctx, tx, member, time.Now())
	if err != nil {
		return AssistantHold{}, fmt.Errorf("store: read assistant hold: %w", err)
	}
	return h, nil
}

func (d *DB) AssistantHeld(ctx context.Context, member domain.MemberID) (bool, error) {
	var held bool
	err := d.db.QueryRowContext(ctx, `SELECT held_since IS NOT NULL FROM assistant_settings WHERE member_id = ?`, member).Scan(&held)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("store: read assistant hold: %w", err)
	}
	return held, nil
}

func (d *DB) ResumeAssistantHold(ctx context.Context, member domain.MemberID, digest string, w GrantWriter) (AssistantHold, bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: begin resume assistant hold: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	h, err := readAssistantHold(ctx, tx, member, time.Now())
	if err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	if !h.Held() {
		return h, false, nil
	}
	if h.Digest() != digest {
		return h, false, fmt.Errorf("store: resume assistant hold: %w", ErrConflict)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_settings SET held_since = NULL WHERE member_id = ?`, member); err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	if err = addAudit(ctx, tx, grantAudit(w, AuditAssistantResume, "", string(member), "", 0)); err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	return h, true, nil
}

func readAssistantHold(ctx context.Context, q querier, member domain.MemberID, now time.Time) (AssistantHold, error) {
	var h AssistantHold
	var since sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT held_since, hold_generation, auto_approve FROM assistant_settings WHERE member_id = ?`, member).
		Scan(&since, &h.Generation, &h.AutoApprove)
	if errors.Is(err, sql.ErrNoRows) {
		return AssistantHold{}, nil
	}
	if err != nil {
		return AssistantHold{}, err
	}
	if since.Valid {
		h.Since = time.Unix(since.Int64, 0).UTC()
	}
	if h.Rules, err = heldRules(ctx, q, member); err != nil {
		return AssistantHold{}, err
	}
	if h.Grants, err = heldGrants(ctx, q, member, now); err != nil {
		return AssistantHold{}, err
	}
	pause, err := getPause(ctx, q, member)
	h.Paused = pause != nil
	return h, err
}

func heldRules(ctx context.Context, q querier, member domain.MemberID) ([]AssistantRule, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+assistantRuleColumns+` FROM assistant_rules WHERE member_id = ? ORDER BY created_at, rowid`, member)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AssistantRule
	for rows.Next() {
		r, err := scanAssistantRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func heldGrants(ctx context.Context, q querier, member domain.MemberID, now time.Time) ([]HeldGrant, error) {
	workspaces, err := grantWorkspaces(ctx, q, member)
	if err != nil {
		return nil, err
	}
	var out []HeldGrant
	for _, ws := range workspaces {
		g, err := getGrant(ctx, q, member, ws.id)
		if err != nil {
			return nil, err
		}
		if g.Revoked || g.ExpiresAt != nil && !g.ExpiresAt.After(now) ||
			!slices.ContainsFunc(g.Capabilities, func(c GrantCapability) bool { return c != CapObserve }) {
			continue
		}
		c, err := getCeiling(ctx, q, ws.id)
		if err != nil {
			return nil, err
		}
		out = append(out, HeldGrant{Grant: g, WorkspaceName: ws.name, CeilingVersion: c.Version})
	}
	return out, nil
}

type grantWorkspace struct {
	id   domain.WorkspaceID
	name string
}

func grantWorkspaces(ctx context.Context, q querier, member domain.MemberID) ([]grantWorkspace, error) {
	rows, err := q.QueryContext(ctx, `SELECT g.workspace_id, w.name FROM delegate_grants g JOIN workspaces w ON w.id = g.workspace_id
		WHERE g.member_id = ? AND g.delegate_kind = ? ORDER BY w.name, g.workspace_id`, member, DelegateAssistant)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []grantWorkspace
	for rows.Next() {
		var ws grantWorkspace
		if err := rows.Scan(&ws.id, &ws.name); err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}
