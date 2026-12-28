package collab

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A server that stops between taking a message for the agent and writing it
// to the agent leaves the message uncertain after the restart, with why, so
// its sender can send it again; one whose write was done still reads sent.
func TestAMessageTakenWhenTheServerStoppedReadsUncertain(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	ctx := context.Background()
	unwritten := f.send(t, svc, "taken, not written")
	written := f.send(t, svc, "taken and written")
	for _, m := range []*store.RoomMessage{unwritten, written} {
		if taken, err := f.db.TakeRoomMessage(ctx, m.ID); err != nil || !taken {
			t.Fatalf("take = (%v, %v)", taken, err)
		}
	}
	if err := f.db.ConfirmRoomMessage(ctx, written.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	// The restart's start time is after every write before it.
	time.Sleep(10 * time.Millisecond)
	restarted := f.service(t)
	if got := f.row(t, unwritten.ID); got.State != store.RoomMessageUncertain || got.AgentDelivery != "" || got.Failure == nil || got.Failure.Code != "write_uncertain" {
		t.Fatalf("after the restart the message not written is %s, %q, %+v; want uncertain, with why", got.State, got.AgentDelivery, got.Failure)
	}
	if got := f.row(t, written.ID); got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentDelivered {
		t.Fatalf("after the restart the written message is %s, %q; want sent and delivered", got.State, got.AgentDelivery)
	}
	again, err := restarted.Post(ctx, MessageInput{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: f.owner.ID,
		Kind: store.RoomMessageSteerRequest, Body: unwritten.Body, IdempotencyKey: "sent again"})
	if err != nil || again.Message.State != store.RoomMessageSent {
		t.Fatalf("sending it again = %+v, %v; want it sent", again.Message, err)
	}
}

// The agent's turn can report a message accepted while the write handing it
// over has not returned yet; only that write's end records it written, so
// a server that stops first leaves it uncertain.
func TestAMessageSettledBeforeItsWriteEndsStaysTaken(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	ctx := context.Background()
	sent := f.send(t, svc, "settled first")
	if taken, err := f.db.TakeRoomMessage(ctx, sent.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	f.session.mu.Lock()
	delivered := f.session.held[sent.ID]
	f.session.mu.Unlock()
	delivered(nil)
	if got := f.row(t, sent.ID); got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentTaken {
		t.Fatalf("settled before its write ended, the message is %s, %q; want sent and taken", got.State, got.AgentDelivery)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	// The restart's start time is after every write before it.
	time.Sleep(10 * time.Millisecond)
	f.service(t)
	if got := f.row(t, sent.ID); got.State != store.RoomMessageUncertain || got.Failure == nil || got.Failure.Code != "write_uncertain" {
		t.Fatalf("after the restart the message is %s, %q, %+v; want uncertain, with why", got.State, got.AgentDelivery, got.Failure)
	}
}
