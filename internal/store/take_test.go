package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// waitingSteer stores a steer that waits behind its session's agent's turn,
// in one session of its own, from a teammate of the session's owner; both
// reach the session's workspace.
func waitingSteer(t *testing.T, db *DB, key string) *RoomMessage {
	t.Helper()
	msg := testRoomMessage(t, db, RoomMessageSteerRequest, key)
	mate := mustCreateTeammate(t, db)
	for _, m := range []domain.MemberID{msg.ActorID, mate.ID} {
		if err := db.GrantWorkspace(context.Background(), msg.WorkspaceID, m, ""); err != nil {
			t.Fatal(err)
		}
	}
	return waitingFrom(t, db, msg, mate.ID, key)
}

// waitingFrom stores a steer from actor that waits behind the turn of the
// session like stores.
func waitingFrom(t *testing.T, db *DB, like *RoomMessage, actor domain.MemberID, key string) *RoomMessage {
	t.Helper()
	ctx := context.Background()
	msg := &RoomMessage{WorkspaceID: like.WorkspaceID, RunID: like.RunID, ActorID: actor, Kind: RoomMessageSteerRequest, Body: key, IdempotencyKey: key}
	if _, err := db.CreateClaimedRoomMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.MarkRoomMessageWaiting(ctx, msg.ID, time.Now(), ""); err != nil || !ok {
		t.Fatalf("mark waiting = (%v, %v)", ok, err)
	}
	return msg
}

// protectRun protects msg's session as its owner.
func protectRun(t *testing.T, db *DB, msg *RoomMessage) []*RoomMessage {
	t.Helper()
	run, err := db.GetRun(context.Background(), msg.RunID)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := db.SetRunProtectedAndCancelQueuedSteerRequests(context.Background(), msg.RunID, true, run.MemberID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return cancelled
}

// Only a message recorded waiting for the agent is taken: not one claimed
// for a delivery, nor one sent without waiting.
func TestOnlyAWaitingMessageIsTaken(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := testRoomMessage(t, db, RoomMessageSteerRequest, "claimed")
	if err := db.GrantWorkspace(ctx, msg.WorkspaceID, msg.ActorID, ""); err != nil {
		t.Fatal(err)
	}
	claimed := &RoomMessage{WorkspaceID: msg.WorkspaceID, RunID: msg.RunID, ActorID: msg.ActorID, Kind: RoomMessageSteerRequest, Body: "claimed", IdempotencyKey: "claimed"}
	if _, err := db.CreateClaimedRoomMessage(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	if taken, err := db.TakeRoomMessage(ctx, claimed.ID); err != nil || taken {
		t.Fatalf("take of a claimed message = (%v, %v), want refused", taken, err)
	}
	if err := db.TransitionRoomMessage(ctx, claimed.ID, RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if taken, err := db.TakeRoomMessage(ctx, claimed.ID); err != nil || taken {
		t.Fatalf("take of a message sent without waiting = (%v, %v), want refused", taken, err)
	}
	if ok, err := db.MarkRoomMessageWaiting(ctx, claimed.ID, time.Now(), ""); err != nil || ok {
		t.Fatalf("mark waiting of a message sent without waiting = (%v, %v), want refused", ok, err)
	}
	waiting := waitingFrom(t, db, msg, msg.ActorID, "waiting")
	if taken, err := db.TakeRoomMessage(ctx, waiting.ID); err != nil || !taken {
		t.Fatalf("take of the waiting message = (%v, %v), want taken", taken, err)
	}
}

// A message once taken never waits again: not after its write is recorded
// done, nor after a doubt about it, and the waiting write refuses it in every
// such state.
func TestATakenMessageNeverWaitsAgain(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	like := testRoomMessage(t, db, RoomMessageSteerRequest, "like")
	if err := db.GrantWorkspace(ctx, like.WorkspaceID, like.ActorID, ""); err != nil {
		t.Fatal(err)
	}
	doubt := &RoomMessageFailure{Code: "agent_disconnected", Message: "acphost: agent connection closed"}
	for name, after := range map[string]func(id string) error{
		"confirmed": func(id string) error { return db.ConfirmRoomMessage(ctx, id) },
		"left uncertain": func(id string) error {
			_, err := db.MarkRoomMessageAgentUncertain(ctx, id, doubt)
			return err
		},
		"confirmed, then left uncertain": func(id string) error {
			if err := db.ConfirmRoomMessage(ctx, id); err != nil {
				return err
			}
			_, err := db.MarkRoomMessageAgentUncertain(ctx, id, doubt)
			return err
		},
	} {
		msg := waitingFrom(t, db, like, like.ActorID, name)
		if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
			t.Fatalf("%s: take = (%v, %v)", name, taken, err)
		}
		if err := after(msg.ID); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ok, err := db.MarkRoomMessageWaiting(ctx, msg.ID, time.Now(), CauseSandbox); err != nil || ok {
			t.Errorf("%s: mark waiting = (%v, %v), want refused", name, ok, err)
		}
		if name != "left uncertain" {
			if back, err := db.GiveBackRoomMessage(ctx, msg.ID); err != nil || back {
				t.Errorf("%s: give back = (%v, %v), want refused", name, back, err)
			}
		}
		if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || taken {
			t.Errorf("%s: take again = (%v, %v), want refused", name, taken, err)
		}
	}
}

func TestACancelledMessageCannotBeTaken(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "cancelled")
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

// A cancelled message no longer reads as waiting for the agent, nor held for
// anything.
func TestACancelledMessageKeepsNoQueueOrHold(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "held")
	if ok, err := db.MarkRoomMessageAwaiting(ctx, msg.ID, CauseSandbox); err != nil || !ok {
		t.Fatalf("hold = (%v, %v)", ok, err)
	}
	cancelled := protectRun(t, db, msg)
	if len(cancelled) != 1 || cancelled[0].AgentDelivery != "" || cancelled[0].Cause != "" {
		t.Fatalf("protection cancelled %+v; want no agent delivery and no cause", cancelled)
	}
	if got, err := db.GetRoomMessage(ctx, msg.ID); err != nil || got.State != RoomMessageCancelled || got.AgentDelivery != "" || got.Cause != "" {
		t.Fatalf("the cancelled message is %+v, %v; want cancelled, no agent delivery, no cause", got, err)
	}
}

func TestATakenMessageIsNotCancelledByProtect(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "taken")
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	if cancelled := protectRun(t, db, msg); len(cancelled) != 0 {
		t.Fatalf("protection cancelled %+v, want the taken message left alone", cancelled)
	}
	if got, err := db.GetRoomMessage(ctx, msg.ID); err != nil || got.State != RoomMessageSent || got.AgentDelivery != AgentTaken {
		t.Fatalf("the taken message is %+v, %v; want sent and taken", got, err)
	}
	if again, err := db.TakeRoomMessage(ctx, msg.ID); !errors.Is(err, ErrProtected) || again {
		t.Fatalf("a second take = (%v, %v), want refused", again, err)
	}
}

// A message the agent did not get waits again, unless its session was
// protected since it was taken.
func TestAGivenBackMessageWaitsAgainUnlessTheSessionIsProtected(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "given back")
	for _, protected := range []bool{false, true} {
		if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
			t.Fatalf("take = (%v, %v)", taken, err)
		}
		if protected {
			protectRun(t, db, msg)
		}
		if waits, err := db.GiveBackRoomMessage(ctx, msg.ID); waits == protected || errors.Is(err, ErrProtected) != protected {
			t.Fatalf("give back with protection %t = (%v, %v)", protected, waits, err)
		}
	}
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); !errors.Is(err, ErrProtected) || taken {
		t.Fatalf("take in the protected session = (%v, %v), want refused", taken, err)
	}
}

// Protection cancels the waiting messages of other members, and the owner's
// and an admin's still reach the agent: who may is read when the message is
// taken, so one who lost the ownership or the admin role since may not.
func TestProtectKeepsTheMessagesOfTheOwnerAndAdmins(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	mate := waitingSteer(t, db, "teammate")
	run, err := db.GetRun(ctx, mate.RunID)
	if err != nil {
		t.Fatal(err)
	}
	admin := &domain.Member{DisplayName: "Grace", PublicKey: testKey(t, "grace@laptop"), Color: "#4363d8", Role: domain.RoleAdmin}
	if err := db.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetWorkspaceOwner(ctx, mate.WorkspaceID, admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	owners := waitingFrom(t, db, mate, run.MemberID, "owner")
	admins := waitingFrom(t, db, mate, admin.ID, "admin")
	cancelled := protectRun(t, db, mate)
	if len(cancelled) != 1 || cancelled[0].ID != mate.ID || *cancelled[0].Failure != ProtectedFailure {
		t.Fatalf("protection cancelled %+v; want the teammate's message alone, with the protection's reason", cancelled)
	}
	for _, m := range []*RoomMessage{owners, admins} {
		if taken, err := db.TakeRoomMessage(ctx, m.ID); err != nil || !taken {
			t.Fatalf("take of the %s's message in the protected session = (%v, %v), want taken", m.Body, taken, err)
		}
	}

	ownersNext := waitingFrom(t, db, mate, run.MemberID, "owner, then handed off")
	adminsNext := waitingFrom(t, db, mate, admin.ID, "admin, then not")
	if cancelled := protectRun(t, db, mate); len(cancelled) != 0 {
		t.Fatalf("protection again cancelled %+v, want nothing", cancelled)
	}
	if err := db.TransferRun(ctx, run.ID, mate.ActorID); err != nil {
		t.Fatal(err)
	}
	other := &domain.Member{DisplayName: "Lin", PublicKey: testKey(t, "lin@laptop"), Color: "#3cb44b", Role: domain.RoleAdmin}
	if err := db.CreateMember(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetWorkspaceOwner(ctx, mate.WorkspaceID, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*RoomMessage{ownersNext, adminsNext} {
		if taken, err := db.TakeRoomMessage(ctx, m.ID); !errors.Is(err, ErrProtected) || taken {
			t.Fatalf("take of the message from the %s = (%v, %v), want refused", m.Body, taken, err)
		}
	}
}

// An admin's message waits through protection only while the admin reaches
// every workspace of the session, extra repositories included, as changing
// its protection needs.
func TestProtectCancelsTheMessageOfAnAdminWhoNoLongerReachesTheSession(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	mate := waitingSteer(t, db, "teammate")
	extra := domain.Workspace{Name: "extra"}
	if err := db.CreateWorkspace(ctx, &extra); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRunRepos(ctx, mate.RunID, []domain.RunRepo{{WorkspaceID: extra.ID, Name: "extra", Path: "/repos/extra"}}); err != nil {
		t.Fatal(err)
	}
	admin := &domain.Member{DisplayName: "Grace", PublicKey: testKey(t, "grace@laptop"), Color: "#4363d8", Role: domain.RoleAdmin}
	if err := db.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetWorkspaceOwner(ctx, mate.WorkspaceID, admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.GrantWorkspace(ctx, extra.ID, admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	later := waitingFrom(t, db, mate, admin.ID, "taken after the revoke")
	if cancelled := protectRun(t, db, mate); len(cancelled) != 1 || cancelled[0].ID != mate.ID {
		t.Fatalf("protection cancelled %+v; want the teammate's message alone", cancelled)
	}
	if err := db.RevokeWorkspaceGrant(ctx, extra.ID, admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	if taken, err := db.TakeRoomMessage(ctx, later.ID); !errors.Is(err, ErrProtected) || taken {
		t.Fatalf("take of the message of an admin who no longer reaches the extra repository = (%v, %v), want refused", taken, err)
	}
	if _, err := db.SetRunProtectedAndCancelQueuedSteerRequests(ctx, mate.RunID, false, admin.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	now := waitingFrom(t, db, mate, admin.ID, "waiting at the protect")
	if cancelled := protectRun(t, db, mate); len(cancelled) != 2 {
		t.Fatalf("protection cancelled %+v; want both messages of the admin who no longer reaches the extra repository", cancelled)
	} else if cancelled[1].ID != now.ID {
		t.Fatalf("protection cancelled %+v; want %s among them", cancelled, now.ID)
	}
}

// The owner of a protected session keeps a message waiting only while they
// may steer it, with the collaborator role: an owner made a viewer has their
// messages cancelled at protection, and those left waiting are not taken.
func TestAnOwnerWhoMayNotSteerKeepsNoMessageThroughProtection(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	mate := waitingSteer(t, db, "teammate")
	run, err := db.GetRun(ctx, mate.RunID)
	if err != nil {
		t.Fatal(err)
	}
	waitingFrom(t, db, mate, run.MemberID, "waiting at the protect")
	held := &RoomMessage{WorkspaceID: mate.WorkspaceID, RunID: mate.RunID, ActorID: run.MemberID, Kind: RoomMessageSteerRequest, Body: "held for moderation", IdempotencyKey: "held for moderation"}
	if err := db.CreateRoomMessage(ctx, held); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetMemberRole(ctx, run.MemberID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	cancelled := protectRun(t, db, mate)
	if len(cancelled) != 3 {
		t.Fatalf("protection cancelled %+v; want the teammate's message and both of the owner made a viewer", cancelled)
	}
	for _, m := range cancelled {
		if m.Failure == nil || *m.Failure != ProtectedFailure {
			t.Fatalf("message %s cancelled with %+v; want the protection's reason", m.ID, m.Failure)
		}
	}
	if _, err := db.SetRunProtectedAndCancelQueuedSteerRequests(ctx, run.ID, false, run.MemberID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetMemberRole(ctx, run.MemberID, domain.RoleCollaborator, ""); err != nil {
		t.Fatal(err)
	}
	later := waitingFrom(t, db, mate, run.MemberID, "waiting through the protect")
	if cancelled := protectRun(t, db, mate); len(cancelled) != 0 {
		t.Fatalf("protection cancelled %+v; want the owner's message kept", cancelled)
	}
	if _, err := db.SetMemberRole(ctx, run.MemberID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	if taken, err := db.TakeRoomMessage(ctx, later.ID); !errors.Is(err, ErrProtected) || taken {
		t.Fatalf("take of the message of an owner made a viewer = (%v, %v), want refused", taken, err)
	}
}

// A message reads taken from its take until its write to the agent is
// recorded done. After a server exit, one still taken reads uncertain, so
// its sender can send it again, and one whose write was done reads sent.
func TestAMessageTakenButNotWrittenReadsUncertainAfterARestart(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	written := waitingSteer(t, db, "written")
	unwritten := waitingFrom(t, db, written, written.ActorID, "not written")
	for _, m := range []*RoomMessage{written, unwritten} {
		if taken, err := db.TakeRoomMessage(ctx, m.ID); err != nil || !taken {
			t.Fatalf("take = (%v, %v)", taken, err)
		}
	}
	if err := db.ConfirmRoomMessage(ctx, written.ID); err != nil {
		t.Fatal(err)
	}
	failure := &RoomMessageFailure{Code: "write_uncertain"}
	ids, err := db.UnconfirmRoomMessages(ctx, time.Now().Add(time.Second), failure)
	if err != nil || len(ids) != 1 || ids[0] != unwritten.ID {
		t.Fatalf("unconfirm = (%v, %v), want the message not written", ids, err)
	}
	if got, err := db.GetRoomMessage(ctx, unwritten.ID); err != nil || got.State != RoomMessageUncertain || got.AgentDelivery != "" || got.Failure == nil || *got.Failure != *failure {
		t.Fatalf("the message not written is %+v, %v; want uncertain", got, err)
	}
	if got, err := db.GetRoomMessage(ctx, written.ID); err != nil || got.State != RoomMessageSent || got.AgentDelivery != AgentDelivered {
		t.Fatalf("the written message is %+v, %v; want sent and delivered", got, err)
	}
}

// Taking records the hand-over before the agent answers, so a refusal by
// the agent still settles the message as not sent.
func TestATakenMessageTheAgentRefusedIsNotSent(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "refused")
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, msg.ID, &RoomMessageFailure{Code: "agent_refused"}); err != nil || !ok {
		t.Fatalf("settle the refusal = (%v, %v)", ok, err)
	}
	if got, err := db.GetRoomMessage(ctx, msg.ID); err != nil || got.State != RoomMessageNotSent || got.AgentDelivery != "" {
		t.Fatalf("the refused message is %+v, %v; want not sent, and not handed to the agent", got, err)
	}
}

// A taken message whose give-back is refused, as its sender may no longer
// steer the session, settles not sent and no longer reads taken.
func TestAMessageRefusedAtItsGiveBackSettlesNotTaken(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	msg := waitingSteer(t, db, "given back")
	if taken, err := db.TakeRoomMessage(ctx, msg.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	if err := db.SetWorkspaceSteerOthers(ctx, msg.WorkspaceID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	var refused *SteerRefusedError
	if waits, err := db.GiveBackRoomMessage(ctx, msg.ID); waits || !errors.As(err, &refused) {
		t.Fatalf("give back = (%v, %v), want refused", waits, err)
	}
	if ok, err := db.SettleRoomMessageAgentDelivery(ctx, msg.ID, &refused.Failure); err != nil || !ok {
		t.Fatalf("settle = (%v, %v)", ok, err)
	}
	got, err := db.GetRoomMessage(ctx, msg.ID)
	if err != nil || got.State != RoomMessageNotSent || got.AgentDelivery != "" || got.Failure == nil || got.Failure.Code != "steer_denied" {
		t.Fatalf("the message is %+v, %v; want not sent with steer_denied, not handed to the agent", got, err)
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
