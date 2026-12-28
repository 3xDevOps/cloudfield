package store

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// refusedWith fails t unless the take of m was refused with code.
func refusedWith(t *testing.T, db *DB, m *RoomMessage, code string) {
	t.Helper()
	taken, err := db.TakeRoomMessage(context.Background(), m.ID)
	var refused *SteerRefusedError
	if taken || !errors.As(err, &refused) || refused.Failure.Code != code {
		t.Fatalf("take of %q = (%v, %v), want refused with %s", m.Body, taken, err, code)
	}
}

func mustTake(t *testing.T, db *DB, m *RoomMessage) {
	t.Helper()
	if taken, err := db.TakeRoomMessage(context.Background(), m.ID); err != nil || !taken {
		t.Fatalf("take of %q = (%v, %v), want taken", m.Body, taken, err)
	}
}

// The take checks again that the sender may steer the session under the
// workspace's steering policy as it is at the take: once only owners and
// admins may steer others' sessions, the owner's and an admin's messages are
// taken and a collaborator's is not, unless the policy is relaxed again
// before the take.
func TestATakeChecksTheSteerPolicyAgain(t *testing.T) {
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
	relaxed := waitingFrom(t, db, mate, mate.ActorID, "teammate, taken once relaxed")
	if err := db.SetWorkspaceSteerOthers(ctx, mate.WorkspaceID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	mustTake(t, db, owners)
	mustTake(t, db, admins)
	refusedWith(t, db, mate, "steer_denied")
	if got, err := db.GetRoomMessage(ctx, mate.ID); err != nil || got.AgentDelivery != AgentQueued {
		t.Fatalf("the refused message is %+v, %v; want it left as it was", got, err)
	}
	if err := db.SetWorkspaceSteerOthers(ctx, mate.WorkspaceID, ""); err != nil {
		t.Fatal(err)
	}
	mustTake(t, db, relaxed)
}

// The take checks again the sender's role and access as they are at the
// take: a collaborator made a viewer, one whose grant to the workspace is
// revoked, and one removed from the server are each refused.
func TestATakeChecksTheSendersRoleAndAccessAgain(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	mate := waitingSteer(t, db, "made a viewer")
	if _, err := db.SetMemberRole(ctx, mate.ActorID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, db, mate, "steer_denied")
	if _, err := db.SetMemberRole(ctx, mate.ActorID, domain.RoleCollaborator, ""); err != nil {
		t.Fatal(err)
	}
	revoked := waitingFrom(t, db, mate, mate.ActorID, "grant revoked")
	given := waitingFrom(t, db, mate, mate.ActorID, "given back after the revoke")
	mustTake(t, db, given)
	if err := db.RevokeWorkspaceGrant(ctx, mate.WorkspaceID, mate.ActorID, ""); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, db, revoked, "steer_denied")
	if waits, err := db.GiveBackRoomMessage(ctx, given.ID); waits || !errors.As(err, new(*SteerRefusedError)) {
		t.Fatalf("give back after the revoke = (%v, %v), want refused", waits, err)
	}
	if err := db.GrantWorkspace(ctx, mate.WorkspaceID, mate.ActorID, ""); err != nil {
		t.Fatal(err)
	}
	removed := waitingFrom(t, db, mate, mate.ActorID, "removed")
	super := &domain.Member{DisplayName: "Root", PublicKey: testKey(t, "root@laptop"), Color: "#911eb4", Role: domain.RoleSuperAdmin}
	if err := db.CreateMember(ctx, super); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteMember(ctx, mate.ActorID, super.ID); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, db, removed, "access_revoked")
}
