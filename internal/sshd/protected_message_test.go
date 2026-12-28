package sshd

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A protected session takes a new message from its owner with the
// collaborator role and from an admin, through run.inject and the room the
// server wires, and wakes for it. Every other member is refused with the
// protection's reason before anything wakes.
func TestAProtectedSessionTakesAMessageOnlyFromItsOwnerAndAnAdmin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, owner := addMember(t, e, "Olga", domain.RoleCollaborator, false)
	_, admin := addMember(t, e, "Grace", domain.RoleAdmin, false)
	_, teammate := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: owner.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetRunProtected(ctx, run.ID, true); err != nil {
		t.Fatal(err)
	}
	var (
		mu       sync.Mutex
		injected []domain.MemberID
	)
	rooms, err := collab.New(collab.Config{Store: e.db, Runs: e.store, Workspaces: e.db,
		Inject: func(_ context.Context, _ domain.RunID, actor domain.MemberID, _ domain.AgentPrompt, _ bool, _ func(error)) (string, error) {
			mu.Lock()
			injected = append(injected, actor)
			mu.Unlock()
			return "", nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rooms.Close() })
	e.srv.cfg.Services.Rooms = rooms
	send := func(who *domain.Member) (protocol.RunRoomPostResult, error) {
		var out protocol.RunRoomPostResult
		callErr := handlerCallJSON(t, e, who.ID, protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: string(run.ID), Message: "from " + who.DisplayName, IdempotencyKey: "key-" + who.DisplayName,
		}, &out)
		return out, callErr
	}
	woken := func() int {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		n := 0
		for _, id := range e.runs.woken {
			if id == run.ID {
				n++
			}
		}
		return n
	}

	for _, who := range []*domain.Member{teammate, viewer} {
		_, sendErr := send(who)
		var pe *protocol.Error
		if !errors.As(sendErr, &pe) || pe.Code != protocol.CodeDenied {
			t.Fatalf("%s's message = %v, want refused", who.DisplayName, sendErr)
		}
		if who == teammate && pe.Message != "run.inject: permission denied: session is protected: only its owner or an admin may steer" {
			t.Fatalf("%s is told %q, want the protection's reason", who.DisplayName, pe.Message)
		}
	}
	if n := woken(); n != 0 {
		t.Fatalf("refused messages woke the session %d times", n)
	}

	got, err := send(owner)
	if err != nil || got.Receipt != string(collab.ReceiptSent) {
		t.Fatalf("the owner's message = %+v, %v; want it sent", got, err)
	}
	mu.Lock()
	reached := slices.Clone(injected)
	mu.Unlock()
	if !slices.Equal(reached, []domain.MemberID{owner.ID}) {
		t.Fatalf("the agent got messages from %v, want the owner's", reached)
	}
	// Nobody controls the session, so an admin's message is held for its
	// owner as on any session.
	got, err = send(admin)
	if err != nil || got.Message.State != protocol.RoomMessageQueued || got.Message.DeliverAfter == nil {
		t.Fatalf("the admin's message = %+v, %v; want it held for the owner", got.Message, err)
	}
	if n := woken(); n != 2 {
		t.Fatalf("the owner's and the admin's messages woke the session %d times, want 2", n)
	}

	if _, err = e.db.SetMemberRole(ctx, owner.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	owner.DisplayName = "Olga as a viewer"
	_, err = send(owner)
	wantDenied(t, err, "the message of the owner made a viewer")
	page, err := e.db.ListRoomMessages(ctx, e.ws.ID, run.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var senders []domain.MemberID
	for _, m := range page.Items {
		if m.Kind == store.RoomMessageSteerRequest {
			senders = append(senders, m.ActorID)
		}
	}
	slices.Sort(senders)
	want := []domain.MemberID{owner.ID, admin.ID}
	slices.Sort(want)
	if !slices.Equal(senders, want) {
		t.Fatalf("the room stored messages from %v, want only the owner's and the admin's", senders)
	}
}
