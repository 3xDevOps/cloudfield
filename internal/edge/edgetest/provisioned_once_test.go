package edgetest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	edgestore "github.com/cloudfield-ai/cloudfield/internal/edge/store"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
)

// ownedBy checks the member count and that the owner is a super admin.
func (s *serverNode) ownedBy(t *testing.T, u ghUser, members int) {
	t.Helper()
	all, err := s.db.ListMembers(context.Background())
	if err != nil || len(all) != members {
		t.Fatalf("members = %+v, %v; want %d", all, err, members)
	}
	if m := s.memberOf(t, u); m.Role != domain.RoleSuperAdmin {
		t.Fatalf("%s is %s, want a super admin", u.Login, m.Role)
	}
	if owner, err := s.state().Owner(); err != nil || owner == nil || owner.Subject != u.account().Subject {
		t.Fatalf("server owner = %+v, %v; want %s", owner, err, u.Login)
	}
}

// notOwned checks that s has no owner and members members, and waits
// until the edge records no owner for it either.
func (s *serverNode) notOwned(t *testing.T, members int) {
	t.Helper()
	if owner, err := s.state().Owner(); err != nil || owner != nil {
		t.Fatalf("server owner = %+v, %v; want none", owner, err)
	}
	if all, err := s.db.ListMembers(context.Background()); err != nil || len(all) != members {
		t.Fatalf("members = %+v, %v; want %d", all, err, members)
	}
	s.h.waitEdgeOwner(t, s, nil)
}

// The edge's half of a first owner is a record a signed order made. The
// record an ordinary claim by the same account left for the server id is
// not one, and an order does not replace it.
func TestProvisionedOwnerNeedsAnOrdersRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	al := h.login(alice)[0]
	iss := provisiontest.New(t)
	ctx := context.Background()
	owner := edgeproto.AccountPrincipal(alice.account())

	s := h.provisionedServer()
	if err := h.edgeStore().RecordClaim(ctx, s.id, "", edgeproto.PolicyAccount, owner, edgestore.Enrollment{}, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if err := h.edgeStore().ProvisionServer(ctx, s.id, owner, time.Now()); !errors.Is(err, edgestore.ErrHasOwner) {
		t.Fatalf("order for a server the same account claimed: %v, want ErrHasOwner", err)
	}
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, alice.account(), time.Now()))
	s.start()
	s.ownerless(t, "named no owner for server "+s.id)
	if _, err := h.dial(al, h.link(s)); err == nil {
		t.Fatal("alice connected to a server no order was recorded for")
	}

	if err := h.edgeStore().DeleteServer(ctx, s.id); err != nil {
		t.Fatal(err)
	}
	h.record(s, alice)
	s.restart()
	s.ownedBy(t, alice, 1)
	h.mustDial(al, s)
}

// An owner statement is good once. After the owner it made gave the
// server to another super admin, who removed it at the edge, the same
// order recorded again inside its ten minutes makes nobody the owner, and
// neither does a new order and statement for an account that already is
// a super admin.
func TestProvisionedOwnerStatementIsGoodOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	iss := provisiontest.New(t)

	s := h.provisionedServer()
	h.record(s, alice)
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, alice.account(), time.Now()))
	s.start()
	s.ownedBy(t, alice, 1)

	h.join(h.control(al, s), bo, s, "super_admin")
	if err := s.local(t, s.memberOf(t, alice).ID, protocol.MethodServerOwnerTransfer,
		protocol.ServerOwnerTransferParams{MemberID: string(s.memberOf(t, bob).ID)}, nil); err != nil {
		t.Fatal(err)
	}
	h.waitEdgeOwner(t, s, &bob)
	s.ownedBy(t, bob, 2)
	b, err := h.signIn(bob)
	if err != nil {
		t.Fatal(err)
	}
	resp, page, err := b.post("/servers/remove", url.Values{"server": {s.id}})
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove on the Servers page: %v %v\n%s", err, resp, page)
	}
	eventually(t, "the server forgetting its owner", func() error {
		if owner, oerr := s.state().Owner(); oerr != nil || owner != nil {
			return errors.Join(oerr, errors.New("the server still has an owner"))
		}
		return nil
	})

	h.record(s, alice)
	s.restart()
	s.notOwned(t, 2)

	if err = h.edgeStore().DeleteServer(context.Background(), s.id); err != nil {
		t.Fatal(err)
	}
	h.record(s, bob)
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, bob.account(), time.Now()))
	s.restart()
	s.notOwned(t, 2)
	if m := s.memberOf(t, alice); m.Role != domain.RoleSuperAdmin {
		t.Fatalf("alice is %s, want still a super admin", m.Role)
	}
}

// A record a signed order made takes no claim, also once it has no owner
// and its server runs without provisioning-file: the claim makes nobody a
// member there and no later connection gives the record an owner.
func TestClaimOfAnOrdersRecordIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	bo := h.login(alice, bob)[1]
	ctx := context.Background()

	s := h.provisionedServer()
	s.provisioning = ""
	h.record(s, alice)
	if err := h.edgeStore().DropOwner(ctx, s.id); err != nil {
		t.Fatal(err)
	}
	s.start()
	_, err := h.claim(bo, s.claimCode(t, time.Now()))
	wantRefusal(t, "claim of an order's record that has no owner", err, edgeproto.RefusalClaimed)
	s.notOwned(t, 0)
	s.restart()
	s.notOwned(t, 0)
}

// An account blocked after the order and before the server first
// connects is not named to the server: nobody becomes a member or an
// owner and no statement is used. Once the block is lifted, the same
// statement, still inside its life, makes the account the owner.
func TestProvisionedOwnerAccountEligibility(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.login(alice)
	iss := provisiontest.New(t)
	ctx := context.Background()
	a := alice.account()

	s := h.provisionedServer()
	h.record(s, alice)
	provisiontest.Write(t, s.provisioning, iss.File(t, s.id, a, time.Now()))
	if err := h.edgeStore().BlockAccount(ctx, a.Provider, a.Subject, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.start()
	s.ownerless(t, "named no owner for server "+s.id)
	if use, begun, err := s.state().FirstOwnerUse(); err != nil || begun {
		t.Fatalf("a statement was used for a blocked account: %+v, %v", use, err)
	}

	if err := h.edgeStore().UnblockAccount(ctx, a.Provider, a.Subject); err != nil {
		t.Fatal(err)
	}
	s.restart()
	s.ownedBy(t, alice, 1)
}
