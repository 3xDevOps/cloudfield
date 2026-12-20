package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// upsertReportOutcome records the outcome m of a finalized report. Where
// the run has no outcome note yet and its workspace has the knowledge
// switch on, or the run's outcome is already a session outcome no note
// made, it goes to the knowledge store only, as a session outcome:
// decision 3 of the knowledge layer plan. Otherwise it writes or rewrites
// the outcome note as before, so a run keeps one outcome however the
// switch moves. The switch is read here, in the transaction that
// finalizes the report.
func upsertReportOutcome(ctx context.Context, tx *sql.Tx, m *Memory) (OutcomeNote, error) {
	var (
		item      string
		noted     bool
		knowledge bool
	)
	if err := tx.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT i.id FROM knowledge_items i JOIN knowledge_versions v ON v.item_id = i.id AND v.version = 1
			WHERE v.run_id = ?1 AND i.note_kind = 'outcome' AND NOT EXISTS (SELECT 1 FROM memory n WHERE n.id = i.id)), ''),
		EXISTS (SELECT 1 FROM memory WHERE run_id = ?1 AND source = 'report' AND invalid_at IS NULL),
		(SELECT knowledge FROM workspaces WHERE id = ?2)`, m.RunID, m.WorkspaceID).Scan(&item, &noted, &knowledge); err != nil {
		return OutcomeNote{}, fmt.Errorf("store: read the outcome of session %s: %w", m.RunID, err)
	}
	if item == "" && (noted || !knowledge) {
		return upsertReportMemory(ctx, tx, m)
	}
	return OutcomeNote{}, upsertReportItem(ctx, tx, m, item)
}

// upsertReportItem writes the run's session outcome as an item at trust
// agent, attributed to the run's owner and harness and reaching what the
// run reaches now, or, with id, gives that item m as its next version.
func upsertReportItem(ctx context.Context, tx *sql.Tx, m *Memory, id string) error {
	v := KnowledgeVersion{Title: m.Title, Body: m.Body, Files: m.Files, Source: m.Source, SourceRef: m.SourceRef,
		RunID: m.RunID, Commit: m.Commit}
	if err := tx.QueryRowContext(ctx, `SELECT member_id, harness FROM visible_runs WHERE id = ?`, m.RunID).Scan(&v.AuthorID, &v.Harness); err != nil {
		return fmt.Errorf("store: record session %s outcome: %w", m.RunID, err)
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	if id != "" {
		var version int
		if err = tx.QueryRowContext(ctx, `UPDATE knowledge_items SET version = version + 1, owner_member_id = ?, updated_at = ?
			WHERE id = ? RETURNING version`, v.AuthorID, now, id).Scan(&version); err != nil {
			return fmt.Errorf("store: record session %s outcome: %w", m.RunID, err)
		}
		return insertKnowledgeVersion(ctx, tx, id, version, &v, now)
	}
	if id, _, err = prepareCreate("kn", time.Time{}); err != nil {
		return err
	}
	reach, err := runReach(ctx, tx, m.RunID)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO knowledge_items (id, type, workspace_id, scope_kind, state, trust, owner_member_id,
			note_kind, reach, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, KnowledgeFact, m.WorkspaceID, KnowledgeScopeWorkspace, KnowledgeActive, KnowledgeTrustAgent, v.AuthorID,
		MemoryOutcome, reach, now, now); err != nil {
		return fmt.Errorf("store: record session %s outcome: %w", m.RunID, err)
	}
	return insertKnowledgeVersion(ctx, tx, id, 1, &v, now)
}

// removeSessionOutcomes erases the session outcomes no note made that where
// selects, over item i and its first version v, once vet, when set, passes
// each as the workspace outcome note it replaces. Each leaves a removal
// tombstone with its stored reach, text hash and remover by, as a removed
// note does, and deleting the item takes its versions and index row.
func removeSessionOutcomes(ctx context.Context, tx *sql.Tx, by domain.MemberID, vet func(*Memory) error, where string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.id, i.workspace_id, v.run_id FROM knowledge_items i
		JOIN knowledge_versions v ON v.item_id = i.id AND v.version = 1
		WHERE i.note_kind = 'outcome' AND NOT EXISTS (SELECT 1 FROM memory n WHERE n.id = i.id) AND `+where+` ORDER BY i.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read the session outcomes: %w", err)
	}
	outcomes, err := collect(rows, func(row interface{ Scan(...any) error }) (*Memory, error) {
		m := Memory{Kind: MemoryOutcome, Scope: MemoryScopeWorkspace, Source: MemoryFromReport}
		return &m, row.Scan(&m.ID, &m.WorkspaceID, &m.RunID)
	})
	if err != nil {
		return nil, fmt.Errorf("read the session outcomes: %w", err)
	}
	ids := make([]string, 0, len(outcomes))
	for _, m := range outcomes {
		if vet != nil {
			if err = vet(m); err != nil {
				return nil, err
			}
		}
		ids = append(ids, m.ID)
	}
	if len(ids) == 0 {
		return ids, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO knowledge_purges (item_id, workspace_id, reason, run_id, purged_at, reach, hash, removed_by)
		SELECT i.id, i.workspace_id, 'removed', f.run_id, ?, i.reach, c.hash, ? FROM knowledge_items i
			JOIN knowledge_versions f ON f.item_id = i.id AND f.version = 1
			JOIN knowledge_versions c ON c.item_id = i.id AND c.version = i.version
		WHERE i.id IN (SELECT value FROM json_each(?))`, now, by, string(encoded)); err != nil {
		return nil, fmt.Errorf("record the removed session outcomes: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM knowledge_items WHERE id IN (SELECT value FROM json_each(?))`, string(encoded)); err != nil {
		return nil, fmt.Errorf("remove the session outcomes: %w", err)
	}
	return ids, nil
}
