package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Trigger lets one tool launch a template with a web request. A template
// has at most one per provider. MemberID is the member who created it:
// every launch is theirs and re-checked against their current role.
//
// WorkspaceID and Template are read from the owning template on every read
// and ignored on write.
type Trigger struct {
	ID          string
	TemplateID  string
	WorkspaceID domain.WorkspaceID
	Template    string
	Provider    string
	MemberID    domain.MemberID
	// HourlyLimit bounds the sessions it starts in any hour.
	HourlyLimit int
	CreatedAt   time.Time
	// LastRequestAt is when it last took a request with the key it has now.
	LastRequestAt *time.Time
}

// TriggerState is what became of a request that asked for a session.
type TriggerState string

const (
	// TriggerQueued waits for its session to start.
	TriggerQueued TriggerState = "queued"
	// TriggerLaunched started RunID.
	TriggerLaunched TriggerState = "launched"
	// TriggerLimited came over the trigger's hourly limit.
	TriggerLimited TriggerState = "limited"
	// TriggerWithdrawn was resolved before its session started.
	TriggerWithdrawn TriggerState = "withdrawn"
	// TriggerFailed could not start a session; Error says why.
	TriggerFailed TriggerState = "failed"
)

// TriggerRequest is one problem a tool reported, with every repeat of it
// that joined. Title, Link and Details are the tool's text.
type TriggerRequest struct {
	ID        string
	TriggerID string
	// GroupKey names the problem to its tool; requests with the same one
	// are repeats. Empty never repeats.
	GroupKey string
	Title    string
	Link     string
	// Details is the request as JSON, kept only while queued: the
	// session's task has it from then on.
	Details string
	State   TriggerState
	Error   string
	// RunID is reserved when the request is queued, and again when that
	// session ended before its agent started.
	RunID    domain.RunID
	Seen     int
	Resolved bool
	// WokenAt is when the problem's return last woke its session.
	WokenAt *time.Time
	// CreatedAt is the first request, LastAt the latest that joined it.
	CreatedAt time.Time
	LastAt    time.Time
}

// ErrTriggerOwner refuses a guarded save or delete of a trigger another
// member created.
var ErrTriggerOwner = errors.New("store: trigger belongs to another member")

// TriggerStore keeps web request triggers and what they took.
type TriggerStore interface {
	// SaveTrigger creates the trigger of t's template and provider, or
	// replaces its member and limit, filling in t.ID and t.CreatedAt.
	// Unless replaceAny, it replaces only a trigger t.MemberID created and
	// returns ErrTriggerOwner for another member's.
	SaveTrigger(ctx context.Context, t *Trigger, replaceAny bool) error
	GetTrigger(ctx context.Context, id string) (*Trigger, error)
	// ListTriggers returns a workspace's triggers by template and provider.
	ListTriggers(ctx context.Context, workspace domain.WorkspaceID) ([]*Trigger, error)
	// DeleteTrigger removes a workspace's trigger. A non-empty owner limits
	// it to one owner created; another member's returns ErrTriggerOwner.
	DeleteTrigger(ctx context.Context, workspace domain.WorkspaceID, id string, owner domain.MemberID) error
	// MarkTriggerRequest records when the trigger last took a request, nil
	// for never.
	MarkTriggerRequest(ctx context.Context, id string, at *time.Time) error

	// AddTriggerRequest stores r, filling in r.ID, and drops the trigger's
	// oldest requests past the newest keep of its limited ones and the
	// newest keep of the others: a flood over the limit cannot push out
	// what the limit counts. A queued one is never dropped.
	AddTriggerRequest(ctx context.Context, r *TriggerRequest, keep int) error
	// UpdateTriggerRequest writes r's state, error, details, seen, resolved,
	// woken_at and last_at.
	UpdateTriggerRequest(ctx context.Context, r *TriggerRequest) error
	// ReserveTriggerRun gives a queued request another session to start.
	ReserveTriggerRun(ctx context.Context, id string, run domain.RunID) error
	// SettleTriggerRequest writes how a request's start ended, dropping its
	// details unless it still waits, and returns it. A request resolved
	// while it waits is withdrawn. at is when the limit counts the session
	// of a launched one from.
	SettleTriggerRequest(ctx context.Context, id string, state TriggerState, text string, at time.Time) (*TriggerRequest, error)
	// LatestTriggerRequest is the trigger's newest request of group.
	LatestTriggerRequest(ctx context.Context, trigger, group string) (*TriggerRequest, error)
	// CountTriggerRequests counts the trigger's limited requests first made
	// after since with limited, and otherwise what its limit counts: every
	// queued one, each launched after since and any other made after it.
	CountTriggerRequests(ctx context.Context, trigger string, since time.Time, limited bool) (int, error)
	// QueuedTriggerRequests returns every queued request, oldest first.
	QueuedTriggerRequests(ctx context.Context) ([]*TriggerRequest, error)
	// ListTriggerRequests returns the newest limit requests of a workspace's
	// template, across its triggers.
	ListTriggerRequests(ctx context.Context, workspace domain.WorkspaceID, template string, limit int) ([]*TriggerRequest, error)
}

const (
	triggerCols        = `g.id, g.template_id, t.workspace_id, t.name, g.provider, g.member_id, g.hourly_limit, g.created_at, g.last_request_at`
	triggerFrom        = ` FROM triggers g JOIN templates t ON t.id = g.template_id`
	triggerRequestCols = `id, trigger_id, group_key, title, link, details, state, error, run_id, seen, resolved, woken_at, created_at, last_at`
)

func (d *DB) SaveTrigger(ctx context.Context, t *Trigger, replaceAny bool) error {
	if t.TemplateID == "" || t.Provider == "" || t.MemberID == "" || t.HourlyLimit <= 0 {
		return errors.New("store: save trigger: template_id, provider, member_id and a positive hourly_limit are required")
	}
	id, ts, err := prepareCreate("trg", t.CreatedAt)
	if err != nil {
		return err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return fmt.Errorf("store: save trigger: %w", err)
	}
	var gotCreated int64
	var last *int64
	err = d.db.QueryRowContext(ctx,
		`INSERT INTO triggers (id, template_id, provider, member_id, hourly_limit, created_at, last_request_at)
		 VALUES (?, ?, ?, ?, ?, ?, NULL)
		 ON CONFLICT (template_id, provider) DO UPDATE SET
		   member_id = excluded.member_id, hourly_limit = excluded.hourly_limit
		 WHERE ? OR triggers.member_id = excluded.member_id
		 RETURNING id, created_at, last_request_at`,
		id, t.TemplateID, t.Provider, t.MemberID, t.HourlyLimit, createdAt, replaceAny,
	).Scan(&t.ID, &gotCreated, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTriggerOwner
	}
	if err != nil {
		return fmt.Errorf("store: save trigger: %w", mapConstraint(err, ErrNotFound))
	}
	t.CreatedAt, t.LastRequestAt = decodeTime(gotCreated), decodeTimePtr(last)
	return nil
}

func (d *DB) GetTrigger(ctx context.Context, id string) (*Trigger, error) {
	t, err := scanTrigger(d.db.QueryRowContext(ctx, `SELECT `+triggerCols+triggerFrom+` WHERE g.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get trigger: %w", err)
	}
	return t, nil
}

func (d *DB) ListTriggers(ctx context.Context, workspace domain.WorkspaceID) ([]*Trigger, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+triggerCols+triggerFrom+` WHERE t.workspace_id = ? ORDER BY t.name, g.provider`, workspace)
	if err != nil {
		return nil, fmt.Errorf("store: list triggers: %w", err)
	}
	return collect(rows, scanTrigger)
}

func (d *DB) DeleteTrigger(ctx context.Context, workspace domain.WorkspaceID, id string, owner domain.MemberID) error {
	t, err := d.GetTrigger(ctx, id)
	if err != nil {
		return err
	}
	if t.WorkspaceID != workspace {
		return ErrNotFound
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx,
		`DELETE FROM triggers WHERE id = ? AND (? = '' OR member_id = ?)`, id, owner, owner))
	if errors.Is(err, ErrNotFound) && owner != "" && t.MemberID != owner {
		return ErrTriggerOwner
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: delete trigger: %w", err)
	}
	return err
}

func (d *DB) MarkTriggerRequest(ctx context.Context, id string, at *time.Time) error {
	last, err := encodeTimePtr(at)
	if err != nil {
		return fmt.Errorf("store: mark trigger request: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx, `UPDATE triggers SET last_request_at = ? WHERE id = ?`, last, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: mark trigger request: %w", err)
	}
	return err
}

func (d *DB) AddTriggerRequest(ctx context.Context, r *TriggerRequest, keep int) error {
	id, ts, err := prepareCreate("req", r.CreatedAt)
	if err != nil {
		return err
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return fmt.Errorf("store: add trigger request: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: add trigger request: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO trigger_requests (`+triggerRequestCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`,
		id, r.TriggerID, r.GroupKey, r.Title, r.Link, r.Details, r.State, r.Error, r.RunID, r.Seen, r.Resolved, createdAt, createdAt,
	); err != nil {
		return fmt.Errorf("store: add trigger request: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM trigger_requests WHERE trigger_id = ?1 AND state <> 'queued' AND id IN
		   (SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY state = 'limited' ORDER BY created_at DESC, id) AS n
		      FROM trigger_requests WHERE trigger_id = ?1) WHERE n > ?2)`,
		r.TriggerID, keep); err != nil {
		return fmt.Errorf("store: drop old trigger requests: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: add trigger request: %w", err)
	}
	r.ID, r.CreatedAt, r.LastAt = id, ts, ts
	return nil
}

func (d *DB) UpdateTriggerRequest(ctx context.Context, r *TriggerRequest) error {
	last, err := encodeTime(r.LastAt)
	if err != nil {
		return fmt.Errorf("store: update trigger request: %w", err)
	}
	woken, err := encodeTimePtr(r.WokenAt)
	if err != nil {
		return fmt.Errorf("store: update trigger request: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE trigger_requests SET state = ?, error = ?, details = ?, seen = ?, resolved = ?, woken_at = ?, last_at = ? WHERE id = ?`,
		r.State, r.Error, r.Details, r.Seen, r.Resolved, woken, last, r.ID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: update trigger request: %w", err)
	}
	return err
}

func (d *DB) ReserveTriggerRun(ctx context.Context, id string, run domain.RunID) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx, `UPDATE trigger_requests SET run_id = ? WHERE id = ? AND state = 'queued'`, run, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: reserve a trigger request's session: %w", err)
	}
	return err
}

func (d *DB) SettleTriggerRequest(ctx context.Context, id string, state TriggerState, text string, at time.Time) (*TriggerRequest, error) {
	started, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: settle trigger request: %w", err)
	}
	r, err := scanTriggerRequest(d.db.QueryRowContext(ctx,
		`UPDATE trigger_requests SET error = ?2,
		   state = CASE WHEN ?1 = 'queued' AND resolved = 1 THEN 'withdrawn' ELSE ?1 END,
		   details = CASE WHEN ?1 = 'queued' AND resolved = 0 THEN details ELSE '' END,
		   started_at = CASE WHEN ?1 = 'launched' THEN ?4 END
		 WHERE id = ?3 RETURNING `+triggerRequestCols, state, text, id, started))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: settle trigger request: %w", err)
	}
	return r, nil
}

func (d *DB) LatestTriggerRequest(ctx context.Context, trigger, group string) (*TriggerRequest, error) {
	r, err := scanTriggerRequest(d.db.QueryRowContext(ctx,
		`SELECT `+triggerRequestCols+` FROM trigger_requests WHERE trigger_id = ? AND group_key = ?
		 ORDER BY created_at DESC, id LIMIT 1`, trigger, group))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: latest trigger request: %w", err)
	}
	return r, nil
}

func (d *DB) CountTriggerRequests(ctx context.Context, trigger string, since time.Time, limited bool) (int, error) {
	after, err := encodeTime(since)
	if err != nil {
		return 0, fmt.Errorf("store: count trigger requests: %w", err)
	}
	var n int
	if err = d.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM trigger_requests WHERE trigger_id = ? AND (COALESCE(started_at, created_at) > ? OR state = 'queued') AND (state = 'limited') = ?`,
		trigger, after, limited).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count trigger requests: %w", err)
	}
	return n, nil
}

func (d *DB) QueuedTriggerRequests(ctx context.Context) ([]*TriggerRequest, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+triggerRequestCols+` FROM trigger_requests WHERE state = 'queued' ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: queued trigger requests: %w", err)
	}
	return collect(rows, scanTriggerRequest)
}

func (d *DB) ListTriggerRequests(ctx context.Context, workspace domain.WorkspaceID, template string, limit int) ([]*TriggerRequest, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+triggerRequestCols+` FROM trigger_requests WHERE trigger_id IN
		   (SELECT g.id`+triggerFrom+` WHERE t.workspace_id = ? AND t.name = ?)
		 ORDER BY last_at DESC, id LIMIT ?`, workspace, template, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list trigger requests: %w", err)
	}
	return collect(rows, scanTriggerRequest)
}

func scanTrigger(row interface{ Scan(...any) error }) (*Trigger, error) {
	var (
		t         Trigger
		createdAt int64
		last      *int64
	)
	if err := row.Scan(&t.ID, &t.TemplateID, &t.WorkspaceID, &t.Template, &t.Provider, &t.MemberID,
		&t.HourlyLimit, &createdAt, &last); err != nil {
		return nil, err
	}
	t.CreatedAt, t.LastRequestAt = decodeTime(createdAt), decodeTimePtr(last)
	return &t, nil
}

func scanTriggerRequest(row interface{ Scan(...any) error }) (*TriggerRequest, error) {
	var (
		r               TriggerRequest
		createdAt, last int64
		woken           *int64
	)
	if err := row.Scan(&r.ID, &r.TriggerID, &r.GroupKey, &r.Title, &r.Link, &r.Details, &r.State, &r.Error, &r.RunID,
		&r.Seen, &r.Resolved, &woken, &createdAt, &last); err != nil {
		return nil, err
	}
	r.WokenAt, r.CreatedAt, r.LastAt = decodeTimePtr(woken), decodeTime(createdAt), decodeTime(last)
	return &r, nil
}
