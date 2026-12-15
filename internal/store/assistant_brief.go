package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// AssistantBriefStore keeps when each member last saw their brief and
// counts the sessions it shows.
type AssistantBriefStore interface {
	// AssistantBriefSeen is when the member last saw the brief; zero when
	// never.
	AssistantBriefSeen(ctx context.Context, member domain.MemberID) (time.Time, error)
	// SetAssistantBriefSeen keeps the later of the stored time and at.
	SetAssistantBriefSeen(ctx context.Context, member domain.MemberID, at time.Time) error
	// AssistantBriefRuns counts the member's own sessions that finished at
	// or after since, and lists their live sessions stopped at a usage
	// limit.
	AssistantBriefRuns(ctx context.Context, member domain.MemberID, since time.Time) (int, []domain.RunID, error)
}

func (d *DB) AssistantBriefSeen(ctx context.Context, member domain.MemberID) (time.Time, error) {
	var at int64
	err := d.db.QueryRowContext(ctx, `SELECT brief_seen_at FROM assistant_settings WHERE member_id = ?`, member).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) || err == nil && at == 0 {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("store: read when the brief was seen: %w", err)
	}
	return time.Unix(at, 0).UTC(), nil
}

func (d *DB) SetAssistantBriefSeen(ctx context.Context, member domain.MemberID, at time.Time) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO assistant_settings (member_id, brief_seen_at, updated_at) VALUES (?, ?, unixepoch())
		 ON CONFLICT(member_id) DO UPDATE SET brief_seen_at = max(brief_seen_at, excluded.brief_seen_at), updated_at = excluded.updated_at`,
		member, at.Unix())
	if err != nil {
		return fmt.Errorf("store: record when the brief was seen: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) AssistantBriefRuns(ctx context.Context, member domain.MemberID, since time.Time) (int, []domain.RunID, error) {
	from, err := encodeTime(since)
	if err != nil {
		return 0, nil, fmt.Errorf("store: count the brief's sessions: %w", err)
	}
	var terminal, live []any
	for _, s := range domain.AllRunStatuses {
		if s.Terminal() {
			terminal = append(terminal, string(s))
		} else {
			live = append(live, string(s))
		}
	}
	var finished int
	if err = d.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM runs WHERE member_id = ? AND finished_at >= ? AND status IN (?`+strings.Repeat(", ?", len(terminal)-1)+`)`,
		append([]any{member, from}, terminal...)...).Scan(&finished); err != nil {
		return 0, nil, fmt.Errorf("store: count the finished sessions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx,
		`SELECT id FROM runs WHERE member_id = ? AND substr(reason, 1, ?) = ? AND status IN (?`+strings.Repeat(", ?", len(live)-1)+`) ORDER BY created_at`,
		append([]any{member, len(domain.UsageLimitReasonPrefix), domain.UsageLimitReasonPrefix}, live...)...)
	if err != nil {
		return 0, nil, fmt.Errorf("store: list the sessions at a usage limit: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	var limited []domain.RunID
	for rows.Next() {
		var id domain.RunID
		if err = rows.Scan(&id); err != nil {
			return 0, nil, fmt.Errorf("store: list the sessions at a usage limit: %w", err)
		}
		limited = append(limited, id)
	}
	if err = rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("store: list the sessions at a usage limit: %w", err)
	}
	return finished, limited, nil
}
