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

// TypedKnowledge returns the proposed and active items whose current text
// member typed, by any id merged into theirs, oldest first. A non-nil
// workspaces keeps only the items in those workspaces whose text's session
// lies within them, the reach rule TypedMemory applied to notes, so an
// export holds the notes it held before the knowledge store.
func (d *DB) TypedKnowledge(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID) ([]*KnowledgeItem, error) {
	where := `v.source = 'member' AND i.state IN ('active', 'proposed') AND COALESCE(NULLIF(author.merged_into, ''), v.author_member_id) = ?`
	args := []any{member}
	if workspaces != nil {
		reach, err := reachArgs(workspaces)
		if err != nil {
			return nil, fmt.Errorf("store: read the knowledge %s typed: %w", member, err)
		}
		where += ` AND i.workspace_id IN (SELECT value FROM json_each(?))
			AND (v.run_id = '' OR EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = v.run_id AND ` + runReached + `))`
		args = append(append(args, reach[0]), reach...)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+knowledgeCols+knowledgeFrom+` LEFT JOIN members author ON author.id = v.author_member_id
		WHERE `+where+` ORDER BY i.created_at, i.rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the knowledge %s typed: %w", member, err)
	}
	return collect(rows, scanKnowledge)
}

// GoneKnowledge is why a note of body in workspace would bring back what
// is gone there, empty when nothing is: the newest removal record of the
// same text, or item of it superseded or invalidated. A non-nil workspaces
// counts only what lies within it, and names who superseded an item only
// when the item that replaced it lies within it too.
func (d *DB) GoneKnowledge(ctx context.Context, workspace domain.WorkspaceID, body string, workspaces []domain.WorkspaceID) (string, error) {
	reached, next := `1`, `1`
	var reach []any
	if workspaces != nil {
		var err error
		if reach, err = reachArgs(workspaces); err != nil {
			return "", fmt.Errorf("store: read what is gone: %w", err)
		}
		reached, next = knowledgeReached, strings.ReplaceAll(knowledgeReached, "i.reach", "r.reach")
		reach = reach[:1]
	}
	hash := MemoryHash(body)
	args := append(append([]any{workspace, hash}, reach...), reach...)
	args = append(append(args, workspace, hash), reach...)
	var state, who, why string
	var at int64
	err := d.db.QueryRowContext(ctx, `SELECT 'removed', i.purged_at, COALESCE(NULLIF(m.display_name, ''), i.removed_by), ''
		FROM knowledge_purges i LEFT JOIN members m ON m.id = i.removed_by
		WHERE i.workspace_id = ? AND i.hash = ? AND i.reason = 'removed' AND `+reached+`
		UNION ALL
		SELECT i.state, i.updated_at, COALESCE(NULLIF(s.display_name, ''), NULLIF(i.state_by, ''),
			CASE WHEN r.id IS NULL OR NOT `+next+` THEN NULL WHEN rv.source = 'member' THEN COALESCE(NULLIF(ra.display_name, ''), rv.author_member_id)
				ELSE 'session ' || rv.run_id END, ''), i.state_reason
		FROM knowledge_items i JOIN knowledge_versions v ON v.item_id = i.id AND v.version = i.version
			LEFT JOIN members s ON s.id = i.state_by
			LEFT JOIN knowledge_items r ON r.id = i.superseded_by
			LEFT JOIN knowledge_versions rv ON rv.item_id = r.id AND rv.version = r.version
			LEFT JOIN members ra ON ra.id = rv.author_member_id
		WHERE i.workspace_id = ? AND v.hash = ? AND i.state IN ('superseded', 'invalidated') AND `+reached+`
		ORDER BY 2 DESC LIMIT 1`, args...).Scan(&state, &at, &who, &why)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: read what is gone: %w", err)
	}
	on := decodeTime(at).Format(time.DateOnly)
	switch {
	case state == "removed":
		return fmt.Sprintf("removed by %s on %s", who, on), nil
	case state == string(KnowledgeInvalidated) && why != "":
		return fmt.Sprintf("invalidated on %s (%s)", on, why), nil
	case who != "" && state == string(KnowledgeSuperseded):
		return fmt.Sprintf("superseded on %s by %s", on, who), nil
	}
	return state + " on " + on, nil
}
