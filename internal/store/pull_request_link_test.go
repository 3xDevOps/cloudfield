package store

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A saved link is given in the repository's own form, built from the row's
// repository and number, wherever a session's pull request row is read.
func TestSavedPullRequestLinkHasTheRepositorysForm(t *testing.T) {
	const want = "https://github.com/acme/app/pull/7"
	db := openTestDB(t)
	ctx := t.Context()
	w := mustCreateWorkspace(t, db)
	run := mustCreateRun(t, db, w.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	if err := db.RecordRunPullRequest(ctx, &RunPullRequest{RunID: run.ID, Repository: "acme/app", Number: 7, URL: "https://github.example/acme/app/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	prs, err := db.RunPullRequests(ctx, run.ID)
	if err != nil || len(prs) != 1 || prs[0].URL != want {
		t.Fatalf("session pull requests = %+v, %v", prs, err)
	}

	note := mustAddNote(t, db, &Memory{WorkspaceID: w.ID, RunID: run.ID, Body: "Reattach takes the lease first"})
	got, _, err := db.GetMemory(ctx, w.ID, note.ID, nil)
	if err != nil || got.PRURL != want {
		t.Fatalf("note's pull request link = %+v, %v", got, err)
	}

	finished := time.Now().UTC()
	if _, err = db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &finished); err != nil {
		t.Fatal(err)
	}
	day := Interval{Start: finished.Add(-time.Hour), End: finished.Add(time.Hour)}
	insights, err := db.Insights(ctx, InsightsQuery{From: day.Start, To: day.End, Now: finished, Buckets: []Interval{day}, Days: []Interval{day},
		Previous: Interval{Start: day.Start.Add(-2 * time.Hour), End: day.Start}})
	if err != nil || len(insights.Recent) != 1 || insights.Recent[0].PRURL != want {
		t.Fatalf("recent sessions = %+v, %v", insights, err)
	}
}
