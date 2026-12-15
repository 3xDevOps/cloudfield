package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
)

type peerPolicyFixture struct {
	*peerFixture
	policy            PeerPolicyStore
	a, bDevice, admin peer.Device
	signed            map[domain.MemberID]bool
}

func newPeerPolicyFixture(t *testing.T) *peerPolicyFixture {
	t.Helper()
	f := &peerPolicyFixture{peerFixture: newPeerFixture(t), signed: make(map[domain.MemberID]bool)}
	ctx := t.Context()
	if _, err := f.DB.db.ExecContext(ctx, peer.PolicySchema); err != nil {
		t.Fatal(err)
	}
	admin := &domain.Member{DisplayName: "Workspace owner", Role: domain.RoleAdmin, PublicKey: testKey(t, "owner")}
	if err := f.DB.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.SetWorkspaceOwner(ctx, f.r.Workspace, admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	register := func(member domain.MemberID) peer.Device {
		t.Helper()
		key := testKey(t, "")
		if err := mustRegisterDevice(t, f.DB, member, string(member), key); err != nil {
			t.Fatal(err)
		}
		dev, err := f.DB.GetDeviceByCredential(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		f.signed[member] = true
		return peer.Device{Member: member, ID: dev.ID}
	}
	f.a, f.bDevice, f.admin = register(f.b.Member), register(f.r.To), register(admin.ID)
	f.policy = PeerPolicyStore{DB: f.DB, Now: f.Now, SignedIn: func(_ context.Context, _ *sql.Tx, id domain.MemberID) (bool, error) {
		return f.signed[id], nil
	}}
	return f
}

func (f *peerPolicyFixture) enroll(t *testing.T) {
	t.Helper()
	for _, d := range []peer.Device{f.a, f.bDevice} {
		if err := f.policy.Enroll(t.Context(), d, f.r.Workspace); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *peerPolicyFixture) decision(t *testing.T) (peer.Decision, error) {
	t.Helper()
	var result peer.Decision
	err := f.DB.inTx(t.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = f.policy.Decide(t.Context(), tx, f.b, f.r)
		return err
	})
	return result, err
}

func TestPeerPolicyStopsBeforeCheckingNonparticipantSignIn(t *testing.T) {
	f := newPeerPolicyFixture(t)
	if err := f.policy.Enroll(t.Context(), f.a, f.r.Workspace); err != nil {
		t.Fatal(err)
	}
	f.policy.SignedIn = func(_ context.Context, _ *sql.Tx, id domain.MemberID) (bool, error) {
		if id == f.r.To {
			t.Fatal("check participation before sign-in")
		}
		return true, nil
	}
	f.expectDecision(t, "", false)
}

func TestPeerPolicyResponderOptOutPreservesServerFacts(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.enroll(t)
	ctx, ws := t.Context(), f.r.Workspace
	if err := f.policy.SetMember(ctx, f.bDevice, ws, 1, "automatic", true); err != nil {
		t.Fatal(err)
	}
	server := f.answer(t)
	f.r.Key, f.r.Topic, f.r.Kind = "question", "plan", "why"
	model := f.answer(t)
	if _, err := f.DB.db.ExecContext(ctx, "UPDATE peer_request SET answered_by='responder' WHERE id=?", model); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetMember(ctx, f.bDevice, ws, 2, "automatic", false); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Result(ctx, f.b, model); err != nil || got.State != "unavailable" || got.Answer != nil {
		t.Fatalf("responder delivery %+v, %v", got, err)
	}
	if got, err := f.Result(ctx, f.b, server); err != nil || got.State != "answered" || got.Answer == nil {
		t.Fatalf("server delivery %+v, %v", got, err)
	}
}
