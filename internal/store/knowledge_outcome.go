package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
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
