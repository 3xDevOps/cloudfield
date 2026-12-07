package store

import (
	"strings"
	"testing"
)

func TestHotReadsUseTheirIndexes(t *testing.T) {
	db := openTestDB(t)
	plan := func(query string) string {
		t.Helper()
		rows, err := db.db.Query(`EXPLAIN QUERY PLAN `+query, make([]any, strings.Count(query, "?"))...)
		if err != nil {
			t.Fatal(err)
		}
		var steps []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			steps = append(steps, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(steps, "; ")
	}
	for query, want := range map[string][]string{
		runSnapshotQuery("visible_runs", `runs.id = ?`): {
			"SEARCH runs USING INDEX sqlite_autoindex_runs_1 (id=?)",
			"SEARCH question USING INDEX idx_room_messages_run_kind (run_id=? AND kind=?)",
			"SEARCH reply USING COVERING INDEX idx_room_messages_run_kind (run_id=? AND kind=? AND correlation_id=?)",
		},
		latestRunDiffQuery: {
			"SEARCH events USING INDEX idx_events_run_type (run_id=? AND type=?)",
		},
		latestRepoDiffQuery: {
			"SEARCH events USING INDEX idx_events_run_diff_repo (run_id=? AND <expr>=?)",
		},
		dueSteerRequestsQuery + ` AND (created_at, rowid) < (?, ?) ORDER BY created_at DESC, rowid DESC LIMIT ?`: {
			"SEARCH room_messages USING INDEX idx_room_messages_queued_steer (workspace_id=? AND created_at<?)",
		},
		`SELECT id FROM knowledge_items WHERE ` + knowledgeExpiring + ` AND expires_at <= ?`: {
			"SEARCH knowledge_items USING INDEX idx_knowledge_items_expires",
		},
		knowledgePendingQuery: {
			"SCAN runs USING INDEX idx_runs_live",
			"SEARCH n USING COVERING INDEX idx_knowledge_deliveries_run (run_id=?)",
			"SEARCH k USING INDEX sqlite_autoindex_knowledge_resolves_1 (run_id=?)",
		},
		knowledgeAttemptQuery: {
			"SEARCH knowledge_deliveries USING COVERING INDEX idx_knowledge_deliveries_attempt (run_id=? AND attempt=?)",
		},
		`DELETE FROM knowledge_packs WHERE delivery_id IN (SELECT delivery_id FROM knowledge_delivery_items WHERE item_id = ? AND version = ?)`: {
			"USING INDEX idx_knowledge_delivery_items_version (item_id=? AND version=?)",
		},
	} {
		got := plan(query)
		for _, step := range want {
			if !strings.Contains(got, step) {
				t.Errorf("plan %q lacks %q", got, step)
			}
		}
		if strings.Contains(got, "TEMP B-TREE FOR ORDER BY") {
			t.Errorf("plan %q sorts its rows", got)
		}
	}
}
