package store

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A request that opens during a running turn changes the run's activity
// alone: status_changed_at stays at the turn's start, and the transition
// history has when the run began to need a member.
func TestNeedsYouSinceFollowsARequestOpenedMidTurn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	write := func(status domain.RunStatus, reason string, activity domain.RunActivity) {
		t.Helper()
		if _, err := db.UpdateRunStatus(ctx, run.ID, status, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	since := func() time.Time {
		t.Helper()
		at, err := db.NeedsYouSince(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	write(domain.RunRunning, "agent resumed", domain.ActivityWorking)
	if at := since(); !at.IsZero() {
		t.Fatalf("a working run needs you since %v", at)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE runs SET status_changed_at = status_changed_at - ? WHERE id = ?`, int64(time.Hour), run.ID); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC()
	write(domain.RunRunning, "agent resumed", domain.ActivityNeedsYou)
	row, err := db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	opened := since()
	if opened.Before(before.Add(-time.Second)) || row.StatusChangedAt == nil || !row.StatusChangedAt.Before(opened.Add(-30*time.Minute)) {
		t.Fatalf("request opened mid-turn: needs you since %v, status_changed_at %v; want the first now and the second an hour old", opened, row.StatusChangedAt)
	}
	if got := row.NeededSince(opened); !got.Equal(opened) {
		t.Fatalf("NeededSince = %v, want the request's opening %v", got, opened)
	}

	// A new reason inside the state keeps the spell and moves
	// status_changed_at: the later of the two is when this need began.
	write(domain.RunNeedsAttention, "needs input: which region?", domain.ActivityNeedsYou)
	time.Sleep(5 * time.Millisecond)
	write(domain.RunNeedsAttention, "needs input: which zone?", domain.ActivityNeedsYou)
	row, err = db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if spell := since(); !spell.Equal(opened) || !row.NeededSince(spell).Equal(*row.StatusChangedAt) || !row.StatusChangedAt.After(opened) {
		t.Fatalf("a second question: spell since %v (want %v), status_changed_at %v", spell, opened, row.StatusChangedAt)
	}

	write(domain.RunRunning, "agent resumed", domain.ActivityWorking)
	if at := since(); !at.IsZero() {
		t.Fatalf("after the answer the run needs you since %v", at)
	}
}
