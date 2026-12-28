package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The methods of the security audit entries for a scope's Pause.
const (
	AuditGrantPauseScope  = "grant.pause.scope"
	AuditGrantResumeScope = "grant.resume.scope"
)

// ServerScope pauses every Assistant on the server.
const ServerScope = "server"

// WorkspaceScope pauses every Assistant in ws.
func WorkspaceScope(ws domain.WorkspaceID) string { return "workspace:" + string(ws) }

// ScopedPause stops every Assistant in Workspace, or on the server when
// Scope is ServerScope, until an admin resumes them.
type ScopedPause struct {
	Scope     string
	Workspace domain.WorkspaceID
	PausedAt  time.Time
	PausedBy  domain.MemberID
	Via       string
	Device    string
}

// WorkspaceCap is the most a member's Assistant may do in Workspace: Max is
// CapLevel of the workspace's ceiling.
type WorkspaceCap struct {
	Workspace domain.WorkspaceID
	Name      string
	Max       Level
	Ceiling   *Ceiling
}

// CapLevel is the highest level c allows with steps switched on: no higher
// than the level c was written from, and with a preset c holds.
func CapLevel(c *Ceiling, steps []int) Level {
	for _, l := range slices.Backward(Levels) {
		if c.Level != "" && l.Rank() > c.Level.Rank() {
			continue
		}
		if !slices.ContainsFunc(Preset(l, steps), func(x GrantCapability) bool { return !slices.Contains(c.Capabilities, x) }) {
			return l
		}
	}
	return LevelAskEverything
}

// SetCeilingLevel writes ws's next ceiling version from level l's preset,
// keeping merge.when and directive.broadcast where the current ceiling
// holds them.
func (d *DB) SetCeilingLevel(ctx context.Context, ws domain.WorkspaceID, l Level, baseVersion int, w GrantWriter) (*Ceiling, error) {
	if l.Rank() < 0 {
		return nil, fmt.Errorf("store: set ceiling level: unknown level %q", l)
	}
	steps := d.StepsOn()
	c, err := d.setCeiling(ctx, ws, func(cur *Ceiling) []GrantCapability {
		caps := Preset(l, steps)
		for _, kept := range []GrantCapability{CapMergeWhen, CapDirectiveBroadcast} {
			if slices.Contains(cur.Capabilities, kept) {
				caps = append(caps, kept)
			}
		}
		return caps
	}, l, baseVersion, w)
	if err != nil {
		return nil, fmt.Errorf("store: set ceiling level: %w", err)
	}
	return c, nil
}

// parseScope returns the workspace scope names, empty for ServerScope.
func parseScope(scope string) (domain.WorkspaceID, error) {
	if scope == ServerScope {
		return "", nil
	}
	ws, ok := strings.CutPrefix(scope, "workspace:")
	if !ok || ws == "" {
		return "", fmt.Errorf("unknown scope %q", scope)
	}
	return domain.WorkspaceID(ws), nil
}

// PauseScope pauses every Assistant in scope; a scope already paused keeps
// the first Pause.
func (d *DB) PauseScope(ctx context.Context, scope string, w GrantWriter) (*ScopedPause, error) {
	p, err := d.pauseScope(ctx, scope, w)
	if err != nil {
		return nil, fmt.Errorf("store: pause %s: %w", scope, err)
	}
	return p, nil
}

func (d *DB) pauseScope(ctx context.Context, scope string, w GrantWriter) (*ScopedPause, error) {
	ws, err := parseScope(scope)
	if err != nil {
		return nil, err
	}
	now, err := encodeTime(time.Now())
	if err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO delegate_scope_pauses (scope, workspace_id, paused_at, paused_by, via, device)
		VALUES (?, NULLIF(?, ''), ?, ?, ?, ?) ON CONFLICT (scope) DO NOTHING`, scope, ws, now, w.By, w.Via, w.Device)
	if err != nil {
		return nil, mapConstraint(err, ErrNotFound)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 1 {
		if err = addAudit(ctx, tx, grantAudit(w, AuditGrantPauseScope, string(ws), scope, "", 0)); err != nil {
			return nil, err
		}
	}
	p, err := getScopePause(ctx, tx, scope)
	if err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

// ResumeScope ends scope's Pause and reports whether there was one.
func (d *DB) ResumeScope(ctx context.Context, scope string, w GrantWriter) (bool, error) {
	resumed, err := d.resumeScope(ctx, scope, w)
	if err != nil {
		return false, fmt.Errorf("store: resume %s: %w", scope, err)
	}
	return resumed, nil
}

func (d *DB) resumeScope(ctx context.Context, scope string, w GrantWriter) (bool, error) {
	ws, err := parseScope(scope)
	if err != nil {
		return false, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM delegate_scope_pauses WHERE scope = ?`, scope)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if err = addAudit(ctx, tx, grantAudit(w, AuditGrantResumeScope, string(ws), scope, "", 0)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// GetScopePause returns scope's Pause, nil when it is not paused.
func (d *DB) GetScopePause(ctx context.Context, scope string) (*ScopedPause, error) {
	p, err := getScopePause(ctx, d.db, scope)
	if err != nil {
		return nil, fmt.Errorf("store: get %s pause: %w", scope, err)
	}
	return p, nil
}

func getScopePause(ctx context.Context, q queryRower, scope string) (*ScopedPause, error) {
	p := &ScopedPause{Scope: scope}
	var at int64
	var ws sql.NullString
	err := q.QueryRowContext(ctx, `SELECT workspace_id, paused_at, paused_by, via, device FROM delegate_scope_pauses WHERE scope = ?`,
		scope).Scan(&ws, &at, &p.PausedBy, &p.Via, &p.Device)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Workspace, p.PausedAt = domain.WorkspaceID(ws.String), decodeTime(at)
	return p, nil
}

// LevelCaps lists, for each workspace member reaches, the most a level
// may do there under its ceiling, by workspace id.
func (d *DB) LevelCaps(ctx context.Context, member domain.MemberID) ([]WorkspaceCap, error) {
	caps, err := d.levelCaps(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("store: level caps: %w", err)
	}
	return caps, nil
}

func (d *DB) levelCaps(ctx context.Context, member domain.MemberID) ([]WorkspaceCap, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	workspaces, err := levelWorkspaces(ctx, tx, member)
	if err != nil {
		return nil, err
	}
	out := make([]WorkspaceCap, 0, len(workspaces))
	for _, ws := range workspaces {
		c := WorkspaceCap{Workspace: ws}
		if err = tx.QueryRowContext(ctx, `SELECT name FROM workspaces WHERE id = ?`, ws).Scan(&c.Name); err != nil {
			return nil, err
		}
		if c.Ceiling, err = getCeiling(ctx, tx, ws); err != nil {
			return nil, err
		}
		c.Max = CapLevel(c.Ceiling, d.StepsOn())
		out = append(out, c)
	}
	return out, tx.Commit()
}
