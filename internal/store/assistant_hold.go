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

// ErrAssistantOff refuses a resume while the member has the Assistant off.
var ErrAssistantOff = errors.New("store: the assistant is off")

// AssistantHold is what a member's hold keeps from passing, read in one
// transaction. Turning the Assistant off writes the hold; only a resume
// carrying the digest of this list lifts it, or turning it on while the
// hold keeps nothing.
type AssistantHold struct {
	Member domain.MemberID
	// Since is when the hold was written; zero when nothing is held.
	Since time.Time
	// Generation is raised by every hold write.
	Generation  int
	AutoApprove bool
	Rules       []AssistantRule
	// Grants are every grant of the member, revoked, expired or observe
	// only as well: a revoked grant stops the rules of its workspace.
	Grants []HeldGrant
	// Paused means the member's own Pause stops their grants.
	Paused bool
}

// HeldGrant is a grant and, when the member still reaches its workspace,
// the workspace's name and ceiling version. Of a workspace the member no
// longer reaches only the grant itself is read.
type HeldGrant struct {
	Grant          *Grant
	Reached        bool
	WorkspaceName  string
	CeilingVersion int
}

// Held reports whether the hold stands.
func (h AssistantHold) Held() bool { return !h.Since.IsZero() }

// keeps reports whether the hold keeps anything: a rule, a grant or
// auto-approval.
func (h AssistantHold) keeps() bool {
	return h.AutoApprove || len(h.Rules) > 0 || len(h.Grants) > 0
}

// Digest is the sha256 of the member, the hold generation, then one sorted
// line per item: its kind, id and version, a grant's with its ceiling's
// version or, out of reach, without it.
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
		if g.Reached {
			lines = append(lines, fmt.Sprintf("grant,%s,%d,%d", g.Grant.ID, g.Grant.Version, g.CeilingVersion))
		} else {
			lines = append(lines, fmt.Sprintf("grant,%s,%d,unreached", g.Grant.ID, g.Grant.Version))
		}
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(string(h.Member) + "\n" + strconv.Itoa(h.Generation) + "\n" + strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// AssistantHoldStore keeps the hold turning the Assistant off writes.
// PutAssistantSettings writes it when it stores the switch off, and lifts
// a hold that keeps nothing when it stores the switch on.
type AssistantHoldStore interface {
	// AssistantHold reads member's hold and what it keeps from passing;
	// reach lists the workspaces the member reaches now.
	AssistantHold(ctx context.Context, member domain.MemberID, reach []domain.WorkspaceID) (AssistantHold, error)
	// AssistantHeld reports whether member's hold stands.
	AssistantHeld(ctx context.Context, member domain.MemberID) (bool, error)
	// ResumeAssistantHold lifts member's hold when digest equals the
	// digest of the hold read, with reach, in the same write transaction,
	// and records a security audit entry. It returns the hold it read;
	// with the Assistant off it reports ErrAssistantOff and reads nothing,
	// with nothing held it reports false, and with another digest it
	// reports ErrConflict and keeps the hold.
	ResumeAssistantHold(ctx context.Context, member domain.MemberID, digest string, reach []domain.WorkspaceID, w GrantWriter) (AssistantHold, bool, error)
}

var _ AssistantHoldStore = (*DB)(nil)

func (d *DB) AssistantHold(ctx context.Context, member domain.MemberID, reach []domain.WorkspaceID) (AssistantHold, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AssistantHold{}, fmt.Errorf("store: begin read assistant hold: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	h, err := readAssistantHold(ctx, tx, member, reach)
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

func (d *DB) ResumeAssistantHold(ctx context.Context, member domain.MemberID, digest string, reach []domain.WorkspaceID, w GrantWriter) (AssistantHold, bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: begin resume assistant hold: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var off bool
	err = tx.QueryRowContext(ctx, `SELECT assistant_off FROM assistant_settings WHERE member_id = ?`, member).Scan(&off)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	if off {
		return AssistantHold{}, false, ErrAssistantOff
	}
	h, err := readAssistantHold(ctx, tx, member, reach)
	if err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	if !h.Held() {
		return h, false, nil
	}
	if h.Digest() != digest {
		return h, false, fmt.Errorf("store: resume assistant hold: %w", ErrConflict)
	}
	if err = liftAssistantHold(ctx, tx, member, w); err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return AssistantHold{}, false, fmt.Errorf("store: resume assistant hold: %w", err)
	}
	return h, true, nil
}

func liftAssistantHold(ctx context.Context, tx *sql.Tx, member domain.MemberID, w GrantWriter) error {
	if _, err := tx.ExecContext(ctx, `UPDATE assistant_settings SET held_since = NULL WHERE member_id = ?`, member); err != nil {
		return err
	}
	return addAudit(ctx, tx, grantAudit(w, AuditAssistantResume, "", string(member), "", 0))
}

// liftEmptyAssistantHold lifts member's hold inside tx when it keeps
// nothing. The audit entry names the member and no door: storing the
// switch on lifted it.
func liftEmptyAssistantHold(ctx context.Context, tx *sql.Tx, member domain.MemberID) error {
	h, err := readAssistantHold(ctx, tx, member, nil)
	if err != nil || !h.Held() || h.keeps() {
		return err
	}
	return liftAssistantHold(ctx, tx, member, GrantWriter{By: member})
}

// readAssistantHold reads member's hold. A nil reach reads every grant's
// workspace as reached.
func readAssistantHold(ctx context.Context, q querier, member domain.MemberID, reach []domain.WorkspaceID) (AssistantHold, error) {
	h := AssistantHold{Member: member}
	var since sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT held_since, hold_generation, auto_approve FROM assistant_settings WHERE member_id = ?`, member).
		Scan(&since, &h.Generation, &h.AutoApprove)
	if errors.Is(err, sql.ErrNoRows) {
		return AssistantHold{Member: member}, nil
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
	if h.Grants, err = heldGrants(ctx, q, member, reach); err != nil {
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

func heldGrants(ctx context.Context, q querier, member domain.MemberID, reach []domain.WorkspaceID) ([]HeldGrant, error) {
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
		hg := HeldGrant{Grant: g, Reached: reach == nil || slices.Contains(reach, ws.id)}
		if hg.Reached {
			c, err := getCeiling(ctx, q, ws.id)
			if err != nil {
				return nil, err
			}
			hg.WorkspaceName, hg.CeilingVersion = ws.name, c.Version
		}
		out = append(out, hg)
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
