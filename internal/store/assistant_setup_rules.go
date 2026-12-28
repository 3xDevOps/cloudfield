package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The methods of the security audit entries a setup save adds when it
// turns one of its rules off or back on.
const (
	AuditRuleOff = "assistant.memory.rules.off"
	AuditRuleOn  = "assistant.memory.rules.on"
)

// AddSetupRule is SetupTx's AddRule on the rules store: a rule with path
// globs is enforced on them, one without is judged. As for any RuleWrite,
// the caller validated the globs with the rules package.
func (d *DB) AddSetupRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r SetupRule, w GrantWriter) (string, error) {
	rw := RuleWrite{Member: m, Words: r.Words, Source: "setup", SourceRef: r.SourceRef, SaidAt: time.Now().UTC(),
		Actor: RuleActor{Via: w.Via, Device: w.Device}}
	if len(r.PathGlobs) > 0 {
		raw, err := json.Marshal(struct {
			PathGlob []string `json:"path_glob"`
		}{r.PathGlobs})
		if err != nil {
			return "", err
		}
		rw.Predicate = raw
	}
	prior, err := priorSetupRule(ctx, tx, rw)
	if err != nil {
		return "", err
	}
	if prior != nil && prior.State != "retired" {
		if prior.State == "off" && !prior.Held {
			if err = d.setupRuleState(ctx, tx, m, prior.ID, "active", w); err != nil {
				return "", err
			}
		}
		return prior.ID, nil
	}
	rw.ownRule = true
	added, err := d.addMemberRuleTx(ctx, tx, rw)
	if err != nil {
		return "", err
	}
	return added.ID, nil
}

// priorSetupRule is the member's newest rule a setup save wrote for w's
// source_ref with exactly w's words, or, once its words were forgotten, w's
// predicate. An active, held or edited one stands, an off one is turned
// back on, and a retired one is written again.
func priorSetupRule(ctx context.Context, tx *sql.Tx, w RuleWrite) (*MemberRule, error) {
	rules, err := queryMemberRules(ctx, tx, `SELECT `+memberRuleColumns+` FROM member_rules
		WHERE member_id = ? AND source = 'setup' AND source_ref = ? ORDER BY created_at DESC, id DESC`, w.Member, w.SourceRef)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if (r.Held && w.Predicate != nil && string(r.Predicate) == string(w.Predicate)) ||
			(!r.Held && strings.TrimSpace(r.Words) == strings.TrimSpace(w.Words)) {
			return &r, nil
		}
	}
	return nil, nil
}

// SetupRuleOff is SetupTx's RuleOff: it turns member's active rule off. A
// rule the member edited, turned off or kept since, or one a setup save did
// not write, is left as it is.
func (d *DB) SetupRuleOff(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string, w GrantWriter) error {
	return d.setupRuleState(ctx, tx, m, ruleID, "off", w)
}

// SetupRuleOn turns member's rule back on when it is off.
func (d *DB) SetupRuleOn(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string, w GrantWriter) error {
	return d.setupRuleState(ctx, tx, m, ruleID, "active", w)
}

func (d *DB) setupRuleState(ctx context.Context, tx *sql.Tx, m domain.MemberID, id, state string, w GrantWriter) error {
	r, err := getMemberRule(ctx, tx, m, id)
	if err != nil {
		return err
	}
	if r.Direction != "narrow" {
		return fmt.Errorf("%w: rule %s is not a narrowing", ErrConflict, r.ID)
	}
	if r.Held || r.Source != "setup" || !strings.HasPrefix(r.SourceRef, "setup:") {
		return nil
	}
	method, from := AuditRuleOff, "active"
	if state == "active" {
		method, from = AuditRuleOn, "off"
	}
	if r.State != from {
		return nil
	}
	now := time.Now().UTC()
	if err = d.turnRuleTx(ctx, tx, r, state, RuleActor{Via: w.Via, Device: w.Device}, now); err != nil {
		return err
	}
	return addAudit(ctx, tx, &AuditEntry{At: now, Member: m, Via: w.Via, Method: method,
		WorkspaceID: string(r.Workspace), Target: r.ID, Security: true})
}
