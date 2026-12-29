package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestUnackedMessageIDsRespectRecipientLimitAndAcknowledgement(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	from := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	to := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	for _, recipient := range []domain.RunID{to.ID, to.ID, from.ID} {
		if err := db.AppendRunMessage(ctx, &RunMessage{WorkspaceID: workspace.ID, FromRun: from.ID, ToRun: recipient, Body: "mail"}, 100); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := db.ListUnackedRunMessageIDs(ctx, to.ID, 1)
	if err != nil || len(ids) != 1 {
		t.Fatalf("bounded IDs = %v, %v", ids, err)
	}
	first, err := db.GetRunMessage(ctx, ids[0])
	if err != nil || first.ToRun != to.ID || first.DeliveryToken != "" || first.DeliveredAt != nil || first.AckedAt != nil {
		t.Fatalf("observation mutated or crossed recipient: %+v, %v", first, err)
	}
	batch, token, _, err := db.DeliverRunMessages(ctx, to.ID, "", 1)
	if err != nil || len(batch) != 1 || batch[0].ID != ids[0] || token == "" {
		t.Fatalf("delivery = %+v, %q, %v", batch, token, err)
	}
	stillUnread, err := db.ListUnackedRunMessageIDs(ctx, to.ID, 100)
	if err != nil || len(stillUnread) != 2 || stillUnread[0] != ids[0] {
		t.Fatalf("unacked delivered batch disappeared: %v, %v", stillUnread, err)
	}
	if _, _, _, ackErr := db.DeliverRunMessages(ctx, to.ID, token, 1); ackErr != nil {
		t.Fatal(ackErr)
	}
	afterAck, err := db.ListUnackedRunMessageIDs(ctx, to.ID, 100)
	if err != nil || len(afterAck) != 1 || afterAck[0] == ids[0] || afterAck[0] != stillUnread[1] {
		t.Fatalf("acknowledgement boundary = %v, %v", afterAck, err)
	}
	if _, err := db.ListUnackedRunMessageIDs(ctx, to.ID, 0); err == nil {
		t.Fatal("unbounded observer limit accepted")
	}
}

func TestUnackedWaitNoticesAreARunsOwnUnacknowledgedWaitWakes(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	peer := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	lead := domain.WaitNoticeLead + "pr:acme/app#7:checks resolved: passed."
	read := domain.WaitNoticeRead + "17:43Z on 2026-11-29."
	for _, m := range []*RunMessage{
		{FromRun: run.ID, ToRun: run.ID, Body: lead + "\n" + read + "\nNext: the checks passed; continue", IdempotencyKey: "wait:wait_1:passed"},
		{FromRun: run.ID, ToRun: run.ID, Body: domain.WaitNoticeLead + "run:run-x:finished resolved: closed as merged by Bob.\nNext: continue", IdempotencyKey: "wait:wait_2:merged"},
		{FromRun: peer.ID, ToRun: run.ID, Body: lead + "\n" + read, IdempotencyKey: "wait:forged"},
		{FromRun: run.ID, ToRun: run.ID, Body: "Example: your wait pr:acme/app#7:merged resolved: merged.", IdempotencyKey: "wait:wait_0:merged"},
		{FromRun: run.ID, ToRun: run.ID, Body: "a relayed watch notice", IdempotencyKey: "watch:1"},
	} {
		m.WorkspaceID = workspace.ID
		if err := db.AppendRunMessage(ctx, m, 100); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.ListUnackedWaitNotices(ctx, run.ID, 4)
	if err != nil || len(got) != 2 || got[0].Wait != "pr:acme/app#7:checks resolved" || got[0].Read != read || got[0].CreatedAt.IsZero() ||
		got[1].Wait != "run:run-x:finished resolved" || got[1].Read != "" {
		t.Fatalf("wait notices = %+v, %v, want the run's own two without their outcomes, the second with no reading line", got, err)
	}
	if one, oneErr := db.ListUnackedWaitNotices(ctx, run.ID, 1); oneErr != nil || len(one) != 1 || one[0].Wait != "run:run-x:finished resolved" {
		t.Fatalf("one wait notice = %+v, %v, want the newest of the run's own", one, oneErr)
	}
	_, token, _, err := db.DeliverRunMessages(ctx, run.ID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := db.DeliverRunMessages(ctx, run.ID, token, 100); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ListUnackedWaitNotices(ctx, run.ID, 4); err != nil || len(got) != 0 {
		t.Fatalf("wait notices after the acknowledgement = %+v, %v, want none", got, err)
	}
}

func TestOldestQueuedPromptIsTheRunsOwn(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	other := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	post := func(to domain.RunID, key string, queue bool) *RoomMessage {
		t.Helper()
		m := &RoomMessage{WorkspaceID: workspace.ID, RunID: to, ActorID: member.ID, Kind: RoomMessageSteerRequest, Body: "do this", IdempotencyKey: key}
		if err := db.CreateRoomMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ClaimRoomMessage(ctx, m.ID, time.Now().UTC(), true, string(member.ID)); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		if err := db.TransitionRoomMessage(ctx, m.ID, RoomMessageSent, &now, nil); err != nil {
			t.Fatal(err)
		}
		if queue {
			if queued, err := db.MarkRoomMessageAgentQueued(ctx, m.ID); err != nil || !queued {
				t.Fatalf("queue behind the turn: %v, %v", queued, err)
			}
		}
		return m
	}
	if at, err := db.OldestQueuedPrompt(ctx, run.ID, 2); err != nil || !at.IsZero() {
		t.Fatalf("no prompt: %v, %v", at, err)
	}
	post(run.ID, "delivered", false)
	post(other.ID, "another run's", true)
	if at, err := db.OldestQueuedPrompt(ctx, run.ID, 2); err != nil || !at.IsZero() {
		t.Fatalf("a delivered prompt and another run's: %v, %v", at, err)
	}
	before := time.Now().UTC()
	first := post(run.ID, "first", true)
	time.Sleep(5 * time.Millisecond)
	post(run.ID, "second", true)
	at, err := db.OldestQueuedPrompt(ctx, run.ID, 2)
	if err != nil || at.Before(before.Add(-time.Second)) || at.After(time.Now().UTC()) {
		t.Fatalf("two queued prompts: %v, %v", at, err)
	}
	// The newest alone is the one an agent that holds one prompt still has.
	if newest, err := db.OldestQueuedPrompt(ctx, run.ID, 1); err != nil || !newest.After(at) {
		t.Fatalf("the newest of two queued prompts: %v, %v; want the second's time, after %v", newest, err, at)
	}
	if _, err := db.SettleRoomMessageAgentDelivery(ctx, first.ID, nil); err != nil {
		t.Fatal(err)
	}
	if later, err := db.OldestQueuedPrompt(ctx, run.ID, 2); err != nil || !later.After(at) {
		t.Fatalf("the first delivered: %v, %v; want the second's time, after %v", later, err, at)
	}
}
