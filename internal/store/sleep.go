package store

import (
	"context"
	"fmt"
	"time"
)

// SleepHolds reports the stored work a stopped server would miss or leave
// unfinished, one line each, empty when there is none: schedules, web request
// triggers, whose tools cannot wake a stopped server, watches
// that are still checked or whose result or notice is not delivered yet,
// notices waiting for a digest, launches and subsessions that wait to
// start, calls to worker hosts without an answer, active connectors and
// questions that time out.
func (d *DB) SleepHolds(ctx context.Context, now time.Time) ([]string, error) {
	at, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: read what holds the server awake: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `
		SELECT 'schedules (scheduled launches)', COUNT(*) FROM schedules
		UNION ALL SELECT 'web request triggers', COUNT(*) FROM triggers
		UNION ALL SELECT 'watches still being checked', COUNT(*) FROM watches WHERE `+evaluable+`
		UNION ALL SELECT 'watch results not delivered yet', COUNT(*) FROM watches WHERE wait_delivery_next_at IS NOT NULL
		UNION ALL SELECT 'watch notices not sent yet', COUNT(*) FROM watch_notifications n JOIN watches w ON w.id = n.watch_id
			WHERE n.push_state <> 'none' AND (w.state <> 'paused' OR n.push_state = 'withdraw')
		UNION ALL SELECT 'notices waiting for a digest', COUNT(*) FROM push_digest
		UNION ALL SELECT 'launches waiting to start', COUNT(*) FROM launch_intents WHERE state IN ('waiting', 'starting')
		UNION ALL SELECT 'subsessions waiting to start', COUNT(*) FROM run_children WHERE state IN ('queued', 'launching')
		UNION ALL SELECT 'calls to worker hosts without an answer', COUNT(*) FROM host_ops WHERE state IN (?, ?)
		UNION ALL SELECT 'connectors', COUNT(*) FROM connectors WHERE refresh_expires_at > ? AND `+connectorDeviceActive+`
		UNION ALL SELECT 'questions with a deadline', COUNT(*) FROM questions
			WHERE state = 'open' AND deadline IS NOT NULL
			  AND run_id IN (SELECT id FROM visible_runs WHERE `+liveRunStatus+`)`,
		HostOpSent, HostOpUnknown, at)
	if err != nil {
		return nil, fmt.Errorf("store: read what holds the server awake: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var holds []string
	for rows.Next() {
		var what string
		var n int
		if err = rows.Scan(&what, &n); err != nil {
			return nil, fmt.Errorf("store: read what holds the server awake: %w", err)
		}
		if n > 0 {
			holds = append(holds, fmt.Sprintf("%d %s", n, what))
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read what holds the server awake: %w", err)
	}
	return holds, nil
}
