package store

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TypedMemory returns the live notes member typed, by any id merged into
// theirs, oldest first. A non-nil workspaces keeps only the notes in those
// workspaces that the reach rule of SearchMemory keeps.
func (d *DB) TypedMemory(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID) ([]*Memory, error) {
	where, args := `m.source = 'member' AND COALESCE(NULLIF(author.merged_into, ''), m.author_member_id) = ? AND `+memoryLive, []any{member}
	if workspaces != nil {
		reach, err := reachArgs(workspaces)
		if err != nil {
			return nil, fmt.Errorf("store: read the notes of %s: %w", member, err)
		}
		where += ` AND m.workspace_id IN (SELECT value FROM json_each(?)) AND ` + memoryReached
		args = append(append(args, reach[0]), reach...)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+memoryCols+` FROM memory m`+memoryJoins+` WHERE `+where+` ORDER BY m.created_at, m.rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the notes of %s: %w", member, err)
	}
	return collect(rows, scanMemory)
}
