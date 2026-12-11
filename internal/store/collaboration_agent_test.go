package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestRoomMessageAgentDeliveryInEitherOrder(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	claimed := func(key string) string {
		t.Helper()
		msg := testRoomMessage(t, db, RoomMessageSteerRequest, key)
		if err := db.CreateRoomMessage(ctx, msg); err != nil {
			t.Fatalf("CreateRoomMessage: %v", err)
		}
		if ok, err := db.ClaimRoomMessage(ctx, msg.ID, time.Now().UTC(), false, ""); err != nil || !ok {
			t.Fatalf("ClaimRoomMessage = (%v, %v)", ok, err)
		}
		return msg.ID
	}
	state := func(id string) (RoomMessageState, AgentDelivery) {
		t.Helper()
		m, err := db.GetRoomMessage(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m.State, m.AgentDelivery
	}

	inOrder := claimed("in-order")
	if err := db.TransitionRoomMessage(ctx, inOrder, RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.MarkRoomMessageAgentQueued(ctx, inOrder); err != nil || !ok {
		t.Fatalf("mark queued = (%v, %v)", ok, err)
	}
	if s, a := state(inOrder); s != RoomMessageSent || a != AgentQueued {
		t.Fatalf("queued row = %q/%q", s, a)
	}
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, inOrder, nil); err != nil || !ok {
		t.Fatalf("settle delivered = (%v, %v)", ok, err)
	}
	if ok, _ := db.SettleRoomMessageAgentDelivery(ctx, inOrder, &RoomMessageFailure{Code: "agent_disconnected"}); ok {
		t.Fatal("a delivered message was dropped afterwards")
	}
	if s, a := state(inOrder); s != RoomMessageSent || a != AgentDelivered {
		t.Fatalf("delivered row = %q/%q", s, a)
	}

	early := claimed("delivered-early")
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, early, nil); err != nil || !ok {
		t.Fatalf("settle before send = (%v, %v)", ok, err)
	}
	if err := db.TransitionRoomMessage(ctx, early, RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := db.MarkRoomMessageAgentQueued(ctx, early); ok {
		t.Fatal("marking queued overwrote the delivery")
	}
	if s, a := state(early); s != RoomMessageSent || a != AgentDelivered {
		t.Fatalf("early delivered row = %q/%q", s, a)
	}

	dropped := claimed("dropped-early")
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, dropped, &RoomMessageFailure{Code: "agent_disconnected"}); err != nil || !ok {
		t.Fatalf("drop before send = (%v, %v)", ok, err)
	}
	if err := db.TransitionRoomMessage(ctx, dropped, RoomMessageSent, nil, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("recording the send after the drop = %v, want conflict", err)
	}
	if s, _ := state(dropped); s != RoomMessageNotSent {
		t.Fatalf("dropped row = %q", s)
	}
}

func TestDropAgentQueuedRoomMessagesSettlesOnlyQueuedSteers(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	sent := func(key string) string {
		t.Helper()
		msg := testRoomMessage(t, db, RoomMessageSteerRequest, key)
		if err := db.CreateRoomMessage(ctx, msg); err != nil {
			t.Fatalf("CreateRoomMessage: %v", err)
		}
		if ok, err := db.ClaimRoomMessage(ctx, msg.ID, time.Now().UTC(), false, ""); err != nil || !ok {
			t.Fatalf("ClaimRoomMessage = (%v, %v)", ok, err)
		}
		if err := db.TransitionRoomMessage(ctx, msg.ID, RoomMessageSent, nil, nil); err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	queued, delivered, plain := sent("queued"), sent("delivered"), sent("plain")
	for _, id := range []string{queued, delivered} {
		if ok, err := db.MarkRoomMessageAgentQueued(ctx, id); err != nil || !ok {
			t.Fatalf("mark queued = (%v, %v)", ok, err)
		}
	}
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, delivered, nil); err != nil || !ok {
		t.Fatalf("settle delivered = (%v, %v)", ok, err)
	}

	if listed, err := db.ListAgentQueuedRoomMessages(ctx, time.Now().Add(time.Second)); err != nil || len(listed) != 1 || listed[0].ID != queued {
		t.Fatalf("listed = (%v, %v), want [%s]", listed, err, queued)
	}
	if listed, err := db.ListAgentQueuedRoomMessages(ctx, time.Now().Add(-time.Hour)); err != nil || len(listed) != 0 {
		t.Fatalf("listed before the queueing = (%v, %v), want none", listed, err)
	}

	failure := &RoomMessageFailure{Code: "agent_disconnected", Message: "acphost: agent connection closed"}
	ids, err := db.DropAgentQueuedRoomMessages(ctx, failure)
	if err != nil || len(ids) != 1 || ids[0] != queued {
		t.Fatalf("dropped = (%v, %v), want [%s]", ids, err, queued)
	}
	got, err := db.GetRoomMessage(ctx, queued)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RoomMessageNotSent || got.Failure == nil || got.Failure.Code != "agent_disconnected" {
		t.Fatalf("dropped row = %q, %+v", got.State, got.Failure)
	}
	for _, id := range []string{delivered, plain} {
		if m, _ := db.GetRoomMessage(ctx, id); m.State != RoomMessageSent {
			t.Fatalf("row %s = %q, want sent", id, m.State)
		}
	}
	if ids, err := db.DropAgentQueuedRoomMessages(ctx, failure); err != nil || len(ids) != 0 {
		t.Fatalf("second drop = (%v, %v), want none", ids, err)
	}
}

// Only a steer still queued becomes uncertain, and a later report from the
// agent still settles it.
func TestMarkRoomMessageAgentUncertainTakesOnlyAQueuedSteer(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	sent := func(key string) string {
		t.Helper()
		msg := testRoomMessage(t, db, RoomMessageSteerRequest, key)
		if err := db.CreateRoomMessage(ctx, msg); err != nil {
			t.Fatalf("CreateRoomMessage: %v", err)
		}
		if ok, err := db.ClaimRoomMessage(ctx, msg.ID, time.Now().UTC(), false, ""); err != nil || !ok {
			t.Fatalf("ClaimRoomMessage = (%v, %v)", ok, err)
		}
		if err := db.TransitionRoomMessage(ctx, msg.ID, RoomMessageSent, nil, nil); err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	queued, plain := sent("queued"), sent("plain")
	if ok, err := db.MarkRoomMessageAgentQueued(ctx, queued); err != nil || !ok {
		t.Fatalf("mark queued = (%v, %v)", ok, err)
	}
	failure := &RoomMessageFailure{Code: "write_uncertain", Message: "deliver now: broken pipe"}
	if ok, err := db.MarkRoomMessageAgentUncertain(ctx, plain, failure); err != nil || ok {
		t.Fatalf("mark a sent steer that was never queued = (%v, %v), want no change", ok, err)
	}
	if ok, err := db.MarkRoomMessageAgentUncertain(ctx, queued, failure); err != nil || !ok {
		t.Fatalf("mark uncertain = (%v, %v)", ok, err)
	}
	got, err := db.GetRoomMessage(ctx, queued)
	if err != nil || got.State != RoomMessageUncertain || got.AgentDelivery != "" || got.Failure == nil || got.Failure.Message != failure.Message {
		t.Fatalf("uncertain row = %+v, %v", got, err)
	}
	if ok, _ := db.MarkRoomMessageAgentUncertain(ctx, queued, failure); ok {
		t.Fatal("marked uncertain twice")
	}
	if listed, err := db.ListAgentQueuedRoomMessages(ctx, time.Now().Add(time.Second)); err != nil || len(listed) != 0 {
		t.Fatalf("listed = (%v, %v); an uncertain steer is not sent again after a restart", listed, err)
	}
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, queued, nil); err != nil || !ok {
		t.Fatalf("settle delivered = (%v, %v)", ok, err)
	}
}

// A sent message the session holds keeps its cause, is listed with the
// session's others oldest first, and only its author takes it back while it
// waits.
func TestHeldRoomMessagesKeepTheirCause(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	sent := func(m *RoomMessage, key string) string {
		t.Helper()
		msg := *m
		msg.IdempotencyKey = key
		if _, err := db.CreateClaimedRoomMessage(ctx, &msg); err != nil {
			t.Fatalf("CreateClaimedRoomMessage: %v", err)
		}
		if err := db.TransitionRoomMessage(ctx, msg.ID, RoomMessageSent, nil, nil); err != nil {
			t.Fatalf("TransitionRoomMessage: %v", err)
		}
		return msg.ID
	}
	ada := testRoomMessage(t, db, RoomMessageSteerRequest, "")
	first, second, behindTurn := sent(ada, "first"), sent(ada, "second"), sent(ada, "behind-turn")
	elsewhere := sent(testRoomMessage(t, db, RoomMessageSteerRequest, ""), "elsewhere")
	for id, cause := range map[string]string{first: CauseSandbox, second: CauseAgentNotRunning, elsewhere: CauseConversationNotOpen} {
		if ok, err := db.MarkRoomMessageAwaiting(ctx, id, cause); err != nil || !ok {
			t.Fatalf("MarkRoomMessageAwaiting(%s) = %v, %v", cause, ok, err)
		}
	}
	if ok, err := db.MarkRoomMessageAgentQueued(ctx, behindTurn); err != nil || !ok {
		t.Fatalf("MarkRoomMessageAgentQueued = %v, %v", ok, err)
	}
	if _, err := db.MarkRoomMessageAwaiting(ctx, first, "later"); err == nil {
		t.Fatal("a cause the store does not know was stored")
	}
	held, err := db.ListAwaitingRoomMessages(ctx, ada.RunID)
	if err != nil || len(held) != 2 || held[0].ID != first || held[0].Cause != CauseSandbox ||
		held[1].ID != second || held[1].Cause != CauseAgentNotRunning || held[1].AgentDelivery != AgentQueued {
		t.Fatalf("ListAwaitingRoomMessages = %+v, %v; want first then second with their causes", held, err)
	}

	bo := &domain.Member{DisplayName: "Bo", PublicKey: testKey(t, "bo@laptop"), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(ctx, bo); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	for name, take := range map[string]func() error{
		"by someone else":        func() error { return db.TakeBackRoomMessage(ctx, first, bo.ID, at) },
		"queued behind the turn": func() error { return db.TakeBackRoomMessage(ctx, behindTurn, ada.ActorID, at) },
	} {
		if err := take(); !errors.Is(err, ErrConflict) {
			t.Errorf("TakeBackRoomMessage %s = %v; want ErrConflict", name, err)
		}
	}
	if err := db.TakeBackRoomMessage(ctx, "room-missing", ada.ActorID, at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TakeBackRoomMessage of a missing message = %v; want ErrNotFound", err)
	}
	if err := db.TakeBackRoomMessage(ctx, first, ada.ActorID, at); err != nil {
		t.Fatalf("TakeBackRoomMessage by its author: %v", err)
	}
	if m, err := db.GetRoomMessage(ctx, first); err != nil || m.State != RoomMessageCancelled || m.DecidedBy != ada.ActorID || m.DecidedAt == nil || !m.DecidedAt.Equal(at) {
		t.Fatalf("message taken back = %+v, %v; want it cancelled by its author", m, err)
	}
	if err := db.TakeBackRoomMessage(ctx, first, ada.ActorID, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("TakeBackRoomMessage twice = %v; want ErrConflict", err)
	}
	if ok, err := db.MarkRoomMessageAwaiting(ctx, first, CauseSandbox); err != nil || ok {
		t.Fatalf("MarkRoomMessageAwaiting of a message taken back = %v, %v; want false", ok, err)
	}
	if held, err := db.ListAwaitingRoomMessages(ctx, ada.RunID); err != nil || len(held) != 1 || held[0].ID != second {
		t.Fatalf("ListAwaitingRoomMessages after the take back = %+v, %v; want only second", held, err)
	}
	// The session let it go: it waits for the agent with no cause.
	if ok, err := db.MarkRoomMessageAwaiting(ctx, second, ""); err != nil || !ok {
		t.Fatalf("MarkRoomMessageAwaiting with no cause = %v, %v", ok, err)
	}
	if m, err := db.GetRoomMessage(ctx, second); err != nil || m.State != RoomMessageSent || m.AgentDelivery != AgentQueued || m.Cause != "" {
		t.Fatalf("message the session let go = %+v, %v; want it sent, queued, with no cause", m, err)
	}
}
