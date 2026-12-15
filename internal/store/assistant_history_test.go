package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAssistantSeqFloorOnlyRises(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	for _, seq := range []int64{40, 12, 41} {
		if err := db.RaiseAssistantSeqFloor(ctx, ada, seq); err != nil {
			t.Fatal(err)
		}
	}
	row, err := db.GetAssistantSession(ctx, ada)
	if err != nil {
		t.Fatal(err)
	}
	if row.LastSeq != 41 {
		t.Fatalf("floor = %d, want 41", row.LastSeq)
	}
	if _, err = db.ResetAssistantSession(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if row, _ = db.GetAssistantSession(ctx, ada); row.LastSeq != 41 {
		t.Fatalf("floor after a reset = %d, want 41", row.LastSeq)
	}
}

func TestEndAssistantConversationRecordsRows(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	started := time.Unix(1_800_000_000, 0).UTC()
	next, err := db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{
		Generation: 0, Agent: "claude", FirstSeq: 1, LastSeq: 9, Bytes: 300, StartedAt: started, Reason: "new", NextAgent: "claude", NextFirstSeq: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if next != 1 {
		t.Fatalf("next generation = %d, want 1", next)
	}
	if _, err = db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{Generation: 0, Reason: "new"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("ending generation 0 again = %v, want a conflict", err)
	}
	rows, more, err := db.AssistantConversations(ctx, ada, 0, 10)
	if err != nil || more {
		t.Fatal(err, more)
	}
	if len(rows) != 2 || rows[0].Generation != 1 || rows[0].State != "open" || rows[0].FirstSeq != 10 || rows[0].Agent != "claude" {
		t.Fatalf("rows = %+v, want the open generation 1 first", rows)
	}
	closed := rows[1]
	if closed.State != "closed" || closed.LastSeq != 9 || closed.Bytes != 300 || closed.EndReason != "new" || !closed.StartedAt.Equal(started) || closed.EndedAt.IsZero() {
		t.Fatalf("closed row = %+v", closed)
	}
}

func TestTemporaryConversationEndDeletesItsCards(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	add := func(id string, generation int64, state string) {
		t.Helper()
		c := &AssistantCard{ID: id, MemberID: ada, Generation: generation, Method: "run.kill", Params: "{}", Card: "{}", Origin: "{}", State: "pending",
			ExpiresAt: time.Now().Add(time.Hour)}
		if err := db.AddAssistantCard(ctx, c); err != nil {
			t.Fatal(err)
		}
		if state != "pending" {
			if ok, err := db.MoveAssistantCard(ctx, ada, id, []string{"pending"}, AssistantCardMove{State: state, Decided: true}); err != nil || !ok {
				t.Fatal(err, ok)
			}
		}
	}
	add("kept-declined", 0, "declined")
	if _, err := db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{Generation: 0, Agent: "claude", FirstSeq: 1, LastSeq: 2, Reason: "new", NextFirstSeq: 3}); err != nil {
		t.Fatal(err)
	}
	add("temp-declined", 1, "declined")
	add("temp-pending", 1, "pending")
	add("temp-running", 1, "approved")
	if ok, err := db.MoveAssistantCard(ctx, ada, "temp-running", []string{"approved"}, AssistantCardMove{State: "running"}); err != nil || !ok {
		t.Fatal(err, ok)
	}
	if err := db.SetAssistantTemporary(ctx, ada, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{Generation: 1, Agent: "claude", FirstSeq: 3, LastSeq: 5, Reason: "new",
		Removed: "temporary", Temporary: true, NextFirstSeq: 6}); err != nil {
		t.Fatal(err)
	}
	exists := func(id string) bool {
		_, err := db.AssistantCard(ctx, ada, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}
	if exists("temp-declined") || exists("temp-pending") || !exists("temp-running") || !exists("kept-declined") {
		t.Fatal("after a temporary conversation ended: want only its running card and the kept conversation's card left")
	}
	if ok, err := db.MoveAssistantCard(ctx, ada, "temp-running", []string{"running"}, AssistantCardMove{State: "succeeded"}); err != nil || !ok {
		t.Fatal(err, ok)
	}
	if exists("temp-running") {
		t.Fatal("the temporary conversation's running card is kept after it finished")
	}
	rows, _, err := db.AssistantConversations(ctx, ada, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if rows[1].Generation != 1 || rows[1].State != "removed" || rows[1].RemovedBy != "temporary" || !rows[1].Temporary {
		t.Fatalf("temporary row = %+v", rows[1])
	}
}

func TestDeleteAssistantHistoryKeepsCountsOnly(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	for g := range int64(3) {
		if _, err := db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{Generation: g, Agent: "claude", FirstSeq: g*10 + 1, LastSeq: g*10 + 10,
			Bytes: 100, Reason: "new", NextFirstSeq: g*10 + 11}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RemoveAssistantConversations(ctx, ada, []int64{0}, "retention"); err != nil {
		t.Fatal(err)
	}
	c := &AssistantCard{ID: "decided", MemberID: ada, Generation: 3, Method: "run.kill", Params: "{}", Card: "{}", Origin: "{}", State: "pending", ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.AddAssistantCard(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := db.MoveAssistantCard(ctx, ada, "decided", []string{"pending"}, AssistantCardMove{State: "declined", Decided: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "q1", MemberID: ada, Generation: 3, Key: "k", Text: "secret prompt"}, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteAssistantHistory(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AssistantCard(ctx, ada, "decided"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("decided card after Delete history: %v", err)
	}
	if queue, err := db.AssistantQueue(ctx, ada); err != nil || len(queue) != 0 {
		t.Fatalf("queue after Delete history: %+v %v", queue, err)
	}
	rows, _, err := db.AssistantConversations(ctx, ada, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch {
		case r.State == "open":
			if r.Generation != 3 {
				t.Fatalf("open row = %+v", r)
			}
		case r.Generation == 0 && r.RemovedBy != "retention", r.Generation > 0 && (r.State != "removed" || r.RemovedBy != "person"):
			t.Fatalf("row after Delete history = %+v", r)
		case r.Bytes != 100 || r.LastSeq == 0:
			t.Fatalf("row lost its counts = %+v", r)
		}
	}
	if err := db.DeleteAssistantHistory(ctx, ada); err != nil {
		t.Fatalf("Delete history again: %v", err)
	}
}

func TestEnqueueRefusesAnEndedGenerationAndTheBumpDeletesItsQueue(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	if _, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "q0", MemberID: ada, Generation: 0, Key: "k0", Text: "marker-q0"}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ResetAssistantSession(ctx, ada); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "q1", MemberID: ada, Generation: 0, Key: "k1", Text: "marker-q1"}, 10); !errors.Is(err, ErrConflict) {
		t.Fatalf("enqueue into the ended generation = %v, want ErrConflict", err)
	}
	if _, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "q2", MemberID: ada, Generation: 1, Key: "k2", Text: "marker-q2"}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{Generation: 1, Agent: "claude", FirstSeq: 1, LastSeq: 1, Reason: "new",
		Temporary: true, Removed: "temporary", NextFirstSeq: 2}); !errors.Is(err, ErrAssistantTemporaryChanged) {
		t.Fatalf("ending as temporary a conversation that is not = %v, want ErrAssistantTemporaryChanged", err)
	}
	if err := db.SetAssistantTemporary(ctx, ada, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EndAssistantConversation(ctx, ada, AssistantConversationEnd{Generation: 1, Agent: "claude", FirstSeq: 1, LastSeq: 1, Reason: "new",
		Temporary: true, Removed: "temporary", NextFirstSeq: 2}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.AssistantQueue(ctx, ada)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("queue after two generation bumps = %+v, want none of the ended generations' prompts", rows)
	}
}

func TestCardOfAnEndedGenerationIsRefused(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	if _, err := db.ResetAssistantSession(ctx, ada); err != nil {
		t.Fatal(err)
	}
	c := &AssistantCard{ID: "late", MemberID: ada, Generation: 0, Method: "run.kill", Params: `{"run_id":"marker"}`, Card: "{}", Origin: "{}",
		State: "pending", ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.AddAssistantCard(ctx, c); !errors.Is(err, ErrConflict) {
		t.Fatalf("card of the ended generation = %v, want ErrConflict", err)
	}
	if _, err := db.AssistantCard(ctx, ada, "late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read the refused card = %v, want ErrNotFound", err)
	}
}
