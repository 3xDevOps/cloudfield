package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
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
	// QuestionID is the question a recommend names.
	QuestionID string
	ItemSeq    int64
	CreatedAt  time.Time
	ClosedAt   time.Time
}

const presentRequestColumns = `id, member_id, workspace_id, kind, idempotency_key, payload_hash, subject, reason, body, state,
	refusal, refusal_limit, origin, context_level, item_seq, created_at, closed_at, question_id`

func scanPresentRequest(row interface{ Scan(...any) error }) (PresentRequest, error) {
	var r PresentRequest
	var created int64
	var seq, closed sql.NullInt64
	var question sql.NullString
	if err := row.Scan(&r.ID, &r.MemberID, &r.WorkspaceID, &r.Kind, &r.Key, &r.PayloadHash, &r.Subject, &r.Reason, &r.Body, &r.State,
		&r.Refusal, &r.RefusalLimit, &r.Origin, &r.ContextLevel, &seq, &created, &closed, &question); err != nil {
		return PresentRequest{}, err
	}
	r.ItemSeq, r.QuestionID = seq.Int64, question.String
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

// PresentRequestByKey is the member's request stored under key, or cleared
// from under it.
func (d *DB) PresentRequestByKey(ctx context.Context, member domain.MemberID, key string) (PresentRequest, error) {
	return d.presentRequest(ctx, "present request by key", `member_id = ? AND idempotency_key IN (?, ?)`, member, key, clearedKey(key))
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
// is ErrConflict. A shown recommend marks, in the same transaction, the
// member's unrevealed pick of its question seen, hidden or not: the person
// read a recommendation before answering, so the answer takes no part in
// the agreement record.
func (d *DB) AddPresentRequest(ctx context.Context, r *PresentRequest) error {
	id, err := newID("prs")
	if err != nil {
		return err
	}
	var question any
	if r.QuestionID != "" {
		question = r.QuestionID
	}
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		if _, txErr := tx.ExecContext(ctx, `INSERT INTO present_requests (id, member_id, workspace_id, kind, idempotency_key, payload_hash, subject,
			reason, body, state, refusal, refusal_limit, origin, context_level, created_at, question_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, r.MemberID, r.WorkspaceID, r.Kind, r.Key, r.PayloadHash, r.Subject, r.Reason, r.Body, r.State, r.Refusal, r.RefusalLimit,
			r.Origin, r.ContextLevel, r.CreatedAt.Unix(), question); txErr != nil {
			return txErr
		}
		if r.Kind != "recommend" || r.State != "shown" || r.QuestionID == "" {
			return nil
		}
		_, txErr := tx.ExecContext(ctx, `UPDATE assistant_picks SET seen = 1 WHERE member_id = ? AND item_key = ? AND revealed_at IS NULL`,
			r.MemberID, shadow.QuestionItem(r.QuestionID))
		return txErr
	})
	if err != nil {
		return fmt.Errorf("store: add present request: %w", mapConstraint(err, ErrNotFound))
	}
	r.ID = id
	return nil
}

// Recommendation is one shown recommend: the option the member's Assistant
// recommended on a question at a version.
type Recommendation struct {
	QuestionID string
	Version    int
	Option     string
}

// Recommendations are the member's shown recommends on questions, newest
// first.
func (d *DB) Recommendations(ctx context.Context, member domain.MemberID, questions []string) ([]Recommendation, error) {
	if len(questions) == 0 {
		return nil, nil
	}
	args := []any{member}
	for _, q := range questions {
		args = append(args, q)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT question_id, body FROM present_requests
		WHERE member_id = ? AND kind = 'recommend' AND state = 'shown' AND question_id IN (`+placeholders(len(questions))+`)
		ORDER BY created_at DESC, rowid DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: recommendations: %w", err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*Recommendation, error) {
		var rec Recommendation
		var body string
		if scanErr := row.Scan(&rec.QuestionID, &body); scanErr != nil {
			return nil, scanErr
		}
		var b struct {
			Version int    `json:"version"`
			Option  string `json:"option"`
		}
		if decodeErr := json.Unmarshal([]byte(body), &b); decodeErr != nil {
			return nil, fmt.Errorf("recommend body: %w", decodeErr)
		}
		rec.Version, rec.Option = b.Version, b.Option
		return &rec, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: recommendations: %w", err)
	}
	recs := make([]Recommendation, len(out))
	for i, rec := range out {
		recs[i] = *rec
	}
	return recs, nil
}

// SettlePresentRequest stores what was decided for the member's request
// while it held its key: its state, reason, body and refusal. Only a
// request still reserved under r's payload hash is settled; one a Dismiss
// or Forget cleared meanwhile reads as missing.
func (d *DB) SettlePresentRequest(ctx context.Context, r PresentRequest) error {
	res, err := d.db.ExecContext(ctx, `UPDATE present_requests SET state = ?, reason = ?, body = ?, refusal = ?, refusal_limit = ?
		WHERE member_id = ? AND id = ? AND state = 'parked' AND payload_hash = ? AND payload_hash <> ''`,
		r.State, r.Reason, r.Body, r.Refusal, r.RefusalLimit, r.MemberID, r.ID, r.PayloadHash)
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

// clearRequest clears what a rule request held of its caller's text: its
// reason, body and payload hash. rekeyClearedTx then replaces its key.
const clearRequest = `reason = '', body = '{}', payload_hash = ''`

// clearedKey is the key a cleared request keeps in place of key, which may
// repeat the words: a newline, which no caller key may hold, then key's
// sha256, so a retry with key still finds the request.
func clearedKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "\n" + hex.EncodeToString(sum[:])
}

// rekeyClearedTx gives each request rs just cleared its cleared key.
func rekeyClearedTx(ctx context.Context, tx *sql.Tx, rs []PresentRequest) error {
	for i := range rs {
		if strings.HasPrefix(rs[i].Key, "\n") {
			continue
		}
		rs[i].Key = clearedKey(rs[i].Key)
		if _, err := tx.ExecContext(ctx, `UPDATE present_requests SET idempotency_key = ? WHERE id = ?`, rs[i].Key, rs[i].ID); err != nil {
			return fmt.Errorf("store: rekey cleared request %s: %w", rs[i].ID, err)
		}
	}
	return nil
}

func scanPresentRequests(rows *sql.Rows, op string) ([]PresentRequest, error) {
	defer func() { _ = rows.Close() }()
	var out []PresentRequest
	for rows.Next() {
		r, err := scanPresentRequest(rows)
		if err != nil {
			return nil, fmt.Errorf("store: %s: %w", op, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	return out, nil
}

func ruleIDList(ruleIDs []string) string {
	return `json_extract(CASE WHEN json_valid(body) THEN body END, '$.rule_id') IN (?` + strings.Repeat(", ?", len(ruleIDs)-1) + `)`
}

// ClosePresentRulesTx closes every rule request of the member whose body
// names one of ruleIDs and clears it, so no copy of a forgotten rule's
// words stays. It returns the requests closed.
func ClosePresentRulesTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleIDs []string, now time.Time) ([]PresentRequest, error) {
	if len(ruleIDs) == 0 {
		return nil, nil
	}
	args := []any{now.Unix(), member}
	for _, id := range ruleIDs {
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx, `UPDATE present_requests SET state = 'closed', closed_at = ?, `+clearRequest+`
		WHERE member_id = ? AND kind = 'rule' AND `+ruleIDList(ruleIDs)+` RETURNING `+presentRequestColumns, args...)
	if err != nil {
		return nil, fmt.Errorf("store: close present rule requests: %w", err)
	}
	closed, err := scanPresentRequests(rows, "close present rule requests")
	if err != nil {
		return nil, err
	}
	return closed, rekeyClearedTx(ctx, tx, closed)
}

// closeForgottenRuleRequestsTx closes, in a Forget's transaction, every
// rule request of the member still waiting for Save rule and every saved
// one naming one of ruleIDs, clearing each. It returns exactly the
// requests it changed, whose chips the Forget replaces.
func closeForgottenRuleRequestsTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleIDs []string, now time.Time) ([]PresentRequest, error) {
	args := []any{now.Unix(), member}
	saved := ""
	if len(ruleIDs) > 0 {
		saved = ` OR (state = 'shown' AND ` + ruleIDList(ruleIDs) + `)`
		for _, id := range ruleIDs {
			args = append(args, id)
		}
	}
	rows, err := tx.QueryContext(ctx, `UPDATE present_requests SET state = 'closed', closed_at = ?, `+clearRequest+`
		WHERE member_id = ? AND kind = 'rule' AND (state = 'parked'`+saved+`) RETURNING `+presentRequestColumns, args...)
	if err != nil {
		return nil, fmt.Errorf("store: close forgotten rule requests: %w", err)
	}
	closed, err := scanPresentRequests(rows, "close forgotten rule requests")
	if err != nil {
		return nil, err
	}
	return closed, rekeyClearedTx(ctx, tx, closed)
}

// DismissPresentRule marks the member's rule request id dismissed while it
// waits for Save rule and clears it. A request the member already
// dismissed is returned as it is; any other request, saved or not the
// member's, reads as missing.
func (d *DB) DismissPresentRule(ctx context.Context, member domain.MemberID, id string) (PresentRequest, error) {
	var r PresentRequest
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `UPDATE present_requests SET state = 'dismissed', closed_at = ?, `+clearRequest+`
			WHERE member_id = ? AND id = ? AND kind = 'rule' AND state = 'parked' RETURNING `+presentRequestColumns,
			time.Now().Unix(), member, id)
		if err != nil {
			return err
		}
		got, err := scanPresentRequests(rows, "dismiss rule request")
		if err != nil || len(got) == 0 {
			return err
		}
		r = got[0]
		return rekeyClearedTx(ctx, tx, got)
	})
	if err != nil {
		return PresentRequest{}, fmt.Errorf("store: dismiss rule request: %w", err)
	}
	if r.ID == "" {
		return d.presentRequest(ctx, "dismiss rule request", "member_id = ? AND id = ? AND kind = 'rule' AND state = 'dismissed'", member, id)
	}
	return r, nil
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
