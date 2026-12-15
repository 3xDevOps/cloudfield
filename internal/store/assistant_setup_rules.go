package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
	added, err := d.addMemberRuleTx(ctx, tx, rw)
	if err != nil {
		return "", err
	}
	return added.ID, nil
}

// SetupRuleOff is SetupTx's RuleOff: it turns member's active rule off. A
// rule the member edited or turned off since is left as it is.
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
	if r.Held {
		return ErrRuleHeld
	}
	if r.Direction != "narrow" {
		return fmt.Errorf("%w: rule %s is not a narrowing", ErrConflict, r.ID)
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
