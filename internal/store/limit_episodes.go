package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// LimitKind names the limit a session ran into.
type LimitKind string

const (
	// LimitMemory is the session's memory limit, in bytes: the kernel
	// killed a process of the session there.
	LimitMemory LimitKind = "memory"
	// LimitCPU is a vCPU limit the session was held at, in thousandths of
	// a vCPU.
	LimitCPU LimitKind = "cpu"
)

// LimitEpisode is a session's time at one limit of one kind. Count is how
// often it hit it, and NoticeID the one mailbox message that told its agent,
// empty until that message is written.
type LimitEpisode struct {
	RunID       domain.RunID
	WorkspaceID domain.WorkspaceID
	Kind        LimitKind
	Limit       int64
	Count       int64
	FirstAt     time.Time
	LastAt      time.Time
	NoticeID    string
}

// LimitEpisodeStore records the limits sessions ran into.
type LimitEpisodeStore interface {
	// RecordLimitEpisode adds ep.Count hits at ep.LastAt to the episode of
	// ep's session, kind and limit, creating it at the first, and returns
	// the stored episode.
	RecordLimitEpisode(ctx context.Context, ep LimitEpisode) (*LimitEpisode, error)
	// SetLimitEpisodeNotice records notice as the message that told the
	// agent of the episode of run, kind and limit.
	SetLimitEpisodeNotice(ctx context.Context, run domain.RunID, kind LimitKind, limit int64, notice string) error
	// ListLimitEpisodes returns run's limit episodes, oldest first.
	ListLimitEpisodes(ctx context.Context, run domain.RunID) ([]LimitEpisode, error)
	// ListUntoldLimitEpisodes returns every session's episodes that no
	// message has told its agent of.
	ListUntoldLimitEpisodes(ctx context.Context) ([]LimitEpisode, error)
}

func (d *DB) RecordLimitEpisode(ctx context.Context, ep LimitEpisode) (*LimitEpisode, error) {
	if ep.RunID == "" || ep.WorkspaceID == "" || ep.Count <= 0 || ep.Kind != LimitMemory && ep.Kind != LimitCPU || ep.Limit <= 0 {
		return nil, errors.New("store: record limit episode: a session, a workspace, a kind, a limit and a count are required")
	}
	at, err := encodeTime(ep.LastAt)
	if err != nil {
		return nil, fmt.Errorf("store: record limit episode: %w", err)
	}
	stored, err := scanLimitEpisode(d.db.QueryRowContext(ctx,
		`INSERT INTO limit_episodes (run_id, workspace_id, kind, limit_value, count, first_at, last_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, kind, limit_value) DO UPDATE SET count = count + excluded.count, last_at = excluded.last_at
		 RETURNING `+limitEpisodeCols,
		ep.RunID, ep.WorkspaceID, ep.Kind, ep.Limit, ep.Count, at, at))
	if err != nil {
		return nil, fmt.Errorf("store: record limit episode of %s: %w", ep.RunID, mapConstraint(err, ErrNotFound))
	}
	return stored, nil
}

func (d *DB) SetLimitEpisodeNotice(ctx context.Context, run domain.RunID, kind LimitKind, limit int64, notice string) error {
	if _, err := d.db.ExecContext(ctx,
		`UPDATE limit_episodes SET notice_id = ? WHERE run_id = ? AND kind = ? AND limit_value = ?`,
		notice, run, kind, limit); err != nil {
		return fmt.Errorf("store: record the notice of a limit episode of %s: %w", run, err)
	}
	return nil
}

func (d *DB) ListLimitEpisodes(ctx context.Context, run domain.RunID) ([]LimitEpisode, error) {
	out, err := d.limitEpisodes(ctx, `run_id = ?`, run)
	if err != nil {
		return nil, fmt.Errorf("store: limit episodes of %s: %w", run, err)
	}
	return out, nil
}

func (d *DB) ListUntoldLimitEpisodes(ctx context.Context) ([]LimitEpisode, error) {
	out, err := d.limitEpisodes(ctx, `notice_id = ''`)
	if err != nil {
		return nil, fmt.Errorf("store: untold limit episodes: %w", err)
	}
	return out, nil
}

func (d *DB) limitEpisodes(ctx context.Context, where string, args ...any) ([]LimitEpisode, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT `+limitEpisodeCols+` FROM limit_episodes WHERE `+where+` ORDER BY first_at, run_id, kind, limit_value`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only rows
	var out []LimitEpisode
	for rows.Next() {
		ep, err := scanLimitEpisode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ep)
	}
	return out, rows.Err()
}

const limitEpisodeCols = `run_id, workspace_id, kind, limit_value, count, first_at, last_at, notice_id`

func scanLimitEpisode(row interface{ Scan(...any) error }) (*LimitEpisode, error) {
	var (
		ep            LimitEpisode
		first, latest int64
	)
	if err := row.Scan(&ep.RunID, &ep.WorkspaceID, &ep.Kind, &ep.Limit, &ep.Count, &first, &latest, &ep.NoticeID); err != nil {
		return nil, err
	}
	ep.FirstAt, ep.LastAt = decodeTime(first), decodeTime(latest)
	return &ep, nil
}
