package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TestAnOrdinaryWriteMakesNoCarryStatement: once one member carried a
// tree and confined a sandbox, another member's session's launch,
// subsession, status write, title write and update run no statement on
// the carry tables, which this test renames, while a write of the carried
// tree's root, of a subsession started in it and of the confined session
// does. The same holds for the sessions the store reads at open.
func TestAnOrdinaryWriteMakesNoCarryStatement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bo := mustCreateMember(t, db), mustCreateMember(t, db)
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if _, err := db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: root.ID, To: CarriedCarried, Source: CarrySourcePerson,
		Device: "dev-test", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	child := childOf(t, db, root, ada.ID, "carried-child")
	confined := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: confined.ID, Sandbox: "sb-test", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	opened, err := readCarryScope(db.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"carried_trees", "carry_sandboxes"} {
		if _, err = db.db.ExecContext(ctx, `ALTER TABLE `+table+` RENAME TO hidden_`+table); err != nil {
			t.Fatal(err)
		}
	}
	for name, scope := range map[string]*carryScope{"as written": db.scope, "as read at open": opened} {
		d := &DB{db: db.db, launch: db.launch, scope: scope}
		run := mustCreateRun(t, d, ws.ID, bo.ID, domain.RunRunning)
		childOf(t, d, run, bo.ID, "ordinary-child-"+name)
		if _, err = d.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "blocked: a reason", "", nil, nil); err != nil {
			t.Fatalf("%s: status write: %v", name, err)
		}
		if err = d.SetRunTitle(ctx, run.ID, "a title"); err != nil {
			t.Fatalf("%s: title write: %v", name, err)
		}
		run.Task = "a new task"
		if err = d.UpdateRun(ctx, run); err != nil {
			t.Fatalf("%s: update: %v", name, err)
		}
		for what, id := range map[string]domain.RunID{"the carried root": root.ID, "its subsession": child.ID, "the confined session": confined.ID} {
			if err = d.SetRunTitle(ctx, id, "a title"); err == nil || !strings.Contains(err.Error(), "no such table") {
				t.Errorf("%s: a title write of %s = %v, want the carry statement's error", name, what, err)
			}
		}
	}
}
