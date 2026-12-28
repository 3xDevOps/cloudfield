package store

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// WorkspaceNotes are the ids of the team notes and knowledge items a
// deletion of workspace removes with it, in order.
func (d *DB) WorkspaceNotes(ctx context.Context, workspace domain.WorkspaceID) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id FROM memory WHERE workspace_id = ?
		UNION SELECT id FROM knowledge_items WHERE workspace_id = ? ORDER BY id`, workspace, workspace)
	if err != nil {
		return nil, fmt.Errorf("store: list workspace notes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: list workspace notes: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RevokeGrantAt revokes member's grant in workspace only while it is at
// version, checked in the write: ErrConflict once it has moved on.
func (d *DB) RevokeGrantAt(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, version int, w GrantWriter) (*Grant, error) {
	g, err := d.writeGrant(ctx, member, workspace, &version, nil, nil, true, w)
	if err != nil {
		return nil, fmt.Errorf("store: revoke grant: %w", err)
	}
	return g, nil
}
