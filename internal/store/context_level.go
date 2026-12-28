package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The kinds of a session tree mark the server writes: another member took
// a session's control lease, or a teammate's room message or mail reached
// a session. The schema also marks a session's earlier owner on a change
// of owner, and every tree from before marks were kept.
const (
	TreeMarkControl = "control"
	TreeMarkMessage = "message"
)

var (
	_ contextlevel.Store = (*DB)(nil)
	_ contextlevel.Trees = (*DB)(nil)
)

func (d *DB) Open(ctx context.Context, r contextlevel.Ref, start contextlevel.Seen) error {
	if err := r.Validate(); err != nil {
		return err
	}
	id, err := newID("ctx")
	if err != nil {
		return err
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return fmt.Errorf("store: open context: %w", err)
	}
	st := contextlevel.Start(start)
	trees, err := json.Marshal(nonNilTrees(st.Trees))
	if err != nil {
		return fmt.Errorf("store: open context: %w", err)
	}
	var generation *int64
	var wake *string
	if r.Kind == contextlevel.KindConversation {
		generation = &r.Generation
	} else {
		wake = &r.Wake
	}
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		if r.Kind == contextlevel.KindConversation {
			var latest sql.NullInt64
			if txErr := tx.QueryRowContext(ctx, `SELECT max(generation) FROM (
				SELECT generation FROM assistant_contexts WHERE member_id = ?1 AND kind = 'conversation'
				UNION ALL SELECT generation FROM assistant_sessions WHERE member_id = ?1)`,
				r.Member).Scan(&latest); txErr != nil {
				return txErr
			}
			if latest.Valid && latest.Int64 > r.Generation {
				return contextlevel.ErrStale
			}
			if _, txErr := tx.ExecContext(ctx, `UPDATE assistant_contexts SET ended_at = ?
				WHERE member_id = ? AND kind = 'conversation' AND ended_at IS NULL AND generation < ?`,
				now, r.Member, r.Generation); txErr != nil {
				return txErr
			}
		}
		res, txErr := tx.ExecContext(ctx, `INSERT INTO assistant_contexts
			(id, member_id, kind, generation, wake_id, level, read_level, trees, several, level_cause, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			id, r.Member, r.Kind, generation, wake, int(st.Level), int(st.ReadLevel), string(trees), boolToInt(st.Several), string(st.Cause), now)
		if txErr != nil {
			return mapConstraint(txErr, ErrNotFound)
		}
		n, txErr := res.RowsAffected()
		if txErr != nil || n == 0 {
			return txErr
		}
		top := contextlevel.State{Level: contextlevel.Person, ReadLevel: contextlevel.Person}
		return writeDrops(ctx, tx, id, top, st, start, now)
	})
	if err != nil {
		return fmt.Errorf("store: open context %+v: %w", r, err)
	}
	return nil
}

func (d *DB) Lower(ctx context.Context, r contextlevel.Ref, s contextlevel.Seen) (contextlevel.State, error) {
	if err := r.Validate(); err != nil {
		return contextlevel.State{}, err
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return contextlevel.State{}, fmt.Errorf("store: lower context: %w", err)
	}
	var next contextlevel.State
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		id, cur, txErr := scanContext(tx.QueryRowContext(ctx, `SELECT `+contextCols+` FROM assistant_contexts WHERE `+contextWhere, contextArgs(r)...))
		if errors.Is(txErr, sql.ErrNoRows) {
			return ErrNotFound
		}
		if txErr != nil {
			return txErr
		}
		next, txErr = lowerContext(ctx, tx, id, cur, s, now)
		return txErr
	})
	if err != nil {
		return contextlevel.State{}, fmt.Errorf("store: lower context %+v by %s: %w", r, s.Method, err)
	}
	return next, nil
}

// LowerOpenContexts lowers every context not yet ended by s and reports
// how many there were.
func (d *DB) LowerOpenContexts(ctx context.Context, s contextlevel.Seen) (int64, error) {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("store: lower open contexts: %w", err)
	}
	var n int64
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		n, txErr = lowerOpen(ctx, tx, s, now)
		return txErr
	})
	if err != nil {
		return 0, fmt.Errorf("store: lower open contexts by %s: %w", s.Method, err)
	}
	return n, nil
}

func lowerOpen(ctx context.Context, tx *sql.Tx, s contextlevel.Seen, now int64) (int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+contextCols+` FROM assistant_contexts WHERE ended_at IS NULL`)
	if err != nil {
		return 0, err
	}
	type open struct {
		id  string
		cur contextlevel.State
	}
	var all []open
	for rows.Next() {
		id, cur, scanErr := scanContext(rows)
		if scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		all = append(all, open{id, cur})
	}
	if err = rows.Close(); err != nil {
		return 0, err
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	for _, o := range all {
		if _, err = lowerContext(ctx, tx, o.id, o.cur, s, now); err != nil {
			return 0, err
		}
	}
	return int64(len(all)), nil
}

func (d *DB) Current(ctx context.Context, r contextlevel.Ref) (contextlevel.State, error) {
	if err := r.Validate(); err != nil {
		return contextlevel.State{}, err
	}
	_, st, err := scanContext(d.db.QueryRowContext(ctx, `SELECT `+contextCols+` FROM assistant_contexts WHERE `+contextWhere, contextArgs(r)...))
	if errors.Is(err, sql.ErrNoRows) {
		return contextlevel.Unknown, nil
	}
	if err != nil {
		return contextlevel.State{}, fmt.Errorf("store: read context %+v: %w", r, err)
	}
	return st, nil
}

func (d *DB) Drops(ctx context.Context, r contextlevel.Ref) ([]contextlevel.Drop, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT d.kind, d.level, d.method, d.ref, d.at FROM assistant_context_drops d
		JOIN assistant_contexts c ON c.id = d.context_id WHERE `+contextWhereAs("c")+` ORDER BY d.rowid`, contextArgs(r)...)
	if err != nil {
		return nil, fmt.Errorf("store: context drops %+v: %w", r, err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*contextlevel.Drop, error) {
		var dr contextlevel.Drop
		var at int64
		if txErr := row.Scan(&dr.Kind, &dr.Level, &dr.Method, &dr.Ref, &at); txErr != nil {
			return nil, txErr
		}
		dr.At = decodeTime(at)
		return &dr, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: context drops %+v: %w", r, err)
	}
	drops := make([]contextlevel.Drop, len(out))
	for i, dr := range out {
		drops[i] = *dr
	}
	return drops, nil
}

func (d *DB) TreeRuns(ctx context.Context, root domain.RunID) ([]contextlevel.TreeRun, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id, member_id FROM visible_runs
		WHERE id = ?1 OR id IN (SELECT run_id FROM run_children WHERE root_run_id = ?1) ORDER BY created_at, id`, root)
	if err != nil {
		return nil, fmt.Errorf("store: session tree %s: %w", root, err)
	}
	out, err := collect(rows, func(row interface{ Scan(...any) error }) (*contextlevel.TreeRun, error) {
		var tr contextlevel.TreeRun
		return &tr, row.Scan(&tr.ID, &tr.Member)
	})
	if err != nil {
		return nil, fmt.Errorf("store: session tree %s: %w", root, err)
	}
	runs := make([]contextlevel.TreeRun, len(out))
	for i, tr := range out {
		runs[i] = *tr
	}
	return runs, nil
}

func (d *DB) TreeMarked(ctx context.Context, root domain.RunID) (bool, error) {
	var marked bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM context_tree_marks WHERE root_run_id = ?)`, root).Scan(&marked); err != nil {
		return false, fmt.Errorf("store: session tree marks %s: %w", root, err)
	}
	return marked, nil
}

// MarkTree records that member took part in the session tree rooted at
// root, as kind. A tree's marks are never removed.
func (d *DB) MarkTree(ctx context.Context, root domain.RunID, kind string, member domain.MemberID, at time.Time) error {
	if err := markTree(ctx, d.db, root, kind, member, at); err != nil {
		return fmt.Errorf("store: mark session tree %s (%s by %s): %w", root, kind, member, err)
	}
	return nil
}

func markTree(ctx context.Context, q execer, root domain.RunID, kind string, member domain.MemberID, at time.Time) error {
	if root == "" || member == "" {
		return errors.New("a tree mark needs a root and a member")
	}
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO context_tree_marks (root_run_id, kind, member_id, at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, root, kind, member, when)
	return err
}

// markMessage marks the tree of session to when words from sender, a
// member, reach it and sender does not own it, or always when they came
// through a connector.
func markMessage(ctx context.Context, q execer, to domain.RunID, sender domain.MemberID, connector bool, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	if _, err = q.ExecContext(ctx, `INSERT INTO context_tree_marks (root_run_id, kind, member_id, at)
		SELECT COALESCE((SELECT root_run_id FROM run_children WHERE run_id = r.id), r.id), ?, ?, ?
		FROM visible_runs r WHERE r.id = ? AND (? OR r.member_id <> ?) ON CONFLICT DO NOTHING`,
		TreeMarkMessage, sender, when, to, connector, sender); err != nil {
		return fmt.Errorf("mark the session tree of %s: %w", to, err)
	}
	return nil
}

// markMail is markMessage for mail from session from: its owner sent it.
// Mail from a session no member owns marks nothing.
func markMail(ctx context.Context, tx *sql.Tx, from, to domain.RunID, at time.Time) error {
	var sender domain.MemberID
	err := tx.QueryRowContext(ctx, `SELECT member_id FROM visible_runs WHERE id = ?`, from).Scan(&sender)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the sender of mail from %s: %w", from, err)
	}
	return markMessage(ctx, tx, to, sender, false, at)
}

const contextCols = `id, level, read_level, trees, several, level_cause`

const contextWhere = `member_id = ? AND ((kind = 'conversation' AND generation = ?) OR (kind = 'wake' AND wake_id = ?))`

func contextWhereAs(alias string) string {
	return alias + `.member_id = ? AND ((` + alias + `.kind = 'conversation' AND ` + alias + `.generation = ?) OR (` +
		alias + `.kind = 'wake' AND ` + alias + `.wake_id = ?))`
}

func contextArgs(r contextlevel.Ref) []any {
	if r.Kind == contextlevel.KindConversation {
		return []any{r.Member, r.Generation, nil}
	}
	return []any{r.Member, nil, r.Wake}
}

func scanContext(row interface{ Scan(...any) error }) (string, contextlevel.State, error) {
	var (
		id      string
		st      contextlevel.State
		trees   string
		several int
	)
	if err := row.Scan(&id, &st.Level, &st.ReadLevel, &trees, &several, &st.Cause); err != nil {
		return "", st, err
	}
	if err := json.Unmarshal([]byte(trees), &st.Trees); err != nil {
		return "", st, fmt.Errorf("context %s trees: %w", id, err)
	}
	if len(st.Trees) == 0 {
		st.Trees = nil
	}
	st.Several = several == 1
	return id, st, nil
}

func lowerContext(ctx context.Context, tx *sql.Tx, id string, cur contextlevel.State, s contextlevel.Seen, now int64) (contextlevel.State, error) {
	next := contextlevel.Combine(cur, s)
	trees, err := json.Marshal(nonNilTrees(next.Trees))
	if err != nil {
		return next, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE assistant_contexts SET level_cause = CASE WHEN ?1 < level THEN ?2 ELSE level_cause END,
		level = min(level, ?1), read_level = min(read_level, ?3), trees = ?4, several = ?5 WHERE id = ?6`,
		int(next.Level), string(next.Cause), int(next.ReadLevel), string(trees), boolToInt(next.Several), id); err != nil {
		return next, err
	}
	return next, writeDrops(ctx, tx, id, cur, next, s, now)
}

func writeDrops(ctx context.Context, tx *sql.Tx, id string, cur, next contextlevel.State, s contextlevel.Seen, now int64) error {
	for _, dr := range []struct {
		kind     string
		from, to contextlevel.Level
	}{{contextlevel.DropLevel, cur.Level, next.Level}, {contextlevel.DropRead, cur.ReadLevel, next.ReadLevel}} {
		if dr.to >= dr.from {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO assistant_context_drops (context_id, kind, level, method, ref, at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, id, dr.kind, int(dr.to), s.Method, s.Ref, now); err != nil {
			return err
		}
	}
	return nil
}

func nonNilTrees(t []domain.RunID) []domain.RunID {
	if t == nil {
		return []domain.RunID{}
	}
	return t
}

// AssistantOptionsAtStart records the assistant-sandbox and assistant-wake
// options the server starts with and, when either differs from the last
// start's, lowers every open context to outside in the same step.
func (d *DB) AssistantOptionsAtStart(ctx context.Context, sandbox, wake bool) error {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return fmt.Errorf("store: record the assistant options: %w", err)
	}
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		// With no start recorded, the last options are their defaults: off.
		var was struct{ sandbox, wake bool }
		txErr := tx.QueryRowContext(ctx, `SELECT sandbox, wake FROM assistant_context_options WHERE id = 1`).Scan(&was.sandbox, &was.wake)
		if txErr != nil && !errors.Is(txErr, sql.ErrNoRows) {
			return txErr
		}
		if !wake {
			if _, txErr = tx.ExecContext(ctx, `DELETE FROM shadow_item_closes`); txErr != nil {
				return txErr
			}
		}
		if was.sandbox == sandbox && was.wake == wake {
			return nil
		}
		if _, txErr = lowerOpen(ctx, tx, contextlevel.Seen{Level: contextlevel.Outside, Method: "start"}, now); txErr != nil {
			return txErr
		}
		_, txErr = tx.ExecContext(ctx, `INSERT INTO assistant_context_options (id, sandbox, wake) VALUES (1, ?, ?)
			ON CONFLICT (id) DO UPDATE SET sandbox = excluded.sandbox, wake = excluded.wake`, sandbox, wake)
		return txErr
	})
	if err != nil {
		return fmt.Errorf("store: record the assistant options: %w", err)
	}
	return nil
}
