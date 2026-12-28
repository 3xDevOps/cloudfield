package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestALimitEpisodeIsOnePerSessionKindAndLimit(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	other := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	first := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	record := func(id domain.RunID, limit, count int64, at time.Time) *LimitEpisode {
		t.Helper()
		ep, err := db.RecordLimitEpisode(ctx, LimitEpisode{RunID: id, WorkspaceID: workspace.ID, Kind: LimitMemory, Limit: limit, Count: count, LastAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return ep
	}
	if ep := record(run.ID, 8<<30, 1, first); ep.Count != 1 || !ep.FirstAt.Equal(first) || ep.NoticeID != "" {
		t.Fatalf("the first hit = %+v, want a new episode with no notice", ep)
	}
	if err := db.SetLimitEpisodeNotice(ctx, run.ID, LimitMemory, 8<<30, "msg-1"); err != nil {
		t.Fatal(err)
	}
	later := first.Add(time.Minute)
	if ep := record(run.ID, 8<<30, 2, later); ep.Count != 3 || !ep.FirstAt.Equal(first) || !ep.LastAt.Equal(later) || ep.NoticeID != "msg-1" {
		t.Fatalf("a later hit at the same limit = %+v, want the same episode counting 3 with its notice", ep)
	}
	if ep := record(run.ID, 16<<30, 1, later.Add(time.Minute)); ep.Count != 1 || ep.NoticeID != "" {
		t.Fatalf("a hit at another limit = %+v, want a new episode", ep)
	}
	record(other.ID, 8<<30, 1, later)
	got, err := db.ListLimitEpisodes(ctx, run.ID)
	if err != nil || len(got) != 2 || got[0].Limit != 8<<30 || got[1].Limit != 16<<30 {
		t.Fatalf("the session's episodes = %+v, %v, want its own two, oldest first", got, err)
	}
	if _, err := db.RecordLimitEpisode(ctx, LimitEpisode{RunID: run.ID, WorkspaceID: workspace.ID, Kind: "disk", Limit: 1, Count: 1, LastAt: later}); err == nil {
		t.Fatal("an episode of an unknown kind was recorded")
	}
}

// Quiet mail is unread mail that owes its recipient no wake.
func TestQuietMailIsUnreadAndNotOwed(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	quiet := &RunMessage{WorkspaceID: workspace.ID, FromRun: run.ID, ToRun: run.ID, Body: "a limit notice", IdempotencyKey: "limit:1", Quiet: true}
	if created, err := db.AppendRunMessageCreated(ctx, quiet, 100); err != nil || !created {
		t.Fatalf("append = %t, %v", created, err)
	}
	ids, err := db.ListUnackedRunMessageIDs(ctx, run.ID, 100)
	if err != nil || len(ids) != 1 || ids[0] != quiet.ID {
		t.Fatalf("unread = %v, %v, want the quiet message", ids, err)
	}
	owed, err := db.OldestOwedMail(ctx, run.ID, time.Time{})
	if err != nil || owed != nil {
		t.Fatalf("owed mail = %+v, %v, want none for quiet mail alone", owed, err)
	}
	loud := &RunMessage{WorkspaceID: workspace.ID, FromRun: run.ID, ToRun: run.ID, Body: "a wake"}
	if err = db.AppendRunMessage(ctx, loud, 100); err != nil {
		t.Fatal(err)
	}
	quietIDs, err := db.ListQuietRunMessageIDs(ctx, []string{quiet.ID, loud.ID}, false)
	if _, ok := quietIDs[quiet.ID]; err != nil || len(quietIDs) != 1 || !ok {
		t.Fatalf("the quiet of both messages = %v, %v, want only the quiet message", quietIDs, err)
	}
	if owed, err = db.OldestOwedMail(ctx, run.ID, time.Time{}); err != nil || owed == nil || owed.Body != "a wake" || owed.Unread != 1 {
		t.Fatalf("owed mail = %+v, %v, want the other message alone", owed, err)
	}
}

// A subsession's quiet mail to its parent starts no turn only while the
// parent's success stands, and a parent whose success does not stand is
// owed a wake for it. The run's own quiet notice stays quiet either way.
func TestASubsessionsQuietMailWaitsOnlyForAStandingSuccess(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	lead := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunNeedsAttention)
	sub := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunCompleted)
	own := &RunMessage{WorkspaceID: workspace.ID, FromRun: lead.ID, ToRun: lead.ID, Body: "a limit notice", IdempotencyKey: "limit:1", Quiet: true}
	ended := &RunMessage{WorkspaceID: workspace.ID, FromRun: sub.ID, ToRun: lead.ID, Body: "Subsession ended", IdempotencyKey: "child-ended:1", Quiet: true}
	for _, m := range []*RunMessage{own, ended} {
		if err := db.AppendRunMessage(ctx, m, 100); err != nil {
			t.Fatal(err)
		}
	}
	for _, stands := range []bool{true, false} {
		quiet, err := db.ListQuietRunMessageIDs(ctx, []string{own.ID, ended.ID}, stands)
		_, endQuiet := quiet[ended.ID]
		if _, ownQuiet := quiet[own.ID]; err != nil || !ownQuiet || endQuiet != stands {
			t.Fatalf("quiet with the success standing %t = %v, %v; want the own notice, and the end notice only while it stands", stands, quiet, err)
		}
	}
	if owed, err := db.OldestOwedMail(ctx, lead.ID, time.Time{}); err != nil || owed == nil || owed.Body != "Subsession ended" || owed.Unread != 1 {
		t.Fatalf("owed mail = %+v, %v; want the end notice alone", owed, err)
	}
}
