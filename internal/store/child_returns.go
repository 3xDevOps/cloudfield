package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ErrRunReturned answers a message to a subsession that ended after its
// success: only its parent's resume request reaches it.
var ErrRunReturned = errors.New("the subsession ended after its success")

// ChildReturnStore persists what becomes of an attached subsession once it
// reports success. A row is written with the report, so a success from
// before the table has none.
type ChildReturnStore interface {
	// ChildReturn is run's row, or ErrNotFound.
	ChildReturn(ctx context.Context, run domain.RunID) (*domain.ChildReturn, error)
	// ChildReturnsInState lists the rows in state, oldest first: of a
	// pending or kept one only while its report stands and its subsession is
	// attached and open, and of a pending one while it has no unread request.
	ChildReturnsInState(ctx context.Context, state domain.ChildReturnState) ([]*domain.ChildReturn, error)
	// UnreturnedSuccesses lists the attached, open subsessions whose
	// published success stands and has no row: those from before returns
	// were recorded, which nothing returns on its own.
	UnreturnedSuccesses(ctx context.Context) ([]UnreturnedSuccess, error)
	// ChildReturnStands reports whether run is open and pending or kept.
	ChildReturnStands(ctx context.Context, run domain.RunID) (bool, error)
	// KeepChild records why run stays open after report, unless a later
	// report took its place, and reports whether it did.
	KeepChild(ctx context.Context, run domain.RunID, report, reason string) (bool, error)
	// RecheckChild makes a kept subsession pending again. Its reason stays
	// until the check answers.
	RecheckChild(ctx context.Context, run domain.RunID) (bool, error)
	// FinishRunReturned ends run completed with saved, the commits its
	// checkouts were proven at, in one write that is ErrConflict unless
	// report stands and is pending, the subsession is attached and no
	// request to it is undelivered. adopt first records the return of a
	// success from before returns were.
	FinishRunReturned(ctx context.Context, run domain.RunID, report, reason string, saved []domain.SavedCheckout, adopt bool, finishedAt time.Time) (RunStatusStamp, error)
	// AppendResumeMessage stores the parent's message m to a returned
	// subsession and marks the subsession resuming for it, in one write. It
	// is ErrConflict once the subsession is neither.
	AppendResumeMessage(ctx context.Context, m *RunMessage, maxUnacked int) (bool, error)
	// DropChildResume gives up the resume of run: its messages are retired
	// and it reads as returned.
	DropChildResume(ctx context.Context, run domain.RunID) error
}

// UnreturnedSuccess is a subsession of Parent that rests on success Report.
type UnreturnedSuccess struct {
	Run, Parent domain.RunID
	Report      string
}

var _ ChildReturnStore = (*DB)(nil)

// owedChild holds for the run_children row rc of an attached child that
// still owes its parent a result: an open one whose latest word is no
// success or failure report.
const owedChild = `(` + openChild + ` AND NOT ` + childReported + `)`

// noOpenRequest holds for the child_returns row cr_ret of a subsession with
// no unread mail that puts a finished session back to work.
const noOpenRequest = `NOT EXISTS (SELECT 1 FROM run_messages m WHERE m.to_run = cr_ret.run_id
	AND m.acked_at IS NULL AND m.retired_at IS NULL AND ` + reopeningMail + `)`

// standingReturn holds for the child_returns row cr_ret of an attached,
// open subsession whose report still stands.
const standingReturn = `EXISTS (SELECT 1 FROM run_children rc JOIN visible_runs live ON live.id = rc.run_id
	WHERE rc.run_id = cr_ret.run_id AND rc.detached = 0 AND live.status NOT IN (` + terminalStatuses + `) AND ` + childReported + `
		AND EXISTS (SELECT 1 FROM coord_reports own WHERE own.id = cr_ret.report_id AND own.superseded_at IS NULL))`

// openReturn is standingReturn for a row not yet returned: its subsession
// ends with no session but its own.
const openReturn = `(cr_ret.state IN ('pending', 'kept') AND ` + standingReturn + `)`

const childReturnCols = `cr_ret.run_id, cr_ret.report_id, cr_ret.state, cr_ret.reason, cr_ret.saved, cr_ret.message_id, cr_ret.updated_at`

func scanChildReturn(row interface{ Scan(...any) error }) (*domain.ChildReturn, error) {
	var (
		r     domain.ChildReturn
		saved string
		at    int64
	)
	if err := row.Scan(&r.Run, &r.Report, &r.State, &r.Reason, &saved, &r.Message, &at); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(saved), &r.Saved); err != nil {
		return nil, fmt.Errorf("decode the saved commits of subsession %s: %w", r.Run, err)
	}
	r.UpdatedAt = decodeTime(at)
	return &r, nil
}

func (d *DB) ChildReturn(ctx context.Context, run domain.RunID) (*domain.ChildReturn, error) {
	r, err := scanChildReturn(d.db.QueryRowContext(ctx, `SELECT `+childReturnCols+` FROM child_returns cr_ret WHERE cr_ret.run_id = ?`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: subsession return: %w", err)
	}
	return r, nil
}

func (d *DB) ChildReturnsInState(ctx context.Context, state domain.ChildReturnState) ([]*domain.ChildReturn, error) {
	query := `SELECT ` + childReturnCols + ` FROM child_returns cr_ret WHERE cr_ret.state = ?`
	switch state {
	case domain.ChildReturnPending:
		query += ` AND ` + standingReturn + ` AND ` + noOpenRequest
	case domain.ChildReturnKept:
		query += ` AND ` + standingReturn
	}
	rows, err := d.db.QueryContext(ctx, query+` ORDER BY cr_ret.updated_at, cr_ret.run_id`, state)
	if err != nil {
		return nil, fmt.Errorf("store: subsession returns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []*domain.ChildReturn
	for rows.Next() {
		r, err := scanChildReturn(rows)
		if err != nil {
			return nil, fmt.Errorf("store: subsession returns: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: subsession returns: %w", err)
	}
	return out, nil
}

func (d *DB) UnreturnedSuccesses(ctx context.Context) ([]UnreturnedSuccess, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT rc.run_id, rc.parent_run_id, done.id FROM run_children rc
		JOIN visible_runs live ON live.id = rc.run_id
		JOIN coord_reports done ON done.run_id = rc.run_id AND done.state = 'finalized' AND done.superseded_at IS NULL AND done.outcome = 'success' AND done.published_at IS NOT NULL
		WHERE rc.detached = 0 AND rc.state = 'started' AND live.status NOT IN (`+terminalStatuses+`) AND `+childReported+`
			AND NOT EXISTS (SELECT 1 FROM child_returns WHERE run_id = rc.run_id)
		ORDER BY rc.created_at, rc.run_id`)
	if err != nil {
		return nil, fmt.Errorf("store: unreturned successes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []UnreturnedSuccess
	for rows.Next() {
		var u UnreturnedSuccess
		if err := rows.Scan(&u.Run, &u.Parent, &u.Report); err != nil {
			return nil, fmt.Errorf("store: unreturned successes: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: unreturned successes: %w", err)
	}
	return out, nil
}

func (d *DB) ChildReturnStands(ctx context.Context, run domain.RunID) (bool, error) {
	var stands bool
	err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM child_returns cr_ret WHERE cr_ret.run_id = ? AND `+openReturn+`)`, run).Scan(&stands)
	if err != nil {
		return false, fmt.Errorf("store: subsession return stands: %w", err)
	}
	return stands, nil
}

// queueChildReturn writes, with report, that its run is to be returned: only
// for the success of an attached subsession. Another final report takes the
// row of an earlier one away.
func queueChildReturn(ctx context.Context, tx *sql.Tx, report *CoordReport, at int64) error {
	if report.Outcome != CoordOutcomeSuccess {
		_, err := tx.ExecContext(ctx, `DELETE FROM child_returns WHERE run_id = ?`, report.RunID)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO child_returns (run_id, report_id, state, updated_at)
		SELECT rc.run_id, ?, ?, ? FROM run_children rc WHERE rc.run_id = ? AND rc.detached = 0
		ON CONFLICT (run_id) DO UPDATE SET report_id = excluded.report_id, state = excluded.state, reason = '', saved = '[]',
			message_id = '', updated_at = excluded.updated_at`,
		report.ID, domain.ChildReturnPending, at, report.RunID)
	return err
}

func (d *DB) moveChildReturn(ctx context.Context, what, set, where string, args ...any) (bool, error) {
	res, err := d.db.ExecContext(ctx, `UPDATE child_returns SET `+set+` WHERE `+where, args...)
	if err != nil {
		return false, fmt.Errorf("store: %s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: %s: %w", what, err)
	}
	return n == 1, nil
}

func (d *DB) KeepChild(ctx context.Context, run domain.RunID, report, reason string) (bool, error) {
	at, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	return d.moveChildReturn(ctx, "keep subsession", `state = ?, reason = ?, updated_at = ?`, `run_id = ? AND report_id = ? AND state = ?`,
		domain.ChildReturnKept, reason, at, run, report, domain.ChildReturnPending)
}

func (d *DB) RecheckChild(ctx context.Context, run domain.RunID) (bool, error) {
	at, err := encodeTime(time.Now().UTC())
	if err != nil {
		return false, err
	}
	return d.moveChildReturn(ctx, "check subsession again", `state = ?, updated_at = ?`, `run_id = ? AND state = ?`,
		domain.ChildReturnPending, at, run, domain.ChildReturnKept)
}

func (d *DB) FinishRunReturned(ctx context.Context, run domain.RunID, report, reason string, saved []domain.SavedCheckout, adopt bool, finishedAt time.Time) (RunStatusStamp, error) {
	commits, err := json.Marshal(saved)
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: return subsession %s: %w", run, err)
	}
	at, err := encodeTime(finishedAt)
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: return subsession %s: %w", run, err)
	}
	stamp, err := d.updateRunStatus(ctx, run, domain.RunCompleted, reason, "", nil, &finishedAt, true, false, holdKept, "", "", func(tx *sql.Tx) error {
		if adopt {
			if _, adoptErr := tx.ExecContext(ctx, `INSERT INTO child_returns (run_id, report_id, state, updated_at) VALUES (?, ?, ?, ?) ON CONFLICT (run_id) DO NOTHING`,
				run, report, domain.ChildReturnPending, at); adoptErr != nil {
				return adoptErr
			}
		}
		res, claimErr := tx.ExecContext(ctx, `UPDATE child_returns AS cr_ret SET state = ?, reason = '', saved = ?, message_id = '', updated_at = ?
			WHERE cr_ret.run_id = ? AND cr_ret.report_id = ? AND cr_ret.state = ? AND `+standingReturn+` AND `+noOpenRequest,
			domain.ChildReturnReturned, string(commits), at, run, report, domain.ChildReturnPending)
		if claimErr != nil {
			return claimErr
		}
		if n, claimErr := res.RowsAffected(); claimErr != nil || n != 1 {
			return errors.Join(claimErr, ErrConflict)
		}
		return nil
	})
	if err != nil {
		return RunStatusStamp{}, fmt.Errorf("store: return subsession %s: %w", run, err)
	}
	return stamp, nil
}

func (d *DB) AppendResumeMessage(ctx context.Context, m *RunMessage, maxUnacked int) (bool, error) {
	return d.appendRunMessage(ctx, m, maxUnacked, func(tx *sql.Tx, id string, at int64) error {
		// Mail left from before the end asked for no resume. A second
		// message joins the resume under way.
		if _, err := tx.ExecContext(ctx, `UPDATE run_messages SET retired_at = ? WHERE to_run = ? AND id <> ? AND `+unreadMessage+`
			AND EXISTS (SELECT 1 FROM child_returns WHERE run_id = ? AND state = ?)`, at, m.ToRun, id, m.ToRun, domain.ChildReturnReturned); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE child_returns SET message_id = CASE WHEN state = ? THEN message_id ELSE ? END, state = ?, updated_at = ?
			WHERE run_id = ? AND state IN (?, ?)
				AND EXISTS (SELECT 1 FROM run_children rc WHERE rc.run_id = child_returns.run_id AND rc.detached = 0 AND rc.parent_run_id = ?)`,
			domain.ChildReturnResuming, id, domain.ChildReturnResuming, at, m.ToRun, domain.ChildReturnReturned, domain.ChildReturnResuming, m.FromRun)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, ErrConflict)
		}
		return nil
	})
}

func (d *DB) DropChildResume(ctx context.Context, run domain.RunID) error {
	at, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, dropErr := tx.ExecContext(ctx, `UPDATE child_returns SET state = ?, message_id = '', updated_at = ? WHERE run_id = ? AND state = ?`,
			domain.ChildReturnReturned, at, run, domain.ChildReturnResuming)
		if dropErr != nil {
			return dropErr
		}
		if n, countErr := res.RowsAffected(); countErr != nil || n != 1 {
			return errors.Join(countErr, ErrConflict)
		}
		_, dropErr = tx.ExecContext(ctx, `UPDATE run_messages SET retired_at = ? WHERE to_run = ? AND `+unreadMessage, at, run)
		return dropErr
	})
	if err != nil {
		return fmt.Errorf("store: give up the resume of subsession %s: %w", run, err)
	}
	return nil
}
