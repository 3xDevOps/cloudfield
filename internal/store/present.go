package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// PresentRequest is one screen the Assistant asked to show its member, kept
// under the member's idempotency key. Subject and Body are JSON as accepted.
type PresentRequest struct {
	ID           string
	MemberID     domain.MemberID
	WorkspaceID  string
	Kind         string
	Key          string
	PayloadHash  string
	Subject      string
	Reason       string
	Body         string
	State        string
	Refusal      string
	RefusalLimit string
	Origin       string
	ContextLevel string
	ItemSeq      int64
	CreatedAt    time.Time
	ClosedAt     time.Time
}

const presentRequestColumns = `id, member_id, workspace_id, kind, idempotency_key, payload_hash, subject, reason, body, state,
	refusal, refusal_limit, origin, context_level, item_seq, created_at, closed_at`

func scanPresentRequest(row interface{ Scan(...any) error }) (PresentRequest, error) {
	var r PresentRequest
	var created int64
	var seq, closed sql.NullInt64
	if err := row.Scan(&r.ID, &r.MemberID, &r.WorkspaceID, &r.Kind, &r.Key, &r.PayloadHash, &r.Subject, &r.Reason, &r.Body, &r.State,
		&r.Refusal, &r.RefusalLimit, &r.Origin, &r.ContextLevel, &seq, &created, &closed); err != nil {
		return PresentRequest{}, err
	}
	r.ItemSeq = seq.Int64
	r.CreatedAt = time.Unix(created, 0).UTC()
	if closed.Valid {
		r.ClosedAt = time.Unix(closed.Int64, 0).UTC()
	}
	return r, nil
}

func (d *DB) presentRequest(ctx context.Context, op, where string, args ...any) (PresentRequest, error) {
	r, err := scanPresentRequest(d.db.QueryRowContext(ctx, `SELECT `+presentRequestColumns+` FROM present_requests WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return PresentRequest{}, fmt.Errorf("store: %s: %w", op, ErrNotFound)
	}
	if err != nil {
		return PresentRequest{}, fmt.Errorf("store: %s: %w", op, err)
	}
	return r, nil
}

// PresentRequestByKey is the member's request stored under key.
func (d *DB) PresentRequestByKey(ctx context.Context, member domain.MemberID, key string) (PresentRequest, error) {
	return d.presentRequest(ctx, "present request by key", `member_id = ? AND idempotency_key = ?`, member, key)
}

// PresentRequest is the member's request id; another member's reads as
// missing.
func (d *DB) PresentRequest(ctx context.Context, member domain.MemberID, id string) (PresentRequest, error) {
	return d.presentRequest(ctx, "present request", `member_id = ? AND id = ?`, member, id)
}

// PresentRequestsSince counts the member's requests created at or after
// since, except those the hour limit refused.
func (d *DB) PresentRequestsSince(ctx context.Context, member domain.MemberID, since time.Time, limit string) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM present_requests WHERE member_id = ? AND created_at >= ? AND refusal_limit <> ?`,
		member, since.Unix(), limit).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count present requests: %w", err)
	}
	return n, nil
}

// AddPresentRequest stores r under a new id. A key the member already used
// is ErrConflict.
func (d *DB) AddPresentRequest(ctx context.Context, r *PresentRequest) error {
	id, err := newID("prs")
	if err != nil {
		return err
	}
	_, err = d.db.ExecContext(ctx, `INSERT INTO present_requests (id, member_id, workspace_id, kind, idempotency_key, payload_hash, subject,
		reason, body, state, refusal, refusal_limit, origin, context_level, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, r.MemberID, r.WorkspaceID, r.Kind, r.Key, r.PayloadHash, r.Subject, r.Reason, r.Body, r.State, r.Refusal, r.RefusalLimit,
		r.Origin, r.ContextLevel, r.CreatedAt.Unix())
	if err != nil {
		return fmt.Errorf("store: add present request: %w", mapConstraint(err, ErrNotFound))
	}
	r.ID = id
	return nil
}

// SettlePresentRequest stores what was decided for the member's request
// while it held its key: its state, reason, body and refusal.
func (d *DB) SettlePresentRequest(ctx context.Context, r PresentRequest) error {
	res, err := d.db.ExecContext(ctx, `UPDATE present_requests SET state = ?, reason = ?, body = ?, refusal = ?, refusal_limit = ?
		WHERE member_id = ? AND id = ?`, r.State, r.Reason, r.Body, r.Refusal, r.RefusalLimit, r.MemberID, r.ID)
	if err != nil {
		return fmt.Errorf("store: settle present request: %w", err)
	}
	return requireRow(res, "settle present request")
}

// DropPresentRequest removes the member's request that holds its key while
// nothing was decided, so its key is free again.
func (d *DB) DropPresentRequest(ctx context.Context, member domain.MemberID, id string) error {
	_, err := d.db.ExecContext(ctx, `DELETE FROM present_requests WHERE member_id = ? AND id = ? AND item_seq IS NULL`, member, id)
	if err != nil {
		return fmt.Errorf("store: drop present request: %w", err)
	}
	return nil
}

// SetPresentRequestItem records the screen item written for the member's
// request.
func (d *DB) SetPresentRequestItem(ctx context.Context, member domain.MemberID, id string, seq int64) error {
	res, err := d.db.ExecContext(ctx, `UPDATE present_requests SET item_seq = ? WHERE member_id = ? AND id = ?`, seq, member, id)
	if err != nil {
		return fmt.Errorf("store: set present request item: %w", err)
	}
	return requireRow(res, "set present request item")
}

// ParkedPresentRuleTx is the member's parked rule request id, only while its
// stored payload hash is hash: the person saves exactly what they read. Any
// other request reads as missing.
func ParkedPresentRuleTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, id, hash string) (PresentRequest, error) {
	r, err := scanPresentRequest(tx.QueryRowContext(ctx, `SELECT `+presentRequestColumns+` FROM present_requests
		WHERE member_id = ? AND id = ? AND kind = 'rule' AND state = 'parked' AND payload_hash = ? AND payload_hash <> ''`, member, id, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return PresentRequest{}, fmt.Errorf("store: parked rule request: %w", ErrNotFound)
	}
	if err != nil {
		return PresentRequest{}, fmt.Errorf("store: parked rule request: %w", err)
	}
	return r, nil
}

// SavePresentRuleTx marks the member's rule request shown once its rule is
// saved, keeping only body, which names the rule and holds no words.
func SavePresentRuleTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, id, body string) error {
	res, err := tx.ExecContext(ctx, `UPDATE present_requests SET state = 'shown', body = ? WHERE member_id = ? AND id = ? AND kind = 'rule'`,
		body, member, id)
	if err != nil {
		return fmt.Errorf("store: save present rule request: %w", err)
	}
	return requireRow(res, "save present rule request")
}

// PresentRuleRequestsNaming is every rule request of the member whose saved
// body names ruleID.
func (d *DB) PresentRuleRequestsNaming(ctx context.Context, member domain.MemberID, ruleID string) ([]PresentRequest, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+presentRequestColumns+` FROM present_requests
		WHERE member_id = ? AND kind = 'rule' AND state = 'shown' AND json_extract(body, '$.rule_id') = ? ORDER BY created_at, id`, member, ruleID)
	if err != nil {
		return nil, fmt.Errorf("store: present rule requests: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PresentRequest
	for rows.Next() {
		r, serr := scanPresentRequest(rows)
		if serr != nil {
			return nil, fmt.Errorf("store: present rule requests: %w", serr)
		}
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: present rule requests: %w", err)
	}
	return out, nil
}

// ClosePresentRulesTx closes every rule request of the member whose body
// names one of ruleIDs and clears its reason, body and payload hash, so no
// copy of a forgotten rule's words stays. It returns the requests closed.
func ClosePresentRulesTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleIDs []string, now time.Time) ([]PresentRequest, error) {
	if len(ruleIDs) == 0 {
		return nil, nil
	}
	args := []any{now.Unix(), member}
	for _, id := range ruleIDs {
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx, `UPDATE present_requests SET state = 'closed', closed_at = ?, reason = '', body = '{}', payload_hash = ''
		WHERE member_id = ? AND kind = 'rule' AND json_extract(CASE WHEN json_valid(body) THEN body END, '$.rule_id') IN (?`+strings.Repeat(", ?", len(ruleIDs)-1)+`)
		RETURNING `+presentRequestColumns, args...)
	if err != nil {
		return nil, fmt.Errorf("store: close present rule requests: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PresentRequest
	for rows.Next() {
		r, serr := scanPresentRequest(rows)
		if serr != nil {
			return nil, fmt.Errorf("store: close present rule requests: %w", serr)
		}
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: close present rule requests: %w", err)
	}
	return out, nil
}

// DismissPresentRule marks the member's rule request id dismissed while it
// waits for Save rule, clearing its reason, body and payload hash. Any
// other request, saved or not the member's, reads as missing.
func (d *DB) DismissPresentRule(ctx context.Context, member domain.MemberID, id string) (PresentRequest, error) {
	r, err := scanPresentRequest(d.db.QueryRowContext(ctx, `UPDATE present_requests
		SET state = 'dismissed', closed_at = ?, reason = '', body = '{}', payload_hash = ''
		WHERE member_id = ? AND id = ? AND kind = 'rule' AND state = 'parked' RETURNING `+presentRequestColumns,
		time.Now().Unix(), member, id))
	if errors.Is(err, sql.ErrNoRows) {
		return PresentRequest{}, fmt.Errorf("store: dismiss rule request: %w", ErrNotFound)
	}
	if err != nil {
		return PresentRequest{}, fmt.Errorf("store: dismiss rule request: %w", err)
	}
	return r, nil
}

// closeParkedPresentRulesTx closes every rule request of the member still
// waiting for Save rule and clears its reason, body and payload hash: a
// Forget leaves no unsaved copy of a rule's words.
func closeParkedPresentRulesTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, _ []memstore.PurgedEntry) error {
	if _, err := tx.ExecContext(ctx, `UPDATE present_requests SET state = 'closed', closed_at = ?, reason = '', body = '{}', payload_hash = ''
		WHERE member_id = ? AND kind = 'rule' AND state = 'parked'`, time.Now().Unix(), member); err != nil {
		return fmt.Errorf("store: close waiting rule requests: %w", err)
	}
	return nil
}

// parkedPresentRules is every rule request of the member waiting for Save
// rule.
func (d *DB) parkedPresentRules(ctx context.Context, member domain.MemberID) ([]PresentRequest, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+presentRequestColumns+` FROM present_requests
		WHERE member_id = ? AND kind = 'rule' AND state = 'parked' ORDER BY created_at, id`, member)
	if err != nil {
		return nil, fmt.Errorf("store: waiting rule requests: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PresentRequest
	for rows.Next() {
		r, serr := scanPresentRequest(rows)
		if serr != nil {
			return nil, fmt.Errorf("store: waiting rule requests: %w", serr)
		}
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: waiting rule requests: %w", err)
	}
	return out, nil
}

// PresentRuleRequestsOfEntry is every saved rule request of the member
// naming a rule kept in entry id or its lineage, and every rule request of
// the member waiting for Save rule: the requests a Forget of that entry
// closes.
func (d *DB) PresentRuleRequestsOfEntry(ctx context.Context, member domain.MemberID, id string) ([]PresentRequest, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	lineage, err := memoryLineageTx(ctx, tx, member, id)
	if err != nil {
		return nil, err
	}
	var rules []string
	for _, e := range lineage {
		ids, rerr := ruleIDsOfEntryTx(ctx, tx, member, e.ID)
		if rerr != nil {
			return nil, rerr
		}
		rules = append(rules, ids...)
	}
	if err = tx.Rollback(); err != nil {
		return nil, err
	}
	out, err := d.parkedPresentRules(ctx, member)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		reqs, qerr := d.PresentRuleRequestsNaming(ctx, member, rule)
		if qerr != nil {
			return nil, qerr
		}
		out = append(out, reqs...)
	}
	return out, nil
}

// SavedPresentRule is the member's rule request id once its rule is saved;
// any other request, and one Forget closed, reads as missing.
func (d *DB) SavedPresentRule(ctx context.Context, member domain.MemberID, id string) (PresentRequest, error) {
	return d.presentRequest(ctx, "saved rule request", "member_id = ? AND id = ? AND kind = 'rule' AND state = 'shown'", member, id)
}

// ParkedPresentRule is ParkedPresentRuleTx outside a write.
func (d *DB) ParkedPresentRule(ctx context.Context, member domain.MemberID, id, hash string) (PresentRequest, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PresentRequest{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return ParkedPresentRuleTx(ctx, tx, member, id, hash)
}

// AddMemberRuleFromRequest saves w from the member's rule request id, still
// parked under hash, and marks the request shown naming the rule and the
// nearest predicate it offered, in one transaction.
func (d *DB) AddMemberRuleFromRequest(ctx context.Context, w RuleWrite, id, hash string, nearest json.RawMessage) (*MemberRule, PresentRequest, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, PresentRequest{}, err
	}
	defer func() { _ = tx.Rollback() }()
	req, err := ParkedPresentRuleTx(ctx, tx, w.Member, id, hash)
	if err != nil {
		return nil, PresentRequest{}, err
	}
	r, err := d.addMemberRuleTx(ctx, tx, w)
	if err != nil {
		return nil, PresentRequest{}, err
	}
	body, err := json.Marshal(struct {
		RuleID  string          `json:"rule_id"`
		Nearest json.RawMessage `json:"nearest,omitempty"`
	}{r.ID, nearest})
	if err != nil {
		return nil, PresentRequest{}, err
	}
	if err = SavePresentRuleTx(ctx, tx, w.Member, id, string(body)); err != nil {
		return nil, PresentRequest{}, err
	}
	return r, req, tx.Commit()
}
