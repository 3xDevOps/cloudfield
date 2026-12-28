package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TypedKnowledge returns the proposed and active items whose current text
// member typed, by any id merged into theirs, oldest first. A non-nil
// workspaces keeps only the items in those workspaces that lie within it:
// an item no note made by its stored reach, a note's copy by the reach
// rule TypedMemory applied to notes, so an export holds the notes it held
// before the knowledge store.
func (d *DB) TypedKnowledge(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID) ([]*KnowledgeItem, error) {
	where := `v.source = 'member' AND i.state IN ('active', 'proposed') AND COALESCE(NULLIF(author.merged_into, ''), v.author_member_id) = ?`
	args := []any{member}
	if workspaces != nil {
		reach, err := reachArgs(workspaces)
		if err != nil {
			return nil, fmt.Errorf("store: read the knowledge %s typed: %w", member, err)
		}
		where += ` AND i.workspace_id IN (SELECT value FROM json_each(?)) AND (i.note_kind = '' AND ` + knowledgeReached + `
			OR i.note_kind <> '' AND (v.run_id = '' OR EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = v.run_id AND ` + runReached + `)))`
		args = append(append(args, reach[0], reach[0]), reach...)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+knowledgeCols+knowledgeFrom+` LEFT JOIN members author ON author.id = v.author_member_id
		WHERE `+where+` ORDER BY i.created_at, i.rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the knowledge %s typed: %w", member, err)
	}
	return collect(rows, scanKnowledge)
}

// KnowledgeMatch is what a note's text meets in a workspace: a live item
// no note made (State "live", with ItemID), a removal record ("removed",
// By the member who removed it), or a superseded or invalidated item, By
// the member recorded as moving it there, Why its recorded reason.
type KnowledgeMatch struct {
	ItemID string
	State  string
	At     time.Time
	By     domain.MemberID
	Why    string
}

// MatchKnowledge is what a note of body in workspace would duplicate or
// bring back for member, nil when nothing: a live item version 1 can hold
// for member whose text is body's (a member item only when member holds
// it, after any merge), else the newest removal record of body or superseded or
// invalidated item that held body in any version. A note's copy is dated
// by the note's invalid_at, which removing a later note of its chain
// leaves alone while it moves updated_at. A non-nil workspaces counts
// only what lies within it.
func (d *DB) MatchKnowledge(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, body string, workspaces []domain.WorkspaceID) (*KnowledgeMatch, error) {
	reached := `1`
	var reach []any
	if workspaces != nil {
		r, err := reachArgs(workspaces)
		if err != nil {
			return nil, fmt.Errorf("store: match a note's text: %w", err)
		}
		reached, reach = knowledgeReached, r[:1]
	}
	hash := MemoryHash(body)
	args := append([]any{workspace, hash}, reach...)
	args = append(append(args, workspace, hash, member, KnowledgeMaxBodyBytes), reach...)
	args = append(append(args, workspace, hash), reach...)
	var m KnowledgeMatch
	var at int64
	err := d.db.QueryRowContext(ctx, `SELECT 0 AS live, '' AS id, 'removed' AS state, i.purged_at AS at, i.removed_by AS by, '' AS why
		FROM knowledge_purges i WHERE i.workspace_id = ? AND i.hash = ? AND i.reason = 'removed' AND `+reached+`
		UNION ALL
		SELECT 1, i.id, 'live', i.updated_at, '', '' FROM knowledge_items i JOIN knowledge_versions v ON v.item_id = i.id AND v.version = i.version
			LEFT JOIN members holder ON holder.id = i.scope_ref
		WHERE i.workspace_id = ? AND v.hash = ? AND i.note_kind = '' AND i.state IN ('active', 'proposed') AND i.directive = 0
			AND (i.scope_kind = 'workspace' OR i.scope_kind = 'member' AND COALESCE(NULLIF(holder.merged_into, ''), i.scope_ref) = ?)
			AND length(CAST(v.body AS BLOB)) <= ? AND `+reached+`
		UNION ALL
		SELECT 0, i.id, i.state, CASE WHEN i.note_kind = '' THEN i.updated_at
				ELSE COALESCE((SELECT m.invalid_at FROM memory m WHERE m.id = i.id), i.updated_at) END, i.state_by, i.state_reason
		FROM knowledge_items i
		WHERE i.workspace_id = ? AND i.state IN ('superseded', 'invalidated')
			AND EXISTS (SELECT 1 FROM knowledge_versions v WHERE v.item_id = i.id AND v.hash = ?) AND `+reached+`
		ORDER BY live DESC, at DESC LIMIT 1`, args...).Scan(new(int), &m.ItemID, &m.State, &at, &m.By, &m.Why)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: match a note's text: %w", err)
	}
	m.At = decodeTime(at)
	return &m, nil
}
