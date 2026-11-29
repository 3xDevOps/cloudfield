package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A permission request that opens while a turn runs leaves the session
// running: the scheduler's write changes the activity alone, and the
// transition history records when the session began to need a person.
func TestARequestOpenedMidTurnRecordsWhenItOpened(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	turn, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	opened := time.Now().UTC()
	if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the request", func() bool {
		row, err := e.db.GetRun(ctx, run.ID)
		return err == nil && row.Activity == domain.ActivityNeedsYou
	})
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	spell, err := e.db.NeedsYouSince(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != domain.RunRunning || !row.StatusChangedAt.Equal(*turn.StatusChangedAt) || spell.Before(opened.Add(-10*time.Millisecond)) {
		t.Fatalf("status %s changed at %v (turn %v), needs you since %v; want a running session whose need began at %v",
			row.Status, row.StatusChangedAt, turn.StatusChangedAt, spell, opened)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("close")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer", func() bool {
		at, err := e.db.NeedsYouSince(ctx, run.ID)
		return err == nil && at.IsZero()
	})
}
