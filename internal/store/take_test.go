package store

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// waitingSteer stores a steer that waits behind its session's agent's turn,
// in one session of its own, sent by via.
func waitingSteer(t *testing.T, db *DB, key, via string) *RoomMessage {
	t.Helper()
	ctx := context.Background()
	msg := testRoomMessage(t, db, RoomMessageSteerRequest, key)
	msg.Via = via
	if _, err := db.CreateClaimedRoomMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if err := db.TransitionRoomMessage(ctx, msg.ID, RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.MarkRoomMessageAgentQueued(ctx, msg.ID); err != nil || !ok {
		t.Fatalf("mark queued = (%v, %v)", ok, err)
	}
	return msg
}

func protectRun(t *testing.T, db *DB, msg *RoomMessage) []*RoomMessage {
	t.Helper()
	cancelled, err := db.SetRunProtectedAndCancelQueuedSteerRequests(context.Background(), msg.RunID, true, msg.ActorID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return cancelled
}

func TestACancelledMessageCannotBeTaken(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "cancelled", "")
	if cancelled := protectRun(t, db, msg); len(cancelled) != 1 || cancelled[0].State != RoomMessageCancelled || *cancelled[0].Failure != ProtectedFailure {
		t.Fatalf("protection cancelled %+v; want the waiting message, with the protection's reason", cancelled)
	}
	if _, err := db.SetRunProtectedAndCancelQueuedSteerRequests(ctx, msg.RunID, false, msg.ActorID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || taken {
		t.Fatalf("take of the cancelled message after unprotect = (%v, %v), want refused", taken, err)
	}
}

func TestATakenMessageIsNotCancelledByProtect(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "taken", "")
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	if cancelled := protectRun(t, db, msg); len(cancelled) != 0 {
		t.Fatalf("protection cancelled %+v, want the taken message left alone", cancelled)
	}
	if got, err := db.GetRoomMessage(ctx, msg.ID); err != nil || got.State != RoomMessageSent || got.AgentDelivery != AgentDelivered {
		t.Fatalf("the taken message is %+v, %v; want sent and delivered", got, err)
	}
	if again, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || again {
		t.Fatalf("a second take = (%v, %v), want refused", again, err)
	}
}

// A message the agent did not get waits again, unless its session was
// protected since it was taken.
func TestAGivenBackMessageWaitsAgainUnlessTheSessionIsProtected(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "given back", "")
	for _, protected := range []bool{false, true} {
		if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
			t.Fatalf("take = (%v, %v)", taken, err)
		}
		if protected {
			protectRun(t, db, msg)
		}
		if waits, err := db.GiveBackRoomMessage(ctx, msg.ID); err != nil || waits == protected {
			t.Fatalf("give back with protection %t = (%v, %v)", protected, waits, err)
		}
	}
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || taken {
		t.Fatalf("take in the protected session = (%v, %v), want refused", taken, err)
	}
}

// Taking records the hand-over before the agent answers, so a refusal by
// the agent still settles the message as not sent.
func TestATakenMessageTheAgentRefusedIsNotSent(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "refused", "")
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, msg.ID, &RoomMessageFailure{Code: "agent_refused"}); err != nil || !ok {
		t.Fatalf("settle the refusal = (%v, %v)", ok, err)
	}
	if got, err := db.GetRoomMessage(ctx, msg.ID); err != nil || got.State != RoomMessageNotSent {
		t.Fatalf("the refused message is %+v, %v; want not sent", got, err)
	}
}

// A mail wake notice protection cancels is the server's: it gets no reason,
// which would show it as its author's own cancelled message.
func TestACancelledMailWakeNoticeGetsNoReason(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	notice := testRoomMessage(t, db, RoomMessageSteerRequest, "wake")
	notice.Via = domain.ViaAgentMail
	if err := db.CreateRoomMessage(ctx, notice); err != nil {
		t.Fatal(err)
	}
	cancelled := protectRun(t, db, notice)
	if len(cancelled) != 1 || cancelled[0].State != RoomMessageCancelled || cancelled[0].Failure != nil {
		t.Fatalf("protection cancelled %+v; want the notice, with no reason", cancelled)
	}
}
