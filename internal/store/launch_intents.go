package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ErrTooManyWaiting refuses a launch intent while its member has the most
// open ones allowed, and ErrTooManyWaitingToday one past the most a member
// may make in a day.
var (
	ErrTooManyWaiting      = errors.New("store: too many launches already wait")
	ErrTooManyWaitingToday = errors.New("store: too many launches waited in the last day")
)

// LaunchIntentStore keeps the launches that wait for room.
type LaunchIntentStore interface {
	// CreateLaunchIntent records in as waiting under a new session ID.
	// A member's open intent under the same key is returned instead, with
	// existing true. With maxOpen open intents of the member already it is
	// ErrTooManyWaiting, and with maxDaily of any state made in the last
	// day ErrTooManyWaitingToday.
	CreateLaunchIntent(ctx context.Context, in *domain.LaunchIntent, maxOpen, maxDaily int) (intent *domain.LaunchIntent, existing bool, err error)
	// GetLaunchIntent returns the intent without its stored request,
	// which only the attempt that starts it reads, with
	// LaunchIntentRequest.
	GetLaunchIntent(ctx context.Context, id domain.RunID) (*domain.LaunchIntent, error)
	LaunchIntentRequest(ctx context.Context, id domain.RunID) (*domain.LaunchIntent, error)
	// LaunchIntentByKey returns the member's latest intent under key.
	LaunchIntentByKey(ctx context.Context, member domain.MemberID, key string) (*domain.LaunchIntent, error)
	// LaunchIntents lists the open intents, and with endedSince not zero
	// those that ended since without a session, the oldest first; member
	// "" lists every member's.
	LaunchIntents(ctx context.Context, member domain.MemberID, endedSince time.Time) ([]*domain.LaunchIntent, error)
	// ClaimLaunchIntent moves a waiting intent to starting for one attempt.
	// ErrConflict when it is not waiting.
	ClaimLaunchIntent(ctx context.Context, id domain.RunID, at time.Time) error
	// ReleaseLaunchIntent returns a starting intent to waiting with the
	// refusal its attempt got. failed counts an attempt that failed on
	// something other than room; one refused for room clears the count.
	// ErrConflict when it is not starting.
	ReleaseLaunchIntent(ctx context.Context, id domain.RunID, refusal string, failed bool) error
	// EndLaunchIntent moves an open intent to cancelled or expired, with
	// why. ErrConflict when it is not open.
	EndLaunchIntent(ctx context.Context, id domain.RunID, to domain.LaunchIntentState, reason string, at time.Time) error
	// RefuseLaunchIntent ends refused the intent an attempt claimed as
	// member. ErrConflict when it is not starting or is another member's
	// now: only the attempt that claimed it, as who it is, refuses it.
	RefuseLaunchIntent(ctx context.Context, id domain.RunID, member domain.MemberID, reason string, at time.Time) error
	// CreateRunForIntent creates the intent's session and marks the intent
	// started in one transaction.
	// ErrConflict, with nothing written, when the intent is not starting.
	CreateRunForIntent(ctx context.Context, r *domain.Run) error
	// RecoverLaunchIntents settles the intents a stopped server left
	// starting: started when the session exists, waiting otherwise.
	RecoverLaunchIntents(ctx context.Context) error
	// PassLaunchIntents counts one more launch admitted ahead of every
	// waiting intent, and returns how many it passed.
	PassLaunchIntents(ctx context.Context) (int64, error)
	// OpenLaunchIntents counts the intents of every member that wait or
	// are being tried.
	OpenLaunchIntents(ctx context.Context) (int, error)
	// PruneLaunchIntents deletes the intents that ended before before.
	PruneLaunchIntents(ctx context.Context, before time.Time) error
}

const launchIntentCols = `id, member_id, workspace_id, idempotency_key, method, params, harness, task, base_commit, base_branch, base_source, base_checked_at, via, connector, device, state, refusal,
	attempts, failures, passed, created_at, attempted_at, ended_at, limits, in_person, working_branch, start_pr`

// launchIntentMetaCols are launchIntentCols without the stored request.
var launchIntentMetaCols = strings.Replace(launchIntentCols, " params,", " '' AS params,", 1)

func scanLaunchIntent(row interface{ Scan(...any) error }) (*domain.LaunchIntent, error) {
	var in domain.LaunchIntent
	var params, limits, startPR string
	var created, attempted, checked int64
	var ended sql.NullInt64
	if err := row.Scan(&in.ID, &in.MemberID, &in.WorkspaceID, &in.IdempotencyKey, &in.Method, &params, &in.Harness, &in.Task, &in.Base.Commit, &in.Base.Branch, &in.Base.Source, &checked, &in.Via, &in.Connector, &in.Device,
		&in.State, &in.Refusal, &in.Attempts, &in.Failures, &in.Passed, &created, &attempted, &ended, &limits, &in.InPerson, &in.Base.WorkingBranch, &startPR); err != nil {
		return nil, err
	}
	if startPR != "" {
		if err := json.Unmarshal([]byte(startPR), &in.Base.StartPR); err != nil {
			return nil, fmt.Errorf("store: launch intent %s: read its pull request: %w", in.ID, err)
		}
	}
	if limits != "" {
		if err := json.Unmarshal([]byte(limits), &in.Limits); err != nil {
			return nil, fmt.Errorf("store: launch intent %s: read its limits: %w", in.ID, err)
		}
	}
	in.Params = []byte(params)
	in.CreatedAt, in.AttemptedAt, in.Base.CheckedAt = time.Unix(0, created).UTC(), time.Unix(0, attempted).UTC(), time.Unix(0, checked).UTC()
	if ended.Valid {
		at := time.Unix(0, ended.Int64).UTC()
		in.EndedAt = &at
	}
	return &in, nil
}

func (d *DB) CreateLaunchIntent(ctx context.Context, in *domain.LaunchIntent, maxOpen, maxDaily int) (*domain.LaunchIntent, bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("store: create launch intent: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	if in.IdempotencyKey != "" {
		prior, scanErr := scanLaunchIntent(tx.QueryRowContext(ctx, `SELECT `+launchIntentCols+` FROM launch_intents
			WHERE member_id = ? AND idempotency_key = ? AND state IN ('waiting', 'starting')`, in.MemberID, in.IdempotencyKey))
		if scanErr == nil {
			return prior, true, nil
		}
		if !errors.Is(scanErr, sql.ErrNoRows) {
			return nil, false, fmt.Errorf("store: create launch intent: %w", scanErr)
		}
	}
	var open int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM launch_intents WHERE member_id = ? AND state IN ('waiting', 'starting')`, in.MemberID).Scan(&open); err != nil {
		return nil, false, fmt.Errorf("store: create launch intent: %w", err)
	}
	if open >= maxOpen {
		return nil, false, ErrTooManyWaiting
	}
	id, ts, err := prepareCreate("run", in.CreatedAt)
	if err != nil {
		return nil, false, err
	}
	// Cancelled and ended ones are kept a while, so the member's rows of
	// the last day are bounded too.
	var recent int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM launch_intents WHERE member_id = ? AND created_at > ?`, in.MemberID, ts.Add(-24*time.Hour).UnixNano()).Scan(&recent); err != nil {
		return nil, false, fmt.Errorf("store: create launch intent: %w", err)
	}
	if recent >= maxDaily {
		return nil, false, ErrTooManyWaitingToday
	}
	var limits []byte
	if in.Limits != nil {
		if limits, err = json.Marshal(in.Limits); err != nil {
			return nil, false, fmt.Errorf("store: create launch intent: %w", err)
		}
	}
	startPR, err := jsonText(in.Base.StartPR, "")
	if err != nil {
		return nil, false, fmt.Errorf("store: launch pull request: %w", err)
	}
	out := *in
	out.ID, out.CreatedAt, out.AttemptedAt, out.State = domain.RunID(id), ts, ts, domain.IntentWaiting
	if _, err := tx.ExecContext(ctx, `INSERT INTO launch_intents (`+launchIntentCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, ?, ?, NULL, ?, ?, ?, ?)`,
		out.ID, out.MemberID, out.WorkspaceID, out.IdempotencyKey, out.Method, string(out.Params), out.Harness, out.Task, out.Base.Commit, out.Base.Branch, out.Base.Source, out.Base.CheckedAt.UTC().UnixNano(), out.Via, out.Connector, out.Device,
		out.State, out.Refusal, ts.UnixNano(), ts.UnixNano(), string(limits), out.InPerson, out.Base.WorkingBranch, startPR); err != nil {
		return nil, false, fmt.Errorf("store: create launch intent: %w", mapConstraint(err, ErrNotFound))
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("store: create launch intent: %w", err)
	}
	return &out, false, nil
}

func (d *DB) GetLaunchIntent(ctx context.Context, id domain.RunID) (*domain.LaunchIntent, error) {
	return d.launchIntent(ctx, id, launchIntentMetaCols)
}

func (d *DB) LaunchIntentRequest(ctx context.Context, id domain.RunID) (*domain.LaunchIntent, error) {
	return d.launchIntent(ctx, id, launchIntentCols)
}

func (d *DB) launchIntent(ctx context.Context, id domain.RunID, cols string) (*domain.LaunchIntent, error) {
	in, err := scanLaunchIntent(d.db.QueryRowContext(ctx, `SELECT `+cols+` FROM launch_intents WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: launch %s", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("store: launch intent: %w", err)
	}
	return in, nil
}

func (d *DB) LaunchIntentByKey(ctx context.Context, member domain.MemberID, key string) (*domain.LaunchIntent, error) {
	in, err := scanLaunchIntent(d.db.QueryRowContext(ctx, `SELECT `+launchIntentCols+` FROM launch_intents
		WHERE member_id = ? AND idempotency_key = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`, member, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: launch under idempotency key %q", ErrNotFound, key)
	}
	if err != nil {
		return nil, fmt.Errorf("store: launch intent: %w", err)
	}
	return in, nil
}

func (d *DB) LaunchIntents(ctx context.Context, member domain.MemberID, endedSince time.Time) ([]*domain.LaunchIntent, error) {
	ended := int64(-1)
	if !endedSince.IsZero() {
		ended = endedSince.UTC().UnixNano()
	}
	// The stored requests stay on disk: a list of every open launch is read
	// at each pass, and a try reads its own.
	rows, err := d.db.QueryContext(ctx, `SELECT `+launchIntentMetaCols+` FROM launch_intents
		WHERE (?1 = '' OR member_id = ?1) AND (state IN ('waiting', 'starting') OR (?2 >= 0 AND state <> 'started' AND ended_at >= ?2))
		ORDER BY created_at, rowid`, member, ended)
	if err != nil {
		return nil, fmt.Errorf("store: launch intents: %w", err)
	}
	defer rows.Close() //nolint:errcheck // rows.Err is checked
	var out []*domain.LaunchIntent
	for rows.Next() {
		in, scanErr := scanLaunchIntent(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("store: launch intents: %w", scanErr)
		}
		out = append(out, in)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: launch intents: %w", err)
	}
	return out, nil
}

func (d *DB) moveLaunchIntent(ctx context.Context, what string, id domain.RunID, query string, args ...any) error {
	if err := notFoundOnZeroRows(d.db.ExecContext(ctx, query, args...)); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: launch %s is not in the state to %s", ErrConflict, id, what)
		}
		return fmt.Errorf("store: %s launch intent: %w", what, err)
	}
	return nil
}

func (d *DB) ClaimLaunchIntent(ctx context.Context, id domain.RunID, at time.Time) error {
	return d.moveLaunchIntent(ctx, "claim", id,
		`UPDATE launch_intents SET state = 'starting', attempts = attempts + 1, attempted_at = ? WHERE id = ? AND state = 'waiting'`, at.UTC().UnixNano(), id)
}

func (d *DB) ReleaseLaunchIntent(ctx context.Context, id domain.RunID, refusal string, failed bool) error {
	return d.moveLaunchIntent(ctx, "release", id,
		`UPDATE launch_intents SET state = 'waiting', refusal = ?1, failures = CASE WHEN ?2 THEN failures + 1 ELSE 0 END WHERE id = ?3 AND state = 'starting'`,
		refusal, failed, id)
}

func (d *DB) EndLaunchIntent(ctx context.Context, id domain.RunID, to domain.LaunchIntentState, reason string, at time.Time) error {
	if to != domain.IntentCancelled && to != domain.IntentExpired {
		return fmt.Errorf("store: end launch intent: %q is not an ending anyone but an attempt may give", to)
	}
	return d.moveLaunchIntent(ctx, "end", id,
		`UPDATE launch_intents SET state = ?, refusal = ?, params = '', ended_at = ? WHERE id = ? AND state IN ('waiting', 'starting')`, to, reason, at.UTC().UnixNano(), id)
}

func (d *DB) RefuseLaunchIntent(ctx context.Context, id domain.RunID, member domain.MemberID, reason string, at time.Time) error {
	return d.moveLaunchIntent(ctx, "refuse", id,
		`UPDATE launch_intents SET state = 'refused', refusal = ?, params = '', ended_at = ? WHERE id = ? AND state = 'starting' AND member_id = ?`,
		reason, at.UTC().UnixNano(), id, member)
}

func (d *DB) CreateRunForIntent(ctx context.Context, r *domain.Run) error {
	if r == nil || r.ID == "" {
		return errors.New("store: create an intent's session: id is required")
	}
	return d.createRun(ctx, r, true, func(tx *sql.Tx) error {
		// The request is the session's from here: a deleted session must
		// not leave its task behind.
		// Only as the member the intent is now: a merge during the try
		// gave it to another, who is tried next.
		res, err := tx.ExecContext(ctx, `UPDATE launch_intents SET state = 'started', refusal = '', params = '', task = '', ended_at = ? WHERE id = ? AND state = 'starting' AND member_id = ?`,
			time.Now().UTC().UnixNano(), r.ID, r.MemberID)
		if err != nil {
			return fmt.Errorf("start launch intent: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("%w: launch %s is no longer starting", ErrConflict, r.ID)
		}
		return nil
	})
}

func (d *DB) RecoverLaunchIntents(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE launch_intents SET state = 'started', refusal = '', params = '', task = '', ended_at = ?
		WHERE state = 'starting' AND id IN (SELECT id FROM visible_runs)`, time.Now().UTC().UnixNano()); err != nil {
		return fmt.Errorf("store: recover launch intents: %w", err)
	}
	if _, err := d.db.ExecContext(ctx, `UPDATE launch_intents SET state = 'waiting' WHERE state = 'starting'`); err != nil {
		return fmt.Errorf("store: recover launch intents: %w", err)
	}
	// A server stopped after a start and before its key's receipt named the
	// session: the receipt must, before the started intent is deleted.
	if _, err := d.db.ExecContext(ctx, `UPDATE run_launch_receipts SET run_id = i.id FROM launch_intents i
		WHERE i.state = 'started' AND i.idempotency_key <> '' AND run_launch_receipts.member_id = i.member_id
			AND run_launch_receipts.idempotency_key = i.idempotency_key AND run_launch_receipts.run_id = ''`); err != nil {
		return fmt.Errorf("store: recover launch intents: bind receipts: %w", err)
	}
	return nil
}

func (d *DB) PassLaunchIntents(ctx context.Context) (int64, error) {
	res, err := d.db.ExecContext(ctx, `UPDATE launch_intents SET passed = passed + 1 WHERE state = 'waiting'`)
	if err != nil {
		return 0, fmt.Errorf("store: pass launch intents: %w", err)
	}
	return res.RowsAffected()
}

func (d *DB) OpenLaunchIntents(ctx context.Context) (int, error) {
	var n int
	if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM launch_intents WHERE state IN ('waiting', 'starting')`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count open launch intents: %w", err)
	}
	return n, nil
}

func (d *DB) PruneLaunchIntents(ctx context.Context, before time.Time) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM launch_intents WHERE ended_at < ?`, before.UTC().UnixNano()); err != nil {
		return fmt.Errorf("store: prune launch intents: %w", err)
	}
	return nil
}
