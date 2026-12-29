package store

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A delivery keeps the member its pack was resolved for, and a retry of
// its attempt with the same bytes for another member is a new delivery,
// not the same one.
func TestKnowledgeDeliveryKeepsItsMember(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	pack := func(event KnowledgeDeliveryEvent, attempt string, to domain.MemberID) *KnowledgeDelivery {
		t.Helper()
		d, err := tryPack(db, &KnowledgePack{Member: to, RunID: run, Event: event, Channel: "first message", Attempt: attempt, Hash: "h1", Body: "pack v1"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	launch := pack(KnowledgeLaunch, "launch", "mem-ada")
	if got := mustDelivery(t, db, launch.ID); got.Member != "mem-ada" {
		t.Fatalf("the launch's delivery is for %q; want mem-ada", got.Member)
	}
	if retry := pack(KnowledgeLaunch, "launch", "mem-ada"); retry.ID != launch.ID {
		t.Errorf("a retry for the same member = delivery %d; want %d", retry.ID, launch.ID)
	}
	handed := pack(KnowledgeLaunch, "launch", "mem-grace")
	if handed.ID == launch.ID || handed.Member != "mem-grace" {
		t.Errorf("a retry for another member = delivery %d for %q; want a new one for mem-grace", handed.ID, handed.Member)
	}
	if update := pack(KnowledgeUpdate, "", "mem-ada"); update.ID == handed.ID || update.Member != "mem-ada" {
		t.Errorf("an update with the same bytes for another member = delivery %d for %q; want a new one for mem-ada", update.ID, update.Member)
	}
	if _, err := tryPack(db, &KnowledgePack{RunID: run, Event: KnowledgeUpdate, Channel: "file", Hash: "h2", Body: "pack v2"}); err == nil {
		t.Error("a pack naming no member was recorded")
	}
}

func TestKnowledgeNativeStartRetriedBeforeTheConversationWasSaved(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning)
	d, err := tryPack(db, &KnowledgePack{Member: member.ID, RunID: run.ID, Event: KnowledgeLaunch, Channel: "first message", Attempt: "launch", Hash: "h1", Body: "pack v1"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.WaitKnowledgeFirstMessage(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		if err := db.RecordKnowledgeStart(ctx, d.ID, "instructions file", nil); err != nil {
			t.Fatal(err)
		}
		if got := mustDelivery(t, db, d.ID); got.FirstMessage != "" || got.Channel != "instructions file" {
			t.Fatalf("native start still owes the first message: %+v", got)
		}
	}
}

// A pack that goes with the first message waits for it, then is given or
// not given with its reason, once: a late outcome never undoes the other,
// and a newer pack not given the one still waiting.
func TestKnowledgeFirstMessageSettlesOnce(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	first := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack A")
	if first.FirstMessage != KnowledgeFirstMessageNone {
		t.Fatalf("a new delivery's first message = %q; want none", first.FirstMessage)
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, first.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, first.ID); got.FirstMessage != KnowledgeFirstMessageNone {
		t.Errorf("a pack given at launch settled as %q; want it left alone", got.FirstMessage)
	}
	for range 2 {
		if err := db.WaitKnowledgeFirstMessage(ctx, first.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, first.ID, false, ""); err == nil {
		t.Error("a pack not given was settled without its reason")
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, first.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, first.ID, false, "the session slept before its first message"); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, first.ID); got.FirstMessage != KnowledgeFirstMessageGiven || got.FirstMessageReason != "" {
		t.Errorf("first message %q (%q) after given then not given; want given", got.FirstMessage, got.FirstMessageReason)
	}
	if err := db.WaitKnowledgeFirstMessage(ctx, first.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("waiting again after given = %v; want a conflict", err)
	}

	waiting := recordPack(t, db, run, KnowledgeLaunch, "h2", "pack B")
	if err := db.WaitKnowledgeFirstMessage(ctx, waiting.ID); err != nil {
		t.Fatal(err)
	}
	newer := recordPack(t, db, run, KnowledgeLaunch, "h3", "pack C")
	if got := mustDelivery(t, db, waiting.ID); got.FirstMessage != KnowledgeFirstMessageNotGiven || got.FirstMessageReason != knowledgeReplacedReason {
		t.Errorf("a waiting pack a newer one replaced = %q (%q); want not given, replaced", got.FirstMessage, got.FirstMessageReason)
	}
	if err := db.WaitKnowledgeFirstMessage(ctx, waiting.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("waiting on a replaced delivery = %v; want a conflict", err)
	}
	if err := db.WaitKnowledgeFirstMessage(ctx, newer.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, newer.ID, false, "the session slept before its first message"); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, newer.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, newer.ID); got.FirstMessage != KnowledgeFirstMessageNotGiven || got.FirstMessageReason != "the session slept before its first message" {
		t.Errorf("first message %q (%q) after not given then given; want not given, slept", got.FirstMessage, got.FirstMessageReason)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE knowledge_deliveries SET first_message = 'sent' WHERE id = ?`, newer.ID); err == nil {
		t.Error("the store took a first message state outside its CHECK")
	}
}

// A session that ends leaves no pack waiting for its first message, and
// its launch retried after its pack settled records the pack again.
func TestKnowledgeFirstMessageEndsWithItsSession(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	pack := func() *KnowledgeDelivery {
		t.Helper()
		d, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeLaunch, Channel: "first message", Attempt: "launch", Hash: "h1", Body: "pack v1"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := pack()
	if err := db.WaitKnowledgeFirstMessage(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleKnowledgeFirstMessage(ctx, first.ID, false, "the launch failed before its first message"); err != nil {
		t.Fatal(err)
	}
	again := pack()
	if again.ID == first.ID {
		t.Fatal("the launch retried after its pack was not given returned that delivery; want the pack recorded again")
	}
	if err := db.WaitKnowledgeFirstMessage(ctx, again.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateRunStatus(ctx, run, domain.RunAbandoned, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, again.ID); got.FirstMessage != KnowledgeFirstMessageNotGiven || got.FirstMessageReason != "the session ended before its first message" {
		t.Errorf("after the session ended the pack is %q (%q); want not given, ended", got.FirstMessage, got.FirstMessageReason)
	}
	if got := mustDelivery(t, db, first.ID); got.FirstMessageReason != "the launch failed before its first message" {
		t.Errorf("the session's end changed a settled pack's reason to %q", got.FirstMessageReason)
	}
}

// A switch to Standard records the pack waiting for the first message as
// not given in the same write as the session's mode, so no restart can
// split them.
func TestKnowledgeFirstMessageEndsWithASwitchToStandard(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning).ID
	if err := db.SetRunMode(ctx, run, domain.LaunchACP, true); err != nil {
		t.Fatal(err)
	}
	d, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeLaunch, Channel: "first message", Attempt: "launch", Hash: "h1", Body: "pack v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.WaitKnowledgeFirstMessage(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRunMode(ctx, run, domain.LaunchTUI, false); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, d.ID); got.FirstMessage != KnowledgeFirstMessageNotGiven || got.FirstMessageReason != "the session switched to Standard before its first message" {
		t.Fatalf("after a switch to Standard the pack is %q (%q); want it not given, switched", got.FirstMessage, got.FirstMessageReason)
	}
}
