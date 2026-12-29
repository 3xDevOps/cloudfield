package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CarryRepoCI is what this server knows of whether GitHub Actions in a
// repository can write: the default GitHub reported, the scan of the
// workflow files at BaseCommit, and a workspace admin's statement.
type CarryRepoCI struct {
	Repository    string
	Default       string
	ExplicitWrite bool
	Unparsed      bool
	BaseCommit    string
	ReadBy        domain.MemberID
	ReadAt        time.Time
	Error         string
	Stated        string
	StatedBy      domain.MemberID
	StatedAt      time.Time
}

// CarryRepoCI returns ErrNotFound for a repository not yet scanned, read or
// stated.
func (d *DB) CarryRepoCI(ctx context.Context, repository string) (*CarryRepoCI, error) {
	var (
		ci                 = CarryRepoCI{Repository: repository}
		explicit, unparsed bool
		readAt             int64
		readBy, statedBy   string
		statedAt           sql.NullInt64
	)
	err := d.db.QueryRowContext(ctx, `SELECT workflow_default, explicit_write, unparsed, base_commit, read_by, read_at, error, stated, stated_by, stated_at
		FROM carry_repo_ci WHERE repository = ?`, repository).
		Scan(&ci.Default, &explicit, &unparsed, &ci.BaseCommit, &readBy, &readAt, &ci.Error, &ci.Stated, &statedBy, &statedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: carry repository ci: %w", err)
	}
	ci.ExplicitWrite, ci.Unparsed, ci.ReadBy, ci.StatedBy = explicit, unparsed, domain.MemberID(readBy), domain.MemberID(statedBy)
	if readAt > 0 {
		ci.ReadAt = time.UnixMilli(readAt).UTC()
	}
	if statedAt.Valid {
		ci.StatedAt = time.UnixMilli(statedAt.Int64).UTC()
	}
	return &ci, nil
}

// RecordCarryRepoScan keeps the scan of repository's workflow files at
// baseCommit, leaving the read and the statement.
func (d *DB) RecordCarryRepoScan(ctx context.Context, repository, baseCommit string, explicitWrite, unparsed bool) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO carry_repo_ci (repository, workflow_default, explicit_write, unparsed, base_commit, read_by, read_at)
		VALUES (?, 'unknown', ?, ?, ?, '', 0)
		ON CONFLICT (repository) DO UPDATE SET explicit_write = excluded.explicit_write, unparsed = excluded.unparsed, base_commit = excluded.base_commit`,
		repository, explicitWrite, unparsed, baseCommit)
	if err != nil {
		return fmt.Errorf("store: record carry repository scan: %w", err)
	}
	return nil
}

// RecordCarryRepoRead keeps the default GitHub reported to by's login. A
// failed read, readErr not empty, keeps the default and reader an earlier
// read stored and records only its time and readErr.
func (d *DB) RecordCarryRepoRead(ctx context.Context, repository, workflowDefault string, by domain.MemberID, at time.Time, readErr string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO carry_repo_ci (repository, workflow_default, explicit_write, unparsed, base_commit, read_by, read_at, error)
		VALUES (?, ?, 0, 0, '', ?, ?, ?)
		ON CONFLICT (repository) DO UPDATE SET
			workflow_default = CASE WHEN excluded.error = '' THEN excluded.workflow_default ELSE carry_repo_ci.workflow_default END,
			read_by = CASE WHEN excluded.error = '' THEN excluded.read_by ELSE carry_repo_ci.read_by END,
			read_at = excluded.read_at, error = excluded.error`,
		repository, workflowDefault, by, at.UnixMilli(), readErr)
	if err != nil {
		return fmt.Errorf("store: record carry repository read: %w", err)
	}
	return nil
}

// StateCarryRepoCI records a workspace admin's statement of repository's
// default, "read" or "write"; "" clears it.
func (d *DB) StateCarryRepoCI(ctx context.Context, repository, stated string, by domain.MemberID, at time.Time) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO carry_repo_ci (repository, workflow_default, explicit_write, unparsed, base_commit, read_by, read_at, stated, stated_by, stated_at)
		VALUES (?, 'unknown', 0, 0, '', '', 0, ?, ?, ?)
		ON CONFLICT (repository) DO UPDATE SET stated = excluded.stated, stated_by = excluded.stated_by, stated_at = excluded.stated_at`,
		repository, stated, by, at.UnixMilli())
	if err != nil {
		return fmt.Errorf("store: state carry repository ci: %w", err)
	}
	return nil
}
