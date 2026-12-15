package store

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TestAnOrdinaryWriteMakesNoCarryStatement: with no tree carried and no
// sandbox confined, a launch, a status write, a title write and an update
// of a session run no statement on the carry tables, which this test
// drops.
func TestAnOrdinaryWriteMakesNoCarryStatement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	for _, table := range []string{"carried_trees", "carry_sandboxes"} {
		if _, err := db.db.ExecContext(ctx, `DROP TABLE `+table); err != nil {
			t.Fatal(err)
		}
	}
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if _, err := db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "blocked: a reason", "", nil, nil); err != nil {
		t.Fatalf("status write: %v", err)
	}
	if err := db.SetRunTitle(ctx, run.ID, "a title"); err != nil {
		t.Fatalf("title write: %v", err)
	}
	run.Task = "a new task"
	if err := db.UpdateRun(ctx, run); err != nil {
		t.Fatalf("update: %v", err)
	}

}
