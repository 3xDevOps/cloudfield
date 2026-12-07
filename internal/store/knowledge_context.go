package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// latestRepoDiffQuery repeats the WHERE of migration v140's partial index,
// which SQLite uses only for a query that does. A primary checkout's
// payload has no repo, so it binds NULL.
const latestRepoDiffQuery = `SELECT payload FROM events INDEXED BY idx_events_run_diff_repo
	WHERE run_id = ? AND type = 'run.diff' AND json_extract(payload, '$.repo') IS ? AND workspace_id = ?
	AND json_extract(payload, '$.not_current') IS NULL
	ORDER BY seq DESC LIMIT 1`

// ChangedFiles is every file in the latest run.diff of each of repos, a
// session's checkouts: "" for its primary one, else an extra repository's
// workspace. It reads one event per repository.
func (d *DB) ChangedFiles(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, repos []domain.WorkspaceID) ([]string, error) {
	var files []string
	for _, repo := range repos {
		var key any
		if repo != "" {
			key = string(repo)
		}
		var payload string
		err := d.db.QueryRowContext(ctx, latestRepoDiffQuery, run, key, workspace).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("store: read the latest diff of session %s: %w", run, err)
		}
		var diff struct {
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		}
		if err = json.Unmarshal([]byte(payload), &diff); err != nil {
			return nil, fmt.Errorf("store: decode the latest diff of session %s: %w", run, err)
		}
		for _, f := range diff.Files {
			files = append(files, f.Path)
		}
	}
	return files, nil
}

// MemberNames is the display name of each of ids that is a member; an id
// no member has is left out.
func (d *DB) MemberNames(ctx context.Context, ids []domain.MemberID) (map[domain.MemberID]string, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("store: read member names: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id, display_name FROM members WHERE id IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return nil, fmt.Errorf("store: read member names: %w", err)
	}
	defer func() { _ = rows.Close() }()
	names := map[domain.MemberID]string{}
	for rows.Next() {
		var id domain.MemberID
		var name string
		if err = rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("store: read member names: %w", err)
		}
		names[id] = name
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read member names: %w", err)
	}
	return names, nil
}
