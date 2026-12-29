package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TestCurrentAndEndedListsSkipEndedRuns holds the Needs you and active
// lists to reading runs by id or off the partial indexes of the runs they
// list: a plan that reads runs off any other index reads every run a
// workspace or member ever had (#1735).
func TestCurrentAndEndedListsSkipEndedRuns(t *testing.T) {
	db := openTestDB(t)
	kept := []domain.RunID{"run-kept"}
	filters := map[string]RunFilter{
		"workspace":        {Workspace: "ws"},
		"workspace member": {Workspace: "ws", Member: "m"},
		"reach member":     {Reach: []domain.WorkspaceID{"ws"}, Member: "m"},
	}
	for name, f := range filters {
		ended, endedArgs, err := endedUnopenedQuery(f, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		live, liveArgs, err := currentRunsQuery(f, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		current, currentArgs, err := currentRunsQuery(f, false, kept)
		if err != nil {
			t.Fatal(err)
		}
		for what, q := range map[string]struct {
			query string
			args  []any
		}{"ended unopened": {ended, endedArgs}, "live": {live, liveArgs}, "current": {current, currentArgs}} {
			rows, err := db.db.Query(`EXPLAIN QUERY PLAN `+q.query, q.args...)
			if err != nil {
				t.Fatalf("%s, %s: %v", name, what, err)
			}
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			for _, step := range plan {
				if !strings.HasPrefix(step, "SCAN runs") && !strings.HasPrefix(step, "SEARCH runs") && !strings.HasPrefix(step, "SCAN r ") &&
					!strings.HasPrefix(step, "SEARCH r ") && step != "SCAN r" {
					continue
				}
				if !strings.Contains(step, "sqlite_autoindex_runs_1 (id=?)") && !strings.Contains(step, "idx_runs_live") &&
					!strings.Contains(step, "idx_runs_review") && !strings.Contains(step, "idx_runs_ended_unopened") {
					t.Errorf("%s, %s reads runs with %q:\n  %s", name, what, step, strings.Join(plan, "\n  "))
				}
			}
			// attention.list's filter seeks the member's runs, not every
			// teammate's that ended in the window.
			const seek = "idx_runs_ended_unopened (workspace_id=? AND member_id=? AND finished_at>?)"
			if name == "workspace member" && what == "ended unopened" && !slices.ContainsFunc(plan, func(step string) bool { return strings.Contains(step, seek) }) {
				t.Errorf("ended unopened for one member does not seek %s:\n  %s", seek, strings.Join(plan, "\n  "))
			}
		}
	}
}

func TestEndedUnopenedListsOnlyBlockedStarts(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	runs := map[string]*domain.Run{}
	for name, status := range map[string]domain.RunStatus{
		"failed": domain.RunFailed, "failed reported": domain.RunFailed, "blocked": domain.RunFailed,
		"interrupted": domain.RunInterrupted, "interrupted reported": domain.RunInterrupted,
	} {
		r := mustCreateRun(t, db, ws.ID, ada.ID, status)
		if _, err := db.db.ExecContext(ctx, `UPDATE runs SET finish_unopened = 1, finished_at = ?, outcome_unseen = ? WHERE id = ?`,
			time.Now().UnixNano(), strings.HasSuffix(name, "reported"), r.ID); err != nil {
			t.Fatal(err)
		}
		if name == "blocked" {
			if _, err := db.db.ExecContext(ctx, `UPDATE runs SET reason = ? WHERE id = ?`, "provisioning: "+domain.CarriedParentReasonPrefix+" fix the repository", r.ID); err != nil {
				t.Fatal(err)
			}
		}
		runs[name] = r
	}
	got, err := db.ListEndedUnopened(ctx, RunFilter{Workspace: ws.ID, Member: ada.ID}, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	listed := map[domain.RunID]bool{}
	for _, r := range got {
		listed[r.ID] = true
	}
	for name, r := range runs {
		if want := name == "blocked"; listed[r.ID] != want {
			t.Errorf("%s: listed %v, want %v", name, listed[r.ID], want)
		}
	}
}
