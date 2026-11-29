package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// AutoAllowRow is a person's choice for one session: answer its agent's
// permission requests without a person, or ask. On the off row a handoff
// writes Source is handoff and Client empty, and so is SetBy, unless the
// row ended a choice whose chooser lost the right to steer the session
// (EndRunAutoAllow): SetBy is then that chooser.
type AutoAllowRow struct {
	RunID  domain.RunID
	On     bool
	SetBy  domain.MemberID
	SetAt  time.Time
	Source string
	Client string
}

// AutoAllow is what decides for one session now. From is domain.AutoAllowSession
// for the session's own row, AutoAllowParent for a row on a session above it
// (RunID names that session) and AutoAllowMember for the setting of the
// member who owns the tree, whose id is SetBy. From is empty, and On false,
// when nothing was chosen.
type AutoAllow struct {
	AutoAllowRow
	From string
}

// AutoAllowStore keeps who chose that a session's permission requests are
// answered without a person.
type AutoAllowStore interface {
	// SetRunAutoAllow stores row for its session and removes the rows of
	// the sessions under it, which then follow it. An on row for a session
	// that has ended is ErrConflict. A launch's row never replaces a choice
	// someone made for the new session before it was written.
	SetRunAutoAllow(ctx context.Context, row AutoAllowRow) error
	// ClearRunAutoAllow removes the session's own row; ErrNotFound when it
	// has none.
	ClearRunAutoAllow(ctx context.Context, run domain.RunID) error
	// RunAutoAllow resolves run: the nearest row from it up its attached
	// parents, else the setting of the member who launched and owns every
	// session from it to the top of its tree.
	RunAutoAllow(ctx context.Context, run domain.RunID) (AutoAllow, error)
	// EndRunAutoAllow ends choice, an on choice that covered run and whose
	// chooser may no longer steer it: in one transaction, while what
	// covers run is still choice, run's own row becomes off and names the
	// chooser. ErrConflict when anything else covers run by then. The rows
	// of the sessions under run stay: those that followed run now ask, and
	// a choice of their own is judged on its own.
	EndRunAutoAllow(ctx context.Context, run domain.RunID, choice AutoAllow, at time.Time) error
	// AutoAllowCandidates lists the Enhanced sessions an on choice may
	// cover, whatever their status, since a closed one can be reopened: an
	// on row of their own or in their tree, or the member setting of the
	// member who launched and owns them. It may list some it does not
	// cover; RunAutoAllow decides.
	AutoAllowCandidates(ctx context.Context) ([]domain.RunID, error)
	// MemberAutoAllow is member's own setting, with RunID empty and On
	// false when they have not chosen it for all their sessions.
	MemberAutoAllow(ctx context.Context, member domain.MemberID) (AutoAllowRow, error)
	// SetMemberAutoAllow turns row.SetBy's setting on or off. Turning it on
	// keeps an earlier choice as it was and removes the off rows that
	// member set on running sessions they own, except on a subsession,
	// which follows its parent, and except a handoff's off, which includes
	// one EndRunAutoAllow wrote. An off on a session that is not running
	// stays: nobody is there to be told it went.
	SetMemberAutoAllow(ctx context.Context, row AutoAllowRow) error
	// MemberAutoAllowReach counts the running Enhanced sessions turning
	// the member's setting on covers: the ones they launched and own, less
	// those a handoff or another member's choice keeps asking.
	MemberAutoAllowReach(ctx context.Context, member domain.MemberID) (int, error)
}

// autoAllowOffAtHandoff runs with every transfer of a session: the new
// owner did not choose it, and their own setting covers only sessions they
// launched.
const autoAllowOffAtHandoff = `INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client) VALUES (?, 'off', '', ?, 'handoff', '')
	ON CONFLICT (run_id) DO UPDATE SET state = 'off', set_by = '', set_at = excluded.set_at, source = 'handoff', client = ''`

// autoAllowOffDetached runs before a transfer detaches the subsessions that
// stay with the old owner: they followed the session, so they keep asking
// or not as it did, and no member setting takes over unasked.
const autoAllowOffDetached = `INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client)
	SELECT c.run_id, 'off', '', ?3, 'handoff', '' FROM run_children c JOIN visible_runs r ON r.id = c.run_id
	WHERE c.parent_run_id = ?1 AND c.detached = 0 AND c.owner_member_id <> ?2
	ON CONFLICT (run_id) DO UPDATE SET state = 'off', set_by = '', set_at = excluded.set_at, source = 'handoff', client = ''`

// endAutoAllow runs with every write of a session's status: a person's
// choice to stop asking lasts until the session ends, and one to keep
// asking stays for a reopen. A failed or interrupted session is one a
// restart can leave and reopen.
func endAutoAllow(ctx context.Context, tx *sql.Tx, run domain.RunID, status domain.RunStatus) error {
	if status != domain.RunCompleted && status != domain.RunMerged && status != domain.RunAbandoned {
		return nil
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM run_auto_allow WHERE run_id = ? AND state = 'on'`, run)
	return err
}

const attachedBelow = `WITH RECURSIVE below(id) AS (
	SELECT run_id FROM run_children WHERE parent_run_id = ?1 AND detached = 0
	UNION
	SELECT c.run_id FROM below b JOIN run_children c ON c.parent_run_id = b.id AND c.detached = 0)`

func (d *DB) SetRunAutoAllow(ctx context.Context, row AutoAllowRow) error {
	at, err := encodeTime(row.SetAt)
	if err != nil {
		return fmt.Errorf("store: set session auto allow: %w", err)
	}
	state := "off"
	if row.On {
		state = "on"
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: set session auto allow: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	// Closing a session removes its on row in the transaction that ends
	// it, so one written after that would wait for a reopen.
	res, err := tx.ExecContext(ctx,
		`INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client)
		 SELECT ?1, ?2, ?3, ?4, ?5, ?6 WHERE ?2 = 'off' OR NOT EXISTS (
			SELECT 1 FROM visible_runs WHERE id = ?1 AND status IN (`+terminalStatuses+`))
		 ON CONFLICT (run_id) DO UPDATE SET state = excluded.state, set_by = excluded.set_by,
			set_at = excluded.set_at, source = excluded.source, client = excluded.client
			WHERE excluded.source <> 'launch'`,
		row.RunID, state, row.SetBy, at, row.Source, row.Client)
	if err != nil {
		return fmt.Errorf("store: set session auto allow: %w", mapConstraint(err, ErrNotFound))
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("store: set session auto allow: %w", err)
	} else if n == 0 {
		if row.Source == domain.AutoAllowSourceLaunch {
			return tx.Commit()
		}
		return fmt.Errorf("%w: store: set session auto allow: session %s has ended", ErrConflict, row.RunID)
	}
	if _, err := tx.ExecContext(ctx, attachedBelow+` DELETE FROM run_auto_allow WHERE run_id IN (SELECT id FROM below)`, row.RunID); err != nil {
		return fmt.Errorf("store: set session auto allow: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: set session auto allow: %w", err)
	}
	return nil
}

func (d *DB) ClearRunAutoAllow(ctx context.Context, run domain.RunID) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx, `DELETE FROM run_auto_allow WHERE run_id = ?`, run))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: clear session auto allow: %w", err)
	}
	return err
}

func (d *DB) RunAutoAllow(ctx context.Context, run domain.RunID) (AutoAllow, error) {
	// One snapshot for the rows and the member setting: a choice made
	// between two reads must not combine into one nobody made.
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AutoAllow{}, fmt.Errorf("store: session auto allow: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read only
	return runAutoAllow(ctx, tx, run)
}

func (d *DB) EndRunAutoAllow(ctx context.Context, run domain.RunID, choice AutoAllow, at time.Time) error {
	n, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: end session auto allow: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: end session auto allow: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	now, err := runAutoAllow(ctx, tx, run)
	if err != nil {
		return err
	}
	if !choice.On || now != choice {
		return fmt.Errorf("%w: store: end session auto allow: session %s's choice changed since it was read", ErrConflict, run)
	}
	// A session passing out of its chooser's reach is recorded like a
	// handoff, with whose reach: set_by is the chooser, where a handoff's
	// is empty. Turning the member setting on never removes a handoff row.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client) VALUES (?1, 'off', ?2, ?3, 'handoff', '')
		 ON CONFLICT (run_id) DO UPDATE SET state = 'off', set_by = ?2, set_at = ?3, source = 'handoff', client = ''`,
		run, choice.SetBy, n); err != nil {
		return fmt.Errorf("store: end session auto allow: %w", mapConstraint(err, ErrNotFound))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: end session auto allow: %w", err)
	}
	return nil
}

func (d *DB) AutoAllowCandidates(ctx context.Context) ([]domain.RunID, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT r.id FROM visible_runs r WHERE r.acp = 1 AND r.mode <> 'headless' AND (
			EXISTS (SELECT 1 FROM run_auto_allow a WHERE a.run_id = r.id AND a.state = 'on')
			OR EXISTS (SELECT 1 FROM member_auto_allow m WHERE m.member_id = r.member_id AND r.home_member_id = r.member_id)
			OR EXISTS (SELECT 1 FROM run_children c JOIN run_auto_allow a ON a.state = 'on'
				AND (a.run_id = c.root_run_id OR a.run_id IN (SELECT t.run_id FROM run_children t WHERE t.root_run_id = c.root_run_id))
				WHERE c.run_id = r.id))
		 ORDER BY r.created_at, r.rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: auto allow candidates: %w", err)
	}
	defer rows.Close() //nolint:errcheck // closed and checked below, or an error is already returned
	var out []domain.RunID
	for rows.Next() {
		var id domain.RunID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: auto allow candidates: %w", err)
		}
		out = append(out, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("store: auto allow candidates: %w", err)
	}
	return out, nil
}

func runAutoAllow(ctx context.Context, tx *sql.Tx, run domain.RunID) (AutoAllow, error) {
	rows, err := tx.QueryContext(ctx,
		`WITH RECURSIVE chain(id, depth) AS (
			SELECT ?1, 0
			UNION ALL
			SELECT c.parent_run_id, chain.depth + 1 FROM chain JOIN run_children c ON c.run_id = chain.id
			WHERE c.parent_run_id <> '' AND c.detached = 0 AND chain.depth < 64)
		 SELECT chain.id, chain.depth, runs.member_id, COALESCE(runs.home_member_id, ''), a.state, a.set_by, a.set_at, a.source, a.client
		 FROM chain JOIN visible_runs AS runs ON runs.id = chain.id LEFT JOIN run_auto_allow a ON a.run_id = chain.id
		 ORDER BY chain.depth`, run)
	if err != nil {
		return AutoAllow{}, fmt.Errorf("store: session auto allow: %w", err)
	}
	defer rows.Close() //nolint:errcheck // closed and checked below, or an error is already returned
	var owner domain.MemberID
	oneOwner, found := true, false
	for rows.Next() {
		var (
			id                    domain.RunID
			depth                 int
			member, home          domain.MemberID
			state, source, client sql.NullString
			setBy                 sql.NullString
			at                    sql.NullInt64
		)
		if err = rows.Scan(&id, &depth, &member, &home, &state, &setBy, &at, &source, &client); err != nil {
			return AutoAllow{}, fmt.Errorf("store: session auto allow: %w", err)
		}
		if state.Valid {
			out := AutoAllow{From: domain.AutoAllowSession, AutoAllowRow: AutoAllowRow{RunID: id, On: state.String == "on",
				SetBy: domain.MemberID(setBy.String), SetAt: decodeTime(at.Int64), Source: source.String, Client: client.String}}
			if depth > 0 {
				out.From = domain.AutoAllowParent
			}
			return out, nil
		}
		if !found {
			owner, found = member, true
		}
		oneOwner = oneOwner && member == owner && home == owner
	}
	if err = rows.Err(); err != nil {
		return AutoAllow{}, fmt.Errorf("store: session auto allow: %w", err)
	}
	if !found {
		return AutoAllow{}, ErrNotFound
	}
	if !oneOwner {
		return AutoAllow{}, nil
	}
	if err = rows.Close(); err != nil {
		return AutoAllow{}, fmt.Errorf("store: session auto allow: %w", err)
	}
	setting, err := memberAutoAllow(ctx, tx, owner)
	if err != nil || !setting.On {
		return AutoAllow{}, err
	}
	return AutoAllow{From: domain.AutoAllowMember, AutoAllowRow: setting}, nil
}

func (d *DB) MemberAutoAllow(ctx context.Context, member domain.MemberID) (AutoAllowRow, error) {
	return memberAutoAllow(ctx, d.db, member)
}

func memberAutoAllow(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, member domain.MemberID) (AutoAllowRow, error) {
	var at int64
	row := AutoAllowRow{SetBy: member, On: true}
	err := q.QueryRowContext(ctx, `SELECT set_at, source, client FROM member_auto_allow WHERE member_id = ?`, member).
		Scan(&at, &row.Source, &row.Client)
	if errors.Is(err, sql.ErrNoRows) {
		return AutoAllowRow{}, nil
	}
	if err != nil {
		return AutoAllowRow{}, fmt.Errorf("store: member auto allow: %w", err)
	}
	row.SetAt = decodeTime(at)
	return row, nil
}

func (d *DB) SetMemberAutoAllow(ctx context.Context, row AutoAllowRow) error {
	if !row.On {
		if _, err := d.db.ExecContext(ctx, `DELETE FROM member_auto_allow WHERE member_id = ?`, row.SetBy); err != nil {
			return fmt.Errorf("store: set member auto allow: %w", err)
		}
		return nil
	}
	n, err := encodeTime(row.SetAt)
	if err != nil {
		return fmt.Errorf("store: set member auto allow: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: set member auto allow: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO member_auto_allow (member_id, set_at, source, client) VALUES (?, ?, ?, ?) ON CONFLICT (member_id) DO NOTHING`,
		row.SetBy, n, row.Source, row.Client); err != nil {
		return fmt.Errorf("store: set member auto allow: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM run_auto_allow WHERE state = 'off' AND source <> 'handoff' AND set_by = ?1
		 AND run_id IN (SELECT id FROM visible_runs WHERE member_id = ?1 AND status IN ('`+string(domain.RunRunning)+`', '`+string(domain.RunNeedsAttention)+`'))
		 AND run_id NOT IN (SELECT run_id FROM run_children WHERE detached = 0 AND parent_run_id <> '')`, row.SetBy); err != nil {
		return fmt.Errorf("store: set member auto allow: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: set member auto allow: %w", err)
	}
	return nil
}

func (d *DB) MemberAutoAllowReach(ctx context.Context, member domain.MemberID) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM visible_runs r
		 WHERE r.member_id = ?1 AND r.home_member_id = ?1 AND r.acp = 1 AND r.mode <> 'headless'
			AND r.status IN ('`+string(domain.RunRunning)+`', '`+string(domain.RunNeedsAttention)+`')
			AND NOT EXISTS (
				SELECT 1 FROM run_children c JOIN visible_runs p ON p.id = c.parent_run_id
				LEFT JOIN run_auto_allow own ON own.run_id = r.id LEFT JOIN run_auto_allow up ON up.run_id = p.id
				WHERE c.run_id = r.id AND c.detached = 0 AND (p.member_id <> ?1 OR p.home_member_id IS NOT ?1
					OR own.state = 'off' OR own.state IS NULL AND up.state = 'off' AND (up.source = 'handoff' OR up.set_by <> ?1)))
			AND NOT EXISTS (
				SELECT 1 FROM run_auto_allow a WHERE a.run_id = r.id AND a.state = 'off' AND (a.source = 'handoff' OR a.set_by <> ?1))`, member).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: member auto allow reach: %w", err)
	}
	return n, nil
}
