package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

var (
	// ErrNoGrantInScope refuses a widening where the member holds no live
	// grant: a widening lifts a class within a grant, never adds one.
	ErrNoGrantInScope = errors.New("store: no live grant in the rule's scope")
	// ErrFloorClass refuses a widening of a class that stays with the
	// person.
	ErrFloorClass = errors.New("store: that stays with you")
)

// widenRow is what a widening's row holds beyond a narrowing's: its id,
// made before its grant versions name it, and the first of those.
type widenRow struct {
	id           string
	grantID      string
	grantVersion int
}

// WideningWrite is a person's Turn on of their parked rule request
// RequestID, still under PayloadHash: Rule, enforced on a capability, lifts
// the bring classes Classes.
type WideningWrite struct {
	Rule        RuleWrite
	Classes     []string
	RequestID   string
	PayloadHash string
}

// AddWideningTx saves w in the caller's transaction: the next version of
// each live grant in the rule's scope names it, the rule names the first
// of them, and the request is marked shown. As for any RuleWrite, the
// caller validated the predicate with the rules package.
func (d *DB) AddWideningTx(ctx context.Context, tx *sql.Tx, w WideningWrite, gw GrantWriter) (*MemberRule, []Grant, error) {
	rw := w.Rule
	classes, err := widenableClasses(w.Classes)
	if err != nil {
		return nil, nil, err
	}
	if rw.Predicate == nil {
		return nil, nil, errors.New("store: a widening needs a predicate")
	}
	var p struct {
		Capability string `json:"capability"`
	}
	if err = json.Unmarshal(rw.Predicate, &p); err != nil {
		return nil, nil, fmt.Errorf("store: widening predicate: %w", err)
	}
	if p.Capability == "" {
		return nil, nil, errors.New("store: a widening names the capability it lifts")
	}
	if rw.Supersedes != "" || len(rw.Merges) > 0 {
		return nil, nil, errors.New("store: a widening neither edits nor merges rules")
	}
	if _, err = ParkedPresentRuleTx(ctx, tx, rw.Member, w.RequestID, w.PayloadHash); err != nil {
		return nil, nil, err
	}
	id, err := newID("rul")
	if err != nil {
		return nil, nil, err
	}
	live, err := liveGrantsTx(ctx, tx, rw.Member, rw.Workspace, time.Now())
	if err != nil {
		return nil, nil, err
	}
	if len(live) == 0 {
		return nil, nil, ErrNoGrantInScope
	}
	written, err := nameGrantsTx(ctx, tx, live, id, gw)
	if err != nil {
		return nil, nil, err
	}
	rw.widen = &widenRow{id: id, grantID: written[0].ID, grantVersion: written[0].Version}
	r, err := d.addMemberRuleTx(ctx, tx, rw)
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(classes)
	if err != nil {
		return nil, nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO member_rule_widenings (rule_id, classes) VALUES (?, ?)`, r.ID, string(raw)); err != nil {
		return nil, nil, fmt.Errorf("store: save widening classes: %w", err)
	}
	body, err := json.Marshal(struct {
		RuleID string `json:"rule_id"`
	}{r.ID})
	if err != nil {
		return nil, nil, err
	}
	if err = SavePresentRuleTx(ctx, tx, rw.Member, w.RequestID, string(body)); err != nil {
		return nil, nil, err
	}
	return r, written, nil
}

// widenableClasses is names sorted, once each, when every one is a class a
// person may lift.
func widenableClasses(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, errors.New("store: a widening names the classes it lifts")
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		c, err := class.Parse(n)
		if err != nil {
			return nil, err
		}
		switch c {
		case class.Teammate, class.Authority:
			return nil, fmt.Errorf("%w: %s", ErrFloorClass, c)
		case class.Plain:
			return nil, errors.New("store: plain is never brought to a person, so it needs no widening")
		}
		out = append(out, c.String())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// liveGrantsTx is member's grants in workspace, or in every workspace when
// it is empty, that are neither revoked nor expired at now.
func liveGrantsTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, workspace domain.WorkspaceID, now time.Time) ([]*Grant, error) {
	return grantsWhere(ctx, tx, member, `g.member_id = ? AND g.delegate_kind = ? AND (? = '' OR g.workspace_id = ?)`,
		func(g *Grant) bool { return !g.Revoked && (g.ExpiresAt == nil || g.ExpiresAt.After(now)) },
		member, DelegateAssistant, workspace, workspace)
}

// grantsNamingTx is member's grants whose current version names rule.
func grantsNamingTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, rule string) ([]*Grant, error) {
	return grantsWhere(ctx, tx, member, `g.member_id = ? AND g.delegate_kind = ? AND v.rule_id = ?`,
		func(*Grant) bool { return true }, member, DelegateAssistant, rule)
}

func grantsWhere(ctx context.Context, tx *sql.Tx, member domain.MemberID, where string, keep func(*Grant) bool, args ...any) ([]*Grant, error) {
	rows, err := tx.QueryContext(ctx, `SELECT g.workspace_id FROM delegate_grants g
		JOIN delegate_grant_versions v ON v.grant_id = g.id AND v.version = g.version
		WHERE `+where+` ORDER BY g.workspace_id`, args...)
	if err != nil {
		return nil, err
	}
	workspaces, err := collect(rows, func(r interface{ Scan(...any) error }) (*domain.WorkspaceID, error) {
		var ws domain.WorkspaceID
		return &ws, r.Scan(&ws)
	})
	if err != nil {
		return nil, err
	}
	var out []*Grant
	for _, ws := range workspaces {
		g, err := getGrant(ctx, tx, member, *ws)
		if err != nil {
			return nil, err
		}
		if keep(g) {
			out = append(out, g)
		}
	}
	return out, nil
}

// nameGrantsTx writes the next version of each grant with the same
// capabilities, expiry and level, naming rule ("" names none).
func nameGrantsTx(ctx context.Context, tx *sql.Tx, gs []*Grant, rule string, gw GrantWriter) ([]Grant, error) {
	out := make([]Grant, 0, len(gs))
	for _, g := range gs {
		base := g.Version
		next, err := writeGrantTx(ctx, tx, g.Member, g.Workspace, &base, g.Capabilities, g.ExpiresAt, false,
			grantLevel{level: g.Level, version: g.LevelVersion, rule: rule}, gw)
		if err != nil {
			return nil, fmt.Errorf("store: grant in %s: %w", g.Workspace, err)
		}
		out = append(out, *next)
	}
	return out, nil
}

// turnWideningTx writes the grant versions of widening r turning off or
// back on, and its security audit entry.
func turnWideningTx(ctx context.Context, tx *sql.Tx, r *MemberRule, on bool, by RuleActor, now time.Time) error {
	gw := GrantWriter{By: r.Member, Via: by.Via, Device: by.Device}
	method := AuditRuleOff
	if on {
		method = AuditRuleOn
		live, err := liveGrantsTx(ctx, tx, r.Member, r.Workspace, now)
		if err != nil {
			return err
		}
		if len(live) == 0 {
			return ErrNoGrantInScope
		}
		written, err := nameGrantsTx(ctx, tx, live, r.ID, gw)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET grant_id = ?, grant_version = ? WHERE member_id = ? AND id = ?`,
			written[0].ID, written[0].Version, r.Member, r.ID); err != nil {
			return fmt.Errorf("store: widening %s grant: %w", r.ID, err)
		}
	} else {
		naming, err := grantsNamingTx(ctx, tx, r.Member, r.ID)
		if err != nil {
			return err
		}
		if _, err = nameGrantsTx(ctx, tx, naming, "", gw); err != nil {
			return err
		}
	}
	return addAudit(ctx, tx, &AuditEntry{At: now, Member: r.Member, Via: by.Via, Method: method,
		WorkspaceID: string(r.Workspace), Target: r.ID, Security: true})
}
