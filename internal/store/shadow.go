package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
)

var (
	_ shadow.Store        = (*DB)(nil)
	_ shadow.VerdictStore = (*DB)(nil)
)

// ErrItemClosed refuses a call on an item whose pick was revealed.
var ErrItemClosed = errors.New("the item is closed")

// RecordCall writes r in one transaction with the checks that bind it:
// the wake context of r's member and wake, whose level and trees it takes,
// and the item, which must be the member's there. An item that closed
// meanwhile is revealed with its close.
func (d *DB) RecordCall(ctx context.Context, r shadow.Row) error {
	created, err := encodeTime(r.CreatedAt)
	if err != nil {
		return fmt.Errorf("store: record shadow call: %w", err)
	}
	it := r.Item
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		var level int
		var trees string
		txErr := tx.QueryRowContext(ctx, `SELECT id, level, trees FROM assistant_contexts WHERE member_id = ? AND kind = 'wake' AND wake_id = ?`,
			it.Member, r.Wake).Scan(&r.Context, &level, &trees)
		if errors.Is(txErr, sql.ErrNoRows) {
			return shadow.ErrNotTurn
		}
		if txErr != nil {
			return txErr
		}
		r.Level = contextlevel.Level(level)
		if txErr = inWakeBatch(ctx, tx, r); txErr != nil {
			return txErr
		}
		closed, txErr := itemState(ctx, tx, it)
		if txErr != nil {
			return txErr
		}
		evidence, cites, loaded, facts, txErr := shadowJSON(r)
		if txErr != nil {
			return txErr
		}
		res, txErr := tx.ExecContext(ctx, `INSERT INTO assistant_picks
			(member_id, item_key, workspace_id, run_id, tree_id, item_version, hidden, pick, reason, call_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (member_id, item_key) DO UPDATE SET workspace_id = excluded.workspace_id, run_id = excluded.run_id,
				tree_id = excluded.tree_id, item_version = excluded.item_version, pick = excluded.pick, reason = excluded.reason,
				call_id = excluded.call_id, updated_at = excluded.updated_at
			WHERE assistant_picks.revealed_at IS NULL`,
			it.Member, it.Key, it.Workspace, it.Run, it.Tree, it.Version, boolToInt(r.Hidden), r.Pick, r.Reason, r.ID, created, created)
		if txErr != nil {
			return mapConstraint(txErr, ErrNotFound)
		}
		n, txErr := res.RowsAffected()
		if txErr != nil {
			return txErr
		}
		if n == 0 {
			return ErrItemClosed
		}
		if _, txErr = tx.ExecContext(ctx, `INSERT INTO shadow_calls (id, member_id, item_key, item_version, need, wake_id, context_id,
			context_level, context_trees, level_verdict, method, params, door, card_id, pick, reason, evidence, evidence_dropped, cites,
			cites_dropped, loaded, facts, facts_version, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, it.Member, it.Key, it.Version, r.Need, r.Wake, r.Context, r.Level.String(), trees, r.LevelVerdict.String(), r.Method,
			string(r.Params), r.Door, r.CardID, r.Pick, r.Reason, evidence, r.EvidenceDropped, cites, r.CitesDropped, loaded, facts,
			shadow.FactsVersion, created); txErr != nil {
			return txErr
		}
		if closed == nil {
			return nil
		}
		if txErr = revealPick(ctx, tx, it.Member, it.Key, *closed); txErr != nil {
			return txErr
		}
		_, txErr = tx.ExecContext(ctx, `DELETE FROM shadow_item_closes WHERE member_id = ? AND item_key = ?`, it.Member, it.Key)
		return txErr
	})
	if err != nil {
		return fmt.Errorf("store: record shadow call on %s for %s: %w", it.Key, it.Member, err)
	}
	return nil
}

// inWakeBatch checks in tx that the need r answers is one r's wake holds
// for its member: a recorded answer's own item, or a parked call's need.
func inWakeBatch(ctx context.Context, tx *sql.Tx, r shadow.Row) error {
	need := r.Need
	switch r.Door {
	case shadow.DoorPark:
	case shadow.DoorRecorded:
		kind, id, _ := strings.Cut(r.Item.Key, ":")
		need = kind + ":" + id
		if kind == "permission" {
			need = permissionNeed(id)
		}
	default:
		return nil
	}
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM member_events WHERE member_id = ? AND need_key = ? AND batch_id = ? AND state = ?)`,
		r.Item.Member, need, r.Wake, MemberEventWoken).Scan(&held); err != nil {
		return err
	}
	if !held {
		return fmt.Errorf("%s is %w", need, shadow.ErrNotThisTurn)
	}
	return nil
}

// permissionNeed is the need key of the permission request whose item id,
// after "permission:", is id.
func permissionNeed(id string) string {
	run, request, _ := strings.Cut(id, ":")
	return domain.InputNeed(domain.RunID(run), request)
}

// dropWakeCloses deletes member's logged permission closes that no live
// wake turn holds the request of: no pick can follow them.
func dropWakeCloses(ctx context.Context, tx *sql.Tx, member domain.MemberID) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM shadow_item_closes WHERE member_id = ?1 AND substr(item_key, 1, 11) = 'permission:'
		AND NOT EXISTS (SELECT 1 FROM member_events e JOIN assistant_wakes w ON w.batch_id = e.batch_id
			WHERE e.member_id = ?1 AND e.need_key = 'input:' || substr(item_key, 12) AND e.state = ?2 AND w.state IN (?3, ?4, ?5))`,
		member, MemberEventWoken, WakeClaimed, WakeStarting, WakeRunning)
	return err
}

func shadowJSON(r shadow.Row) (evidence, cites, loaded, facts string, err error) {
	for _, f := range []struct {
		dst *string
		v   any
	}{{&evidence, nonNil(r.Evidence)}, {&cites, nonNil(r.Cites)}, {&loaded, nonNil(r.Loaded)}, {&facts, nonNilFacts(r.Facts)}} {
		b, merr := json.Marshal(f.v)
		if merr != nil {
			return "", "", "", "", merr
		}
		*f.dst = string(b)
	}
	return evidence, cites, loaded, facts, nil
}

// itemState checks in tx that it is its member's, and returns its close,
// nil while it is open. An item that is not the member's, or no longer
// exists, is shadow.ErrNotYours.
func itemState(ctx context.Context, tx *sql.Tx, it shadow.Item) (*shadow.Close, error) {
	notYours := fmt.Errorf("%s is %w", it.Key, shadow.ErrNotYours)
	switch kind, id, _ := strings.Cut(it.Key, ":"); kind {
	case "question":
		var (
			on            bool
			state, answer string
			closedAt      *int64
		)
		err := tx.QueryRowContext(ctx, `SELECT q.workspace_id IN (SELECT id FROM workspaces WHERE questions = 1), q.state, q.answer, q.closed_at
			FROM questions q WHERE q.id = ? AND q.owner_member_id = ? AND q.run_id = ? AND q.workspace_id = ?
			AND q.run_id IN (SELECT id FROM visible_runs WHERE `+liveRunStatus+`)`,
			id, it.Member, it.Run, it.Workspace).Scan(&on, &state, &answer, &closedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notYours
		}
		if err != nil {
			return nil, err
		}
		if !on {
			return nil, ErrQuestionsOff
		}
		if state == "open" {
			return nil, nil
		}
		if !closeKinds[state] {
			return nil, fmt.Errorf("question %s closed as %q, which a pick does not know", id, state)
		}
		c := shadow.Close{As: state, Answer: answer, At: time.Now().UTC()}
		if closedAt != nil {
			c.At = decodeTime(*closedAt)
		}
		return &c, nil
	case "permission":
		run, _, _ := strings.Cut(id, ":")
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ? AND member_id = ? AND workspace_id = ? AND `+liveRunStatus+`)`,
			run, it.Member, it.Workspace).Scan(&owned); err != nil {
			return nil, err
		}
		if !owned || domain.RunID(run) != it.Run {
			return nil, notYours
		}
		return loggedClose(ctx, tx, it.Member, it.Key)
	case "call":
		var state string
		var decided, updated int64
		err := tx.QueryRowContext(ctx, `SELECT state, decided_at, updated_at FROM assistant_cards WHERE id = ? AND member_id = ?`,
			id, it.Member).Scan(&state, &decided, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notYours
		}
		if err != nil {
			return nil, err
		}
		as, ok := cardCloses[state]
		if !ok {
			return nil, fmt.Errorf("card %s is %q, which a pick does not know", id, state)
		}
		if as == "" {
			return nil, nil
		}
		at := decided
		if as == "withdrawn" || as == "expired" || at == 0 {
			at = updated
		}
		return &shadow.Close{As: as, Answer: as, At: time.UnixMilli(at).UTC()}, nil
	}
	return nil, fmt.Errorf("item %q is not a question, permission request or card", it.Key)
}

// cardCloses maps a card's state to the close of its call item; "" is
// still open.
var cardCloses = map[string]string{"pending": "", "approved": "approved", "running": "approved", "succeeded": "approved",
	"failed": "approved", "declined": "declined", "expired": "expired", "withdrawn": "withdrawn"}

func loggedClose(ctx context.Context, tx *sql.Tx, member domain.MemberID, key string) (*shadow.Close, error) {
	var (
		c  shadow.Close
		at int64
	)
	err := tx.QueryRowContext(ctx, `SELECT closed_as, answer, answer_actor, answer_voucher, answer_version, closed_at
		FROM shadow_item_closes WHERE member_id = ? AND item_key = ?`, member, key).Scan(&c.As, &c.Answer, &c.Actor, &c.Voucher, &c.Version, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.At = decodeTime(at)
	return &c, nil
}

// ShadowCalls lists the member's recorded wake calls, oldest first.
func (d *DB) ShadowCalls(ctx context.Context, member domain.MemberID) ([]shadow.Row, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT c.id, c.member_id, c.item_key, p.workspace_id, p.run_id, p.tree_id, c.item_version, p.hidden,
		c.wake_id, c.context_id, c.context_level, c.context_trees, c.level_verdict, c.method, c.params, c.door, c.card_id, c.need, c.pick, c.reason,
		c.evidence, c.evidence_dropped, c.cites, c.cites_dropped, c.loaded, c.facts, c.created_at
		FROM shadow_calls c JOIN assistant_picks p ON p.member_id = c.member_id AND p.item_key = c.item_key
		WHERE c.member_id = ? ORDER BY c.created_at, c.rowid`, member)
	if err != nil {
		return nil, fmt.Errorf("store: shadow calls of %s: %w", member, err)
	}
	out, err := collect(rows, scanShadowCall)
	if err != nil {
		return nil, fmt.Errorf("store: shadow calls of %s: %w", member, err)
	}
	calls := make([]shadow.Row, len(out))
	for i, c := range out {
		calls[i] = *c
	}
	return calls, nil
}

func scanShadowCall(row interface{ Scan(...any) error }) (*shadow.Row, error) {
	var (
		r                                shadow.Row
		level, verdict                   string
		trees, params, ev, ci, lo, facts string
		hidden                           int
		created                          int64
	)
	if err := row.Scan(&r.ID, &r.Item.Member, &r.Item.Key, &r.Item.Workspace, &r.Item.Run, &r.Item.Tree, &r.Item.Version, &hidden,
		&r.Wake, &r.Context, &level, &trees, &verdict, &r.Method, &params, &r.Door, &r.CardID, &r.Need, &r.Pick, &r.Reason,
		&ev, &r.EvidenceDropped, &ci, &r.CitesDropped, &lo, &facts, &created); err != nil {
		return nil, err
	}
	var err error
	if r.Level, err = contextlevel.ParseLevel(level); err != nil {
		return nil, err
	}
	if verdict == contextlevel.Card.String() {
		r.LevelVerdict = contextlevel.Card
	}
	r.Params, r.Hidden, r.CreatedAt = json.RawMessage(params), hidden == 1, decodeTime(created)
	for _, f := range []struct {
		src string
		dst any
	}{{trees, &r.Trees}, {ev, &r.Evidence}, {ci, &r.Cites}, {lo, &r.Loaded}, {facts, &r.Facts}} {
		if err := json.Unmarshal([]byte(f.src), f.dst); err != nil {
			return nil, fmt.Errorf("shadow call %s: %w", r.ID, err)
		}
	}
	return &r, nil
}

const pickCols = `p.member_id, p.item_key, p.workspace_id, p.run_id, p.tree_id, p.item_version, p.hidden, p.pick, p.reason, p.call_id,
	c.evidence, c.wake_id, c.context_level, c.level_verdict, c.door, c.card_id,
	p.revealed_at, p.closed_as, p.answer, p.answer_actor, p.agreement, p.created_at, p.updated_at`

const pickFrom = ` FROM assistant_picks p JOIN shadow_calls c ON c.id = p.call_id `

func scanPick(row interface{ Scan(...any) error }) (*shadow.PickRow, error) {
	var (
		p                  shadow.PickRow
		hidden             int
		ev, level, verdict string
		revealed           *int64
		created, updated   int64
	)
	if err := row.Scan(&p.Item.Member, &p.Item.Key, &p.Item.Workspace, &p.Item.Run, &p.Item.Tree, &p.Item.Version, &hidden, &p.Pick,
		&p.Reason, &p.CallID, &ev, &p.Wake, &level, &verdict, &p.Door, &p.CardID,
		&revealed, &p.ClosedAs, &p.Answer, &p.Actor, &p.Agreement, &created, &updated); err != nil {
		return nil, err
	}
	var err error
	if p.Level, err = contextlevel.ParseLevel(level); err != nil {
		return nil, err
	}
	if verdict == contextlevel.Card.String() {
		p.Verdict = contextlevel.Card
	}
	if err := json.Unmarshal([]byte(ev), &p.Evidence); err != nil {
		return nil, fmt.Errorf("pick %s evidence: %w", p.Item.Key, err)
	}
	p.Hidden, p.RevealedAt, p.CreatedAt, p.UpdatedAt = hidden == 1, decodeTimePtr(revealed), decodeTime(created), decodeTime(updated)
	return &p, nil
}

func (d *DB) Picks(ctx context.Context, member domain.MemberID, keys []string) (map[string]shadow.PickRow, error) {
	out := map[string]shadow.PickRow{}
	if len(keys) == 0 {
		return out, nil
	}
	args := []any{member}
	for _, k := range keys {
		args = append(args, k)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+pickCols+pickFrom+`WHERE p.member_id = ? AND p.item_key IN (?`+
		strings.Repeat(", ?", len(keys)-1)+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: picks of %s: %w", member, err)
	}
	picks, err := collect(rows, scanPick)
	if err != nil {
		return nil, fmt.Errorf("store: picks of %s: %w", member, err)
	}
	for _, p := range picks {
		out[p.Item.Key] = *p
	}
	return out, nil
}

func (d *DB) ListPicks(ctx context.Context, member domain.MemberID, q shadow.ListQuery) ([]shadow.PickRow, string, error) {
	where := []string{"p.member_id = ?"}
	args := []any{member}
	if q.Workspace != "" {
		where, args = append(where, "p.workspace_id = ?"), append(args, q.Workspace)
	}
	if q.Open != nil {
		if *q.Open {
			where = append(where, "p.revealed_at IS NULL")
		} else {
			where = append(where, "p.revealed_at IS NOT NULL")
		}
	}
	if !q.Since.IsZero() {
		since, err := encodeTime(q.Since)
		if err != nil {
			return nil, "", fmt.Errorf("store: list picks: %w", err)
		}
		where, args = append(where, "p.updated_at >= ?"), append(args, since)
	}
	if q.Before != "" {
		at, key, ok := strings.Cut(q.Before, "/")
		n, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil {
			return nil, "", fmt.Errorf("store: list picks: cursor %q is not one List returned", q.Before)
		}
		where, args = append(where, "(p.updated_at, p.item_key) < (?, ?)"), append(args, n, key)
	}
	args = append(args, q.Limit+1)
	rows, err := d.db.QueryContext(ctx, `SELECT `+pickCols+pickFrom+`WHERE `+strings.Join(where, " AND ")+
		` ORDER BY p.updated_at DESC, p.item_key DESC LIMIT ?`, args...)
	if err != nil {
		return nil, "", fmt.Errorf("store: list picks of %s: %w", member, err)
	}
	picks, err := collect(rows, scanPick)
	if err != nil {
		return nil, "", fmt.Errorf("store: list picks of %s: %w", member, err)
	}
	next := ""
	if len(picks) > q.Limit {
		picks = picks[:q.Limit]
		last := picks[len(picks)-1]
		at, err := encodeTime(last.UpdatedAt)
		if err != nil {
			return nil, "", fmt.Errorf("store: list picks: %w", err)
		}
		next = strconv.FormatInt(at, 10) + "/" + last.Item.Key
	}
	out := make([]shadow.PickRow, len(picks))
	for i, p := range picks {
		out[i] = *p
	}
	return out, next, nil
}

func (d *DB) WakeItems(ctx context.Context, member domain.MemberID, wake string, doors []string) ([]shadow.WakeItem, error) {
	if len(doors) == 0 {
		return nil, nil
	}
	args := []any{member, wake}
	for _, door := range doors {
		args = append(args, door)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT item_key, door, need FROM shadow_calls WHERE member_id = ? AND wake_id = ? AND door IN (?`+
		strings.Repeat(", ?", len(doors)-1)+`) ORDER BY item_key, door, need`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: items of wake %s: %w", wake, err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*shadow.WakeItem, error) {
		var it shadow.WakeItem
		return &it, row.Scan(&it.Key, &it.Door, &it.Need)
	})
	if err != nil {
		return nil, fmt.Errorf("store: items of wake %s: %w", wake, err)
	}
	items := make([]shadow.WakeItem, len(out))
	for i, it := range out {
		items[i] = *it
	}
	return items, nil
}

// RevealPick closes the member's pick of key as c, in its own transaction.
// A permission request with no pick yet that a live wake turn of the
// member holds has its close logged, so a pick recorded after it is
// revealed with it.
func (d *DB) RevealPick(ctx context.Context, member domain.MemberID, key string, c shadow.Close) error {
	if err := d.inTx(ctx, func(tx *sql.Tx) error { return revealPick(ctx, tx, member, key, c) }); err != nil {
		return fmt.Errorf("store: reveal pick %s for %s: %w", key, member, err)
	}
	return nil
}

// revealPick closes the member's pick of key as c, in the transaction
// that closes the item. A missing or already revealed pick is left as it
// is.
func revealPick(ctx context.Context, tx *sql.Tx, member domain.MemberID, key string, c shadow.Close) error {
	if err := validClose(c); err != nil {
		return err
	}
	at, err := encodeTime(c.At)
	if err != nil {
		return err
	}
	var (
		pick    string
		version int
		seen    int
	)
	err = tx.QueryRowContext(ctx, `SELECT pick, item_version, seen FROM assistant_picks
		WHERE member_id = ? AND item_key = ? AND revealed_at IS NULL`, member, key).Scan(&pick, &version, &seen)
	picked := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if id, ok := strings.CutPrefix(key, "permission:"); ok && !picked {
		// Logged for a pick still to come: only while assistant-wake is on
		// and a live wake turn of the member holds the request; the turn's
		// end or the pick deletes it.
		_, err = tx.ExecContext(ctx, `INSERT INTO shadow_item_closes (member_id, item_key, closed_as, answer, answer_actor, answer_voucher,
			answer_version, closed_at) SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8
			WHERE EXISTS (SELECT 1 FROM assistant_context_options WHERE id = 1 AND wake = 1)
			AND EXISTS (SELECT 1 FROM member_events e JOIN assistant_wakes w ON w.batch_id = e.batch_id
				WHERE e.member_id = ?1 AND e.need_key = ?9 AND e.state = ?10 AND w.state IN (?11, ?12, ?13))
			ON CONFLICT DO NOTHING`,
			member, key, c.As, c.Answer, c.Actor, c.Voucher, c.Version, at, permissionNeed(id), MemberEventWoken, WakeClaimed, WakeStarting, WakeRunning)
		return err
	}
	if !picked {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE assistant_picks SET revealed_at = ?, closed_as = ?, answer = ?, answer_actor = ?, answer_voucher = ?,
		answer_version = ?, agreement = ?, updated_at = ? WHERE member_id = ? AND item_key = ? AND revealed_at IS NULL`,
		at, c.As, c.Answer, c.Actor, c.Voucher, c.Version, shadow.Agreement(key, pick, version, seen == 1, c), at, member, key)
	return err
}

// revealQuestions reveals the open picks of the closed questions where
// picks, in the transaction that closed them. Only the owner's own option
// or words answer from their own client is the person's; assistant says
// the Assistant gave it, and one through a connector is the connector's.
func revealQuestions(ctx context.Context, tx *sql.Tx, assistant bool, where string, args ...any) error {
	rows, err := tx.QueryContext(ctx, `SELECT q.id, q.owner_member_id, q.state, q.answer, q.answer_kind, q.answered_by, q.answered_through,
		q.answer_version, q.closed_at
		FROM questions q JOIN assistant_picks p ON p.member_id = q.owner_member_id AND p.item_key = 'question:' || q.id AND p.revealed_at IS NULL
		WHERE q.state <> 'open' AND `+where, args...)
	if err != nil {
		return fmt.Errorf("reveal picks: %w", err)
	}
	type closed struct {
		member domain.MemberID
		key    string
		c      shadow.Close
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*closed, error) {
		var (
			q                 closed
			id, kind, through string
			by                domain.MemberID
			at                *int64
		)
		if scanErr := row.Scan(&id, &q.member, &q.c.As, &q.c.Answer, &kind, &by, &through, &q.c.Version, &at); scanErr != nil {
			return nil, scanErr
		}
		q.key, q.c.At = shadow.QuestionItem(id), time.Now().UTC()
		if at != nil {
			q.c.At = decodeTime(*at)
		}
		switch {
		case assistant:
			q.c.Actor = shadow.ActorAssistant
		case through != "":
			q.c.Actor = shadow.ActorConnector
		case by == q.member && (kind == "option" || kind == "words"):
			q.c.Actor = shadow.ActorPerson
		}
		return &q, nil
	})
	if err != nil {
		return fmt.Errorf("reveal picks: %w", err)
	}
	for _, q := range out {
		if err := revealPick(ctx, tx, q.member, q.key, q.c); err != nil {
			return fmt.Errorf("reveal pick %s: %w", q.key, err)
		}
	}
	return nil
}

var closeKinds = map[string]bool{"answered": true, "answered_late": true, "answered_by_standing": true, "overruled": true,
	"defaulted": true, "dismissed": true, "withdrawn": true, "superseded": true, "cancelled": true, "approved": true, "declined": true,
	"expired": true}

func validClose(c shadow.Close) error {
	if !closeKinds[c.As] {
		return fmt.Errorf("unknown close %q", c.As)
	}
	return nil
}

func (d *DB) CallsWithoutVerdict(ctx context.Context, condition string, version, level, limit int) ([]shadow.Row, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT c.id, c.member_id, c.item_key, p.workspace_id, p.run_id, p.tree_id, c.item_version, p.hidden,
		c.wake_id, c.context_id, c.context_level, c.context_trees, c.level_verdict, c.method, c.params, c.door, c.card_id, c.need, c.pick, c.reason,
		c.evidence, c.evidence_dropped, c.cites, c.cites_dropped, c.loaded, c.facts, c.created_at
		FROM shadow_calls c JOIN assistant_picks p ON p.member_id = c.member_id AND p.item_key = c.item_key
		WHERE NOT EXISTS (SELECT 1 FROM shadow_verdicts v WHERE v.call_id = c.id AND v.authority_level = ? AND v.condition = ?
			AND v.condition_version = ?)
		ORDER BY c.created_at, c.rowid LIMIT ?`, level, condition, version, limit)
	if err != nil {
		return nil, fmt.Errorf("store: calls without a %s v%d verdict: %w", condition, version, err)
	}
	out, err := collect(rows, scanShadowCall)
	if err != nil {
		return nil, fmt.Errorf("store: calls without a %s v%d verdict: %w", condition, version, err)
	}
	calls := make([]shadow.Row, len(out))
	for i, c := range out {
		calls[i] = *c
	}
	return calls, nil
}

func (d *DB) PutVerdict(ctx context.Context, v shadow.VerdictRow) error {
	at, err := encodeTime(v.At)
	if err != nil {
		return fmt.Errorf("store: put verdict: %w", err)
	}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO shadow_verdicts (call_id, authority_level, condition, condition_version, verdict,
		reason, floor_refused, evaluated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		v.CallID, v.Level, v.Condition, v.ConditionVersion, string(v.Verdict), v.Reason, boolToInt(v.FloorRefused), at); err != nil {
		return fmt.Errorf("store: put %s v%d verdict on %s: %w", v.Condition, v.ConditionVersion, v.CallID, err)
	}
	return nil
}

// Verdicts lists a call's dry-run verdicts.
func (d *DB) Verdicts(ctx context.Context, callID string) ([]shadow.VerdictRow, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT call_id, authority_level, condition, condition_version, verdict, reason, floor_refused,
		evaluated_at FROM shadow_verdicts WHERE call_id = ? ORDER BY condition, condition_version, authority_level`, callID)
	if err != nil {
		return nil, fmt.Errorf("store: verdicts of %s: %w", callID, err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*shadow.VerdictRow, error) {
		var (
			v       shadow.VerdictRow
			verdict string
			floor   int
			at      int64
		)
		if serr := row.Scan(&v.CallID, &v.Level, &v.Condition, &v.ConditionVersion, &verdict, &v.Reason, &floor, &at); serr != nil {
			return nil, serr
		}
		v.Verdict, v.FloorRefused, v.At = shadow.Verdict(verdict), floor == 1, decodeTime(at)
		return &v, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: verdicts of %s: %w", callID, err)
	}
	vs := make([]shadow.VerdictRow, len(out))
	for i, v := range out {
		vs[i] = *v
	}
	return vs, nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func nonNilFacts(f shadow.Facts) shadow.Facts {
	if f == nil {
		return shadow.Facts{}
	}
	return f
}
