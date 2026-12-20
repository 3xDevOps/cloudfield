package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// GrantCapability is one thing a grant lets a delegate do without asking.
type GrantCapability string

// The capabilities, as docs/plans/2026-12-04-assistant-liaison.md names
// them. The restricted list is never a capability.
const (
	CapObserve            GrantCapability = "observe"
	CapAnswerQuestions    GrantCapability = "answer.questions"
	CapAnswerPermissions  GrantCapability = "answer.permissions"
	CapActMessage         GrantCapability = "act.message"
	CapActLaunch          GrantCapability = "act.launch"
	CapActSteer           GrantCapability = "act.steer"
	CapActClose           GrantCapability = "act.close"
	CapActPRCreate        GrantCapability = "act.pr_create"
	CapMergeWhen          GrantCapability = "merge.when"
	CapDirectiveBroadcast GrantCapability = "directive.broadcast"
)

// GrantCapabilities lists every capability; the migration's CHECK lists
// the same names.
var GrantCapabilities = []GrantCapability{
	CapObserve, CapAnswerQuestions, CapAnswerPermissions,
	CapActMessage, CapActLaunch, CapActSteer, CapActClose, CapActPRCreate,
	CapMergeWhen, CapDirectiveBroadcast,
}

// DefaultCeiling is a workspace's ceiling until an admin sets one: every
// capability but the conditional merge and broadcast (decision D5).
func DefaultCeiling() []GrantCapability {
	return slices.DeleteFunc(slices.Clone(GrantCapabilities), func(c GrantCapability) bool {
		return c == CapMergeWhen || c == CapDirectiveBroadcast
	})
}

// DelegateAssistant is the member's Assistant, the one delegate kind a
// grant names so far.
const DelegateAssistant = "assistant"

// The methods of the security audit entries the grant store writes.
const (
	AuditGrantSet    = "grant.set"
	AuditGrantRevoke = "grant.revoke"
	AuditCeilingSet  = "grant.ceiling.set"
	AuditGrantPause  = "grant.pause"
	AuditGrantResume = "grant.resume"
)

// The audit approvals of a call a grant passed and of a card a person
// decided, or a call run from it.
const (
	ApprovalGrant = "grant"
	ApprovalCard  = "card"
)

// ErrUnknownCapability refuses a capability name GrantCapabilities lacks.
var ErrUnknownCapability = errors.New("store: unknown grant capability")

// GrantWriter is who made a change and how: By the member, Via the door
// (dashboard, cli, connector or assistant), Device the device it came
// from, Card the card a person decided, if any.
type GrantWriter struct {
	By     domain.MemberID
	Via    string
	Device string
	Card   string
}

// Grant is the current version of what Member lets their Assistant do in
// Workspace. A revoked grant has no capabilities. Level is the level that
// wrote the version, at its LevelVersion, and empty for a grant set by
// capabilities; RuleID is the rule that wrote it, if any.
type Grant struct {
	ID            string
	Member        domain.MemberID
	Workspace     domain.WorkspaceID
	Version       int
	Capabilities  []GrantCapability
	ExpiresAt     *time.Time
	Revoked       bool
	Level         Level
	LevelVersion  int
	RuleID        string
	WrittenBy     domain.MemberID
	WrittenVia    string
	WrittenDevice string
	FromCard      string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// GrantChange sets a grant's capabilities and expiry. BaseVersion is the
// version the writer saw, 0 when there was no grant; any other current
// version refuses the change with ErrConflict.
type GrantChange struct {
	Member       domain.MemberID
	Workspace    domain.WorkspaceID
	Capabilities []GrantCapability
	ExpiresAt    *time.Time
	BaseVersion  int
	Writer       GrantWriter
}

// Ceiling is the most any grant in Workspace can reach. Version 0 is the
// default ceiling, which no admin has changed. Level is the level the
// version was written from, empty for one set by capabilities.
type Ceiling struct {
	Workspace     domain.WorkspaceID
	Version       int
	Capabilities  []GrantCapability
	Level         Level
	WrittenBy     domain.MemberID
	WrittenVia    string
	WrittenDevice string
	UpdatedAt     time.Time
}

// Pause stops every grant of Member until they resume.
type Pause struct {
	Member   domain.MemberID
	PausedAt time.Time
	PausedBy domain.MemberID
	Via      string
	Device   string
}

// Authority is member's grant in a workspace, nil when there is none, the
// Pauses of the workspace's and the server's Assistants and, with a grant,
// the workspace's ceiling and the member's Pause (each Pause nil when not
// paused), read together. StepsOn is the steps switched on as it was read.
type Authority struct {
	Grant          *Grant
	Ceiling        *Ceiling
	Pause          *Pause
	WorkspacePause *ScopedPause
	ServerPause    *ScopedPause
	StepsOn        []int
}

// DelegateGrantStore keeps grants, ceilings and Pause. Every change is
// recorded in the same transaction as a security audit entry.
type DelegateGrantStore interface {
	// GetGrant returns member's grant in workspace, ErrNotFound if none.
	GetGrant(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*Grant, error)
	// SetGrant writes the change as the grant's next version, creating
	// the grant at version 1.
	SetGrant(ctx context.Context, c GrantChange) (*Grant, error)
	// RevokeGrant writes a revoked version with no capabilities. A grant
	// already revoked is returned as it is; none is ErrNotFound.
	RevokeGrant(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, w GrantWriter) (*Grant, error)
	// GetCeiling returns workspace's ceiling.
	GetCeiling(ctx context.Context, workspace domain.WorkspaceID) (*Ceiling, error)
	// SetCeiling writes workspace's next ceiling version. baseVersion is
	// the version the writer saw (ErrConflict otherwise).
	SetCeiling(ctx context.Context, workspace domain.WorkspaceID, caps []GrantCapability, baseVersion int, w GrantWriter) (*Ceiling, error)
	// GetPause returns member's Pause, nil when not paused.
	GetPause(ctx context.Context, member domain.MemberID) (*Pause, error)
	// PauseDelegates pauses member's grants; a member already paused
	// keeps the first Pause.
	PauseDelegates(ctx context.Context, member domain.MemberID, w GrantWriter) (*Pause, error)
	// ResumeDelegates ends member's Pause and reports whether there was one.
	ResumeDelegates(ctx context.Context, member domain.MemberID, w GrantWriter) (bool, error)
	// DelegateAuthority reads what member's delegate may do in workspace,
	// ErrNotFound for a workspace that does not exist.
	DelegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*Authority, error)
	// DelegateEngaged reports whether member has a grant in any workspace,
	// revoked or not, or a Pause: whether grants decide anything for them.
	DelegateEngaged(ctx context.Context, member domain.MemberID) (bool, error)
	// DelegateEngagedMembers lists every member DelegateEngaged holds for.
	DelegateEngagedMembers(ctx context.Context) ([]domain.MemberID, error)

	StepsOn() []int
	SaveLevel(ctx context.Context, c LevelChange) (*MemberLevel, error)
	MemberLevel(ctx context.Context, member domain.MemberID) (*MemberLevel, error)
	LevelHistory(ctx context.Context, member domain.MemberID, before string, limit int) ([]LevelChangeRow, string, error)
	LevelCaps(ctx context.Context, member domain.MemberID) ([]WorkspaceCap, error)
	SetCeilingLevel(ctx context.Context, ws domain.WorkspaceID, l Level, baseVersion int, w GrantWriter) (*Ceiling, error)
	PauseScope(ctx context.Context, scope string, w GrantWriter) (*ScopedPause, error)
	ResumeScope(ctx context.Context, scope string, w GrantWriter) (bool, error)
	GetScopePause(ctx context.Context, scope string) (*ScopedPause, error)
}

var _ DelegateGrantStore = (*DB)(nil)

// normalizeCapabilities refuses unknown names and returns caps sorted and
// without duplicates.
func normalizeCapabilities(caps []GrantCapability) ([]GrantCapability, error) {
	out := slices.Clone(caps)
	for _, c := range out {
		if !slices.Contains(GrantCapabilities, c) {
			return nil, fmt.Errorf("%w %q", ErrUnknownCapability, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (d *DB) GetGrant(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*Grant, error) {
	g, err := getGrant(ctx, d.db, member, workspace)
	if err != nil {
		return nil, fmt.Errorf("store: get grant: %w", err)
	}
	return g, nil
}

type querier interface {
	queryRower
	queryer
}

func getGrant(ctx context.Context, q querier, member domain.MemberID, workspace domain.WorkspaceID) (*Grant, error) {
	g := &Grant{Member: member, Workspace: workspace}
	var created, updated int64
	var expires *int64
	err := q.QueryRowContext(ctx, `SELECT g.id, g.version, g.created_at, v.revoked, v.expires_at, v.level, v.level_version, v.rule_id,
		v.written_by, v.written_via, v.written_device, v.from_card, v.created_at
		FROM delegate_grants g JOIN delegate_grant_versions v ON v.grant_id = g.id AND v.version = g.version
		WHERE g.member_id = ? AND g.workspace_id = ? AND g.delegate_kind = ?`, member, workspace, DelegateAssistant).Scan(
		&g.ID, &g.Version, &created, &g.Revoked, &expires, &g.Level, &g.LevelVersion, &g.RuleID,
		&g.WrittenBy, &g.WrittenVia, &g.WrittenDevice, &g.FromCard, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	g.CreatedAt, g.UpdatedAt, g.ExpiresAt = decodeTime(created), decodeTime(updated), decodeTimePtr(expires)
	g.Capabilities, err = readCapabilities(ctx, q, `SELECT capability FROM delegate_grant_capabilities
		WHERE grant_id = ? AND version = ? ORDER BY capability`, g.ID, g.Version)
	return g, err
}

func readCapabilities(ctx context.Context, q querier, query string, args ...any) ([]GrantCapability, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	caps := []GrantCapability{}
	for rows.Next() {
		var c GrantCapability
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		caps = append(caps, c)
	}
	return caps, rows.Err()
}

func (d *DB) SetGrant(ctx context.Context, c GrantChange) (*Grant, error) {
	caps, err := normalizeCapabilities(c.Capabilities)
	if err != nil {
		return nil, fmt.Errorf("store: set grant: %w", err)
	}
	if len(caps) == 0 {
		return nil, errors.New("store: set grant: a grant needs a capability; revoke it instead")
	}
	g, err := d.writeGrant(ctx, c.Member, c.Workspace, &c.BaseVersion, caps, c.ExpiresAt, false, c.Writer)
	if err != nil {
		return nil, fmt.Errorf("store: set grant: %w", err)
	}
	return g, nil
}

func (d *DB) RevokeGrant(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, w GrantWriter) (*Grant, error) {
	g, err := d.writeGrant(ctx, member, workspace, nil, nil, nil, true, w)
	if err != nil {
		return nil, fmt.Errorf("store: revoke grant: %w", err)
	}
	return g, nil
}

func (d *DB) writeGrant(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, base *int,
	caps []GrantCapability, expires *time.Time, revoke bool, w GrantWriter) (*Grant, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := writeGrantTx(ctx, tx, member, workspace, base, caps, expires, revoke, grantLevel{}, w)
	if err != nil {
		return nil, err
	}
	return g, tx.Commit()
}

// grantLevel is the level, at its version, and the widening rule that
// write a grant version.
type grantLevel struct {
	level   Level
	version int
	rule    string
}

// writeGrantTx appends the grant's next version and its audit entry. A nil
// base skips the version check; revoke is never refused for one. Only a
// level writes a version that holds no capability and is not revoked.
func writeGrantTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, workspace domain.WorkspaceID, base *int,
	caps []GrantCapability, expires *time.Time, revoke bool, lv grantLevel, w GrantWriter) (*Grant, error) {
	if !revoke && len(caps) == 0 && lv.level == "" {
		return nil, errors.New("a grant needs a capability; revoke it instead")
	}
	now, err := encodeTime(time.Now())
	if err != nil {
		return nil, err
	}
	exp, err := encodeTimePtr(expires)
	if err != nil {
		return nil, err
	}
	cur, err := getGrant(ctx, tx, member, workspace)
	switch {
	case errors.Is(err, ErrNotFound) && !revoke:
	case err != nil:
		return nil, err
	case revoke && cur.Revoked:
		return cur, nil
	}
	version, id := 1, ""
	if cur != nil {
		version, id = cur.Version+1, cur.ID
	}
	if base != nil && *base != version-1 {
		return nil, fmt.Errorf("%w: the grant is at version %d, not %d", ErrConflict, version-1, *base)
	}
	if cur == nil {
		if id, err = newID("grant"); err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO delegate_grants (id, member_id, workspace_id, delegate_kind, version, created_at)
			VALUES (?, ?, ?, ?, 1, ?)`, id, member, workspace, DelegateAssistant, now)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE delegate_grants SET version = ? WHERE id = ?`, version, id)
	}
	if err != nil {
		return nil, mapConstraint(err, ErrNotFound)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO delegate_grant_versions (grant_id, version, revoked, expires_at, level,
		level_version, rule_id, written_by, written_via, written_device, from_card, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, version, revoke, exp, lv.level, lv.version, lv.rule, w.By, w.Via, w.Device, w.Card, now); err != nil {
		return nil, err
	}
	if err = insertCapabilities(ctx, tx, "delegate_grant_capabilities", "grant_id", id, version, caps); err != nil {
		return nil, err
	}
	method := AuditGrantSet
	if revoke {
		method = AuditGrantRevoke
		if _, err = tx.ExecContext(ctx, `INSERT INTO assistant_wake_revokes (member_id, seq, workspace)
			VALUES (?, 1, (SELECT name FROM workspaces WHERE id = ?)) ON CONFLICT (member_id) DO UPDATE SET seq = seq + 1, workspace = excluded.workspace`,
			member, workspace); err != nil {
			return nil, err
		}
	}
	if err = addAudit(ctx, tx, grantAudit(w, method, string(workspace), id, id, version)); err != nil {
		return nil, err
	}
	return getGrant(ctx, tx, member, workspace)
}

func insertCapabilities(ctx context.Context, tx *sql.Tx, table, key, id string, version int, caps []GrantCapability) error {
	for _, c := range caps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (`+key+`, version, capability) VALUES (?, ?, ?)`, id, version, c); err != nil {
			return err
		}
	}
	return nil
}

func grantAudit(w GrantWriter, method, workspace, target, grantID string, version int) *AuditEntry {
	e := &AuditEntry{At: time.Now(), Member: w.By, Via: w.Via, Method: method, WorkspaceID: workspace,
		Target: target, Security: true, GrantID: grantID, GrantVersion: version, CardID: w.Card}
	if w.Card != "" {
		e.Approval = ApprovalCard
	}
	return e
}

func (d *DB) GetCeiling(ctx context.Context, workspace domain.WorkspaceID) (*Ceiling, error) {
	c, err := getCeiling(ctx, d.db, workspace)
	if err != nil {
		return nil, fmt.Errorf("store: get ceiling: %w", err)
	}
	return c, nil
}

func getCeiling(ctx context.Context, q querier, workspace domain.WorkspaceID) (*Ceiling, error) {
	c := &Ceiling{Workspace: workspace}
	var updated int64
	err := q.QueryRowContext(ctx, `SELECT version, level, written_by, written_via, written_device, created_at FROM delegate_ceilings
		WHERE workspace_id = ? ORDER BY version DESC LIMIT 1`, workspace).Scan(&c.Version, &c.Level, &c.WrittenBy, &c.WrittenVia,
		&c.WrittenDevice, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		c.Capabilities = DefaultCeiling()
		slices.Sort(c.Capabilities)
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	c.UpdatedAt = decodeTime(updated)
	c.Capabilities, err = readCapabilities(ctx, q, `SELECT capability FROM delegate_ceiling_capabilities
		WHERE workspace_id = ? AND version = ? ORDER BY capability`, workspace, c.Version)
	return c, err
}

func (d *DB) SetCeiling(ctx context.Context, workspace domain.WorkspaceID, caps []GrantCapability, baseVersion int, w GrantWriter) (*Ceiling, error) {
	c, err := d.setCeiling(ctx, workspace, func(*Ceiling) []GrantCapability { return caps }, "", baseVersion, w)
	if err != nil {
		return nil, fmt.Errorf("store: set ceiling: %w", err)
	}
	return c, nil
}

// setCeiling writes the capabilities capsOf gives for the current ceiling
// as the next version, written from level.
func (d *DB) setCeiling(ctx context.Context, workspace domain.WorkspaceID, capsOf func(*Ceiling) []GrantCapability, level Level,
	baseVersion int, w GrantWriter) (*Ceiling, error) {
	now, err := encodeTime(time.Now())
	if err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := getCeiling(ctx, tx, workspace)
	if err != nil {
		return nil, err
	}
	if cur.Version != baseVersion {
		return nil, fmt.Errorf("%w: the ceiling is at version %d, not %d", ErrConflict, cur.Version, baseVersion)
	}
	caps, err := normalizeCapabilities(capsOf(cur))
	if err != nil {
		return nil, err
	}
	version := cur.Version + 1
	if _, err = tx.ExecContext(ctx, `INSERT INTO delegate_ceilings (workspace_id, version, level, written_by, written_via, written_device,
		created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, workspace, version, level, w.By, w.Via, w.Device, now); err != nil {
		return nil, mapConstraint(err, ErrNotFound)
	}
	if err = insertCapabilities(ctx, tx, "delegate_ceiling_capabilities", "workspace_id", string(workspace), version, caps); err != nil {
		return nil, err
	}
	if err = addAudit(ctx, tx, grantAudit(w, AuditCeilingSet, string(workspace), string(workspace), "", version)); err != nil {
		return nil, err
	}
	if cur, err = getCeiling(ctx, tx, workspace); err != nil {
		return nil, err
	}
	return cur, tx.Commit()
}

func (d *DB) GetPause(ctx context.Context, member domain.MemberID) (*Pause, error) {
	p, err := getPause(ctx, d.db, member)
	if err != nil {
		return nil, fmt.Errorf("store: get pause: %w", err)
	}
	return p, nil
}

func getPause(ctx context.Context, q queryRower, member domain.MemberID) (*Pause, error) {
	p := &Pause{Member: member}
	var at int64
	err := q.QueryRowContext(ctx, `SELECT paused_at, paused_by, via, device FROM delegate_pauses WHERE member_id = ?`, member).
		Scan(&at, &p.PausedBy, &p.Via, &p.Device)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.PausedAt = decodeTime(at)
	return p, nil
}

func (d *DB) PauseDelegates(ctx context.Context, member domain.MemberID, w GrantWriter) (*Pause, error) {
	p, err := d.pause(ctx, member, w)
	if err != nil {
		return nil, fmt.Errorf("store: pause: %w", err)
	}
	return p, nil
}

func (d *DB) pause(ctx context.Context, member domain.MemberID, w GrantWriter) (*Pause, error) {
	now, err := encodeTime(time.Now())
	if err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO delegate_pauses (member_id, paused_at, paused_by, via, device) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (member_id) DO NOTHING`, member, now, w.By, w.Via, w.Device)
	if err != nil {
		return nil, mapConstraint(err, ErrNotFound)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 1 {
		if err = addAudit(ctx, tx, grantAudit(w, AuditGrantPause, "", string(member), "", 0)); err != nil {
			return nil, err
		}
	}
	p, err := getPause(ctx, tx, member)
	if err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

func (d *DB) ResumeDelegates(ctx context.Context, member domain.MemberID, w GrantWriter) (bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: begin resume: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM delegate_pauses WHERE member_id = ?`, member)
	if err != nil {
		return false, fmt.Errorf("store: resume: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if err = addAudit(ctx, tx, grantAudit(w, AuditGrantResume, "", string(member), "", 0)); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("store: commit resume: %w", err)
	}
	return true, nil
}

func (d *DB) DelegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*Authority, error) {
	a, err := d.delegateAuthority(ctx, member, workspace)
	if err != nil {
		return nil, fmt.Errorf("store: delegate authority: %w", err)
	}
	return a, nil
}

func (d *DB) delegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*Authority, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	a, err := readAuthority(ctx, tx, member, workspace, d.StepsOn())
	if err != nil {
		return nil, err
	}
	return a, tx.Commit()
}

func readAuthority(ctx context.Context, q querier, member domain.MemberID, workspace domain.WorkspaceID, stepsOn []int) (*Authority, error) {
	// getCeiling returns the default ceiling for any id, so a missing
	// workspace is refused first.
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM workspaces WHERE id = ?`, workspace).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	a := &Authority{StepsOn: stepsOn}
	if a.WorkspacePause, err = getScopePause(ctx, q, WorkspaceScope(workspace)); err != nil {
		return nil, err
	}
	if a.ServerPause, err = getScopePause(ctx, q, ServerScope); err != nil {
		return nil, err
	}
	if a.Grant, err = getGrant(ctx, q, member, workspace); errors.Is(err, ErrNotFound) {
		return a, nil
	} else if err != nil {
		return nil, err
	}
	if a.Ceiling, err = getCeiling(ctx, q, workspace); err != nil {
		return nil, err
	}
	if a.Pause, err = getPause(ctx, q, member); err != nil {
		return nil, err
	}
	return a, nil
}

func (d *DB) DelegateEngaged(ctx context.Context, member domain.MemberID) (bool, error) {
	var engaged bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM delegate_grants WHERE member_id = ?)
		OR EXISTS (SELECT 1 FROM delegate_pauses WHERE member_id = ?)`, member, member).Scan(&engaged); err != nil {
		return false, fmt.Errorf("store: delegate engaged: %w", err)
	}
	return engaged, nil
}

func (d *DB) DelegateEngagedMembers(ctx context.Context) ([]domain.MemberID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT member_id FROM delegate_grants UNION SELECT member_id FROM delegate_pauses ORDER BY member_id`)
	if err != nil {
		return nil, fmt.Errorf("store: delegate engaged members: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.MemberID
	for rows.Next() {
		var m domain.MemberID
		if err = rows.Scan(&m); err != nil {
			return nil, fmt.Errorf("store: delegate engaged members: %w", err)
		}
		out = append(out, m)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: delegate engaged members: %w", err)
	}
	return out, nil
}
