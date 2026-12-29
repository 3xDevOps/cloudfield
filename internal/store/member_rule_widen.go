package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var (
	// ErrNoGrantInScope refuses a widening where the member holds no live
	// grant with its capability: a widening lifts a class within a grant,
	// never adds one.
	ErrNoGrantInScope = errors.New("store: no live grant with the rule's capability in its scope")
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

// WideningProposal is the body of a parked widening request: the rule Turn
// on saves, as the person read it.
type WideningProposal struct {
	Words      string          `json:"words"`
	Direction  string          `json:"direction"`
	Predicate  json.RawMessage `json:"predicate"`
	Classes    []string        `json:"classes"`
	Workspace  string          `json:"workspace,omitempty"`
	UntilAt    *time.Time      `json:"until_at,omitempty"`
	UntilEvent string          `json:"until_event,omitempty"`
}

// WideningWrite is a person's Turn on of their parked rule request
// RequestID, still under PayloadHash: Rule, enforced on a capability, lifts
// the bring classes Classes, and must be the request's proposal.
type WideningWrite struct {
	Rule        RuleWrite
	Classes     []string
	RequestID   string
	PayloadHash string
}

// AddWideningTx saves w in the caller's transaction: the next version of
// each live grant in the rule's scope that holds its capability names it,
// the rule names the first of them, and the request is marked shown. A
// grant version's rule is the record of an approval; what a widening lifts
// is read from the active rule. As for any RuleWrite, the caller validated
// the predicate with the rules package.
func (d *DB) AddWideningTx(ctx context.Context, tx *sql.Tx, w WideningWrite, gw GrantWriter) (*MemberRule, []Grant, error) {
	rw := w.Rule
	classes, err := widenableClasses(w.Classes)
	if err != nil {
		return nil, nil, err
	}
	capability, err := widenCapability(rw.Predicate)
	if err != nil {
		return nil, nil, err
	}
	if rw.Supersedes != "" || len(rw.Merges) > 0 || rw.WorkID != "" {
		return nil, nil, errors.New("store: a widening neither edits nor merges rules, and covers a workspace or every one")
	}
	req, err := ParkedPresentRuleTx(ctx, tx, rw.Member, w.RequestID, w.PayloadHash)
	if err != nil {
		return nil, nil, err
	}
	if err = matchProposal(req.Body, rw, classes); err != nil {
		return nil, nil, fmt.Errorf("%w: request %s: %w", ErrConflict, w.RequestID, err)
	}
	id, err := newID("rul")
	if err != nil {
		return nil, nil, err
	}
	written, err := nameLiveGrantsTx(ctx, tx, rw.Member, rw.Workspace, capability, id, gw, time.Now())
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

// matchProposal reports how rw and classes differ from the proposal body
// holds, if they do.
func matchProposal(body string, rw RuleWrite, classes []string) error {
	var p WideningProposal
	dec := json.NewDecoder(bytes.NewReader([]byte(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return fmt.Errorf("its body is not a widening: %w", err)
	}
	var want, got bytes.Buffer
	if json.Compact(&want, p.Predicate) != nil || json.Compact(&got, rw.Predicate) != nil || want.String() != got.String() {
		return errors.New("the predicate differs")
	}
	shown, err := widenableClasses(p.Classes)
	if err != nil {
		return err
	}
	switch {
	case p.Direction != "widen":
		return errors.New("it is not a widening")
	case p.Words != rw.Words:
		return errors.New("the words differ")
	case !slices.Equal(shown, classes):
		return errors.New("the classes differ")
	case p.Workspace != string(rw.Workspace):
		return errors.New("the scope differs")
	case (p.UntilAt == nil) != (rw.UntilAt == nil) || (p.UntilAt != nil && !p.UntilAt.Equal(*rw.UntilAt)) || p.UntilEvent != rw.UntilEvent:
		return errors.New("the end differs")
	}
	return nil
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

// widenCapability is the grant capability a widening's predicate names.
func widenCapability(predicate json.RawMessage) (GrantCapability, error) {
	if predicate == nil {
		return "", errors.New("store: a widening needs a predicate")
	}
	var p struct {
		Capability GrantCapability `json:"capability"`
	}
	if err := json.Unmarshal(predicate, &p); err != nil {
		return "", fmt.Errorf("store: widening predicate: %w", err)
	}
	if p.Capability == CapObserve || !slices.Contains(GrantCapabilities, p.Capability) {
		return "", fmt.Errorf("store: a widening names the capability it lifts, not %q", p.Capability)
	}
	return p.Capability, nil
}

// nameLiveGrantsTx writes the next version of each of member's grants in
// workspace, or in every workspace when it is empty, that is neither
// revoked nor expired and holds capability, with the same capabilities,
// expiry and level, naming rule. None is ErrNoGrantInScope.
func nameLiveGrantsTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, workspace domain.WorkspaceID,
	capability GrantCapability, rule string, gw GrantWriter, now time.Time) ([]Grant, error) {
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id FROM delegate_grants
		WHERE member_id = ? AND delegate_kind = ? AND (? = '' OR workspace_id = ?) ORDER BY workspace_id`,
		member, DelegateAssistant, workspace, workspace)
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
	var out []Grant
	for _, ws := range workspaces {
		g, err := getGrant(ctx, tx, member, *ws)
		if err != nil {
			return nil, err
		}
		if g.Revoked || (g.ExpiresAt != nil && !g.ExpiresAt.After(now)) || !slices.Contains(g.Capabilities, capability) {
			continue
		}
		base := g.Version
		next, err := writeGrantTx(ctx, tx, member, g.Workspace, &base, g.Capabilities, g.ExpiresAt, false,
			grantLevel{level: g.Level, version: g.LevelVersion, rule: rule}, gw)
		if err != nil {
			return nil, fmt.Errorf("store: grant in %s: %w", g.Workspace, err)
		}
		out = append(out, *next)
	}
	if len(out) == 0 {
		return nil, ErrNoGrantInScope
	}
	return out, nil
}

// approveWideningTx is a widening becoming active again: the live grants
// holding its capability get a version naming it, as at Turn on.
func approveWideningTx(ctx context.Context, tx *sql.Tx, r *MemberRule, by RuleActor, now time.Time) error {
	capability, err := widenCapability(r.Predicate)
	if err != nil {
		return err
	}
	written, err := nameLiveGrantsTx(ctx, tx, r.Member, r.Workspace, capability, r.ID,
		GrantWriter{By: r.Member, Via: by.Via, Device: by.Device}, now)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET grant_id = ?, grant_version = ? WHERE member_id = ? AND id = ?`,
		written[0].ID, written[0].Version, r.Member, r.ID); err != nil {
		return fmt.Errorf("store: widening %s grant: %w", r.ID, err)
	}
	return addAudit(ctx, tx, &AuditEntry{At: now, Member: r.Member, Via: by.Via, Method: AuditRuleOn,
		WorkspaceID: string(r.Workspace), Target: r.ID, Security: true})
}

// turnWideningTx is widening r turning off or back on: on is an approval,
// off its security audit entry.
func turnWideningTx(ctx context.Context, tx *sql.Tx, r *MemberRule, on bool, by RuleActor, now time.Time) error {
	if on {
		return approveWideningTx(ctx, tx, r, by, now)
	}
	return addAudit(ctx, tx, &AuditEntry{At: now, Member: r.Member, Via: by.Via, Method: AuditRuleOff,
		WorkspaceID: string(r.Workspace), Target: r.ID, Security: true})
}

// keepWorkspaceWideningsTx runs before workspace ws is deleted, whose grant
// versions go with it: a widening naming one of them names instead the
// oldest version elsewhere that names it, and one with none left ends with
// its entry, as a widening cannot be kept without a grant.
func (d *DB) keepWorkspaceWideningsTx(ctx context.Context, tx *sql.Tx, ws domain.WorkspaceID) error {
	rules, err := queryMemberRules(ctx, tx, `SELECT `+memberRuleColumns+` FROM member_rules
		WHERE direction = 'widen' AND grant_id IN (SELECT id FROM delegate_grants WHERE workspace_id = ?)`, ws)
	if err != nil {
		return err
	}
	for _, r := range rules {
		var grantID string
		var version int
		err = tx.QueryRowContext(ctx, `SELECT v.grant_id, v.version FROM delegate_grant_versions v
			JOIN delegate_grants g ON g.id = v.grant_id
			WHERE v.rule_id = ? AND g.member_id = ? AND g.workspace_id <> ? ORDER BY v.created_at, v.grant_id, v.version LIMIT 1`,
			r.ID, r.Member, ws).Scan(&grantID, &version)
		switch {
		case err == nil:
			_, err = tx.ExecContext(ctx, `UPDATE member_rules SET grant_id = ?, grant_version = ? WHERE id = ?`, grantID, version, r.ID)
		case errors.Is(err, sql.ErrNoRows):
			if r.EntryID != "" {
				if err = d.entries().setRuleEntryStateTx(ctx, tx, r.Member, r.EntryID, entryStateFor("retired")); err != nil {
					return fmt.Errorf("store: widening %s entry: %w", r.ID, err)
				}
			}
			_, err = tx.ExecContext(ctx, `DELETE FROM member_rules WHERE id = ?`, r.ID)
		}
		if err != nil {
			return fmt.Errorf("store: widening %s: %w", r.ID, err)
		}
	}
	return nil
}

// offAbsorbedWideningsTx turns off member's active widenings before a merge
// moves them: the grants they name stay with member, so the survivor turns
// each back on under its own grants.
func (d *DB) offAbsorbedWideningsTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, now time.Time) error {
	rules, err := queryMemberRules(ctx, tx, `SELECT `+memberRuleColumns+` FROM member_rules
		WHERE member_id = ? AND direction = 'widen' AND state = 'active'`, member)
	if err != nil {
		return err
	}
	for i := range rules {
		if err = d.turnRuleTx(ctx, tx, &rules[i], "off", RuleActor{}, now); err != nil {
			return err
		}
	}
	return nil
}
