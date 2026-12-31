package collab

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// An admin's message held for later that becomes due on a protected session
// still reaches the session: protection keeps the owner's and admins'
// messages.
func TestAnAdminsMessageThatBecomesDueOnAProtectedSessionIsDelivered(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	ctx := context.Background()
	admin := &domain.Member{DisplayName: "Grace", TailnetLogin: "grace@example.com", Role: domain.RoleAdmin}
	if err := f.db.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SetWorkspaceOwner(ctx, f.ws.ID, admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(-time.Second)
	msg := &store.RoomMessage{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: admin.ID, Kind: store.RoomMessageSteerRequest,
		Body: "admin's", IdempotencyKey: "admin's", DeliverAfter: &due}
	if err := f.db.CreateRoomMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if err := svc.Protect(ctx, f.run.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.DeliverDue(ctx, 0); err != nil || n != 1 {
		t.Fatalf("deliver due = (%d, %v), want the admin's message", n, err)
	}
	if got := f.row(t, msg.ID); got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentQueued {
		t.Fatalf("the admin's message is %s, %q, %+v; want sent and waiting for the agent", got.State, got.AgentDelivery, got.Failure)
	}
	f.session.mu.Lock()
	defer f.session.mu.Unlock()
	if f.session.held[msg.ID] == nil {
		t.Fatal("the session was not handed the admin's message")
	}
}

// The owner's message a protected session holds is handed to the session
// again after a restart, as any held message is.
func TestAnOwnersHeldMessageIsSentAgainAfterARestartWhileProtected(t *testing.T) {
	f := newHeldFixture(t)
	svc := f.service(t)
	sent := f.send(t, svc, "owner's")
	if err := svc.Protect(context.Background(), f.run.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	f.session.mu.Lock()
	f.session.held, f.session.redeliver = map[string]func(error){}, nil
	f.session.mu.Unlock()
	// The restart's cutoff must come after the message's last write.
	time.Sleep(10 * time.Millisecond)
	f.service(t)
	var got *store.RoomMessage
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got = f.row(t, sent.ID); got.State != store.RoomMessageSent || f.redelivered() == 1 {
			break
		}
	}
	if got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentQueued || f.redelivered() != 1 {
		t.Fatalf("after the restart the owner's message is %s, %q, %+v, handed over %d times; want sent and held again, once", got.State, got.AgentDelivery, got.Failure, f.redelivered())
	}
}

func (f *heldFixture) redelivered() int {
	f.session.mu.Lock()
	defer f.session.mu.Unlock()
	return len(f.session.redeliver)
}

// recordingBus keeps every event published through it.
type recordingBus struct {
	events.Bus
	mu  sync.Mutex
	got []events.Event
}

func (b *recordingBus) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	b.mu.Lock()
	b.got = append(b.got, e)
	b.mu.Unlock()
	return b.Bus.Publish(ctx, e)
}

// An owner made a viewer, who may no longer steer the session, has the
// message waiting for its agent cancelled when they protect it: its row says
// why at once, and the room is told it changed.
func TestAnOwnerWhoMayNotSteerHasTheirWaitingMessageCancelledWithTheReason(t *testing.T) {
	f := newHeldFixture(t)
	inproc, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inproc.Close() })
	bus := &recordingBus{Bus: inproc}
	f.bus = bus
	svc := f.service(t)
	ctx := context.Background()
	sent := f.send(t, svc, "owner's")
	if _, err = f.db.SetMemberRole(ctx, f.owner.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	if err = svc.Protect(ctx, f.run.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.row(t, sent.ID); got.State != store.RoomMessageCancelled || got.Failure == nil || *got.Failure != store.ProtectedFailure {
		t.Fatalf("the owner's message is %s, %+v; want cancelled with the protection's reason", got.State, got.Failure)
	}
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if !slices.ContainsFunc(bus.got, func(e events.Event) bool {
		p, ok := e.Payload.(events.RoomMessagePayload)
		return ok && p.MessageID == sent.ID && p.State == string(store.RoomMessageCancelled)
	}) {
		t.Fatalf("no event says the owner's message was cancelled: %+v", bus.got)
	}
}

// The owner of a protected session who may no longer steer it, made a
// viewer, has a message that becomes due refused for the protection, as its
// take would be.
func TestAnOwnersDueMessageIsRefusedOnceTheyMayNotSteerTheProtectedSession(t *testing.T) {
	f := newHeldFixture(t)
	// Only the explicit DeliverDue may claim the message after the role change.
	svc := f.serviceWith(t, func(c *Config) { c.Ready = make(chan struct{}) })
	ctx := context.Background()
	due := time.Now().Add(-time.Second)
	msg := &store.RoomMessage{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: f.owner.ID, Kind: store.RoomMessageSteerRequest,
		Body: "owner's", IdempotencyKey: "owner's", DeliverAfter: &due}
	if err := f.db.CreateRoomMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if err := svc.Protect(ctx, f.run.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SetMemberRole(ctx, f.owner.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeliverDue(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if got := f.row(t, msg.ID); got.State != store.RoomMessageNotSent || got.Failure == nil || *got.Failure != store.ProtectedFailure {
		t.Fatalf("the owner's message is %s, %+v; want not sent for the protection", got.State, got.Failure)
	}
}
