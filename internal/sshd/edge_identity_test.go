package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"

	"golang.org/x/crypto/ssh"
)

// Under approved-devices every device that signs in as an invited account
// waits on the invitation, the real invitee's and one an edge forged for
// the same login alike. Nothing is created until a person approves one:
// that approval creates the member with the invited role, binds that
// device's account and uses the invitation up, and the other devices
// waiting on it are gone.
func TestInvitationWaitsUntilOneDeviceIsApproved(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	inv := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	forged := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "6666", Login: "octo", IdentityAt: time.Now()}
	laptop, attacker := newSigner(t), newSigner(t)
	code := e.refusedForApproval(t, octo, laptop, "laptop")
	forgedCode := e.refusedForApproval(t, forged, attacker, "attacker")

	members, err := e.store.ListMembers(ctx)
	if err != nil || len(members) != 1 {
		t.Fatalf("members while devices wait = %d, %v; want only the admin", len(members), err)
	}
	for _, a := range []edgeproto.Account{octo, forged} {
		if _, gerr := identities(t, e).GetMemberByIdentity(ctx, a.Provider, a.Subject); !errors.Is(gerr, store.ErrNotFound) {
			t.Fatalf("account %s bound while waiting: %v", a.Subject, gerr)
		}
	}
	if open, gerr := identities(t, e).GetInvitation(ctx, inv.ID); gerr != nil || open.ConsumedAt != nil {
		t.Fatalf("invitation while devices wait = %+v, %v; want it open", open, gerr)
	}

	approveAsAdmin(t, e, code)
	m, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject)
	if err != nil || m.Role != domain.RoleAdmin {
		t.Fatalf("member after approval = %+v, %v; want the invited admin", m, err)
	}
	if deviceStatus(t, e, laptop) != domain.DeviceApproved {
		t.Fatal("the approved device is not approved")
	}
	err = approveByCode(controlClient(t, e), forgedCode, nil)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeNotFound {
		t.Fatalf("approving the other waiting device after the invitation was used = %v, want not found", err)
	}
	if _, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(attacker.PublicKey())); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the other waiting device outlived the invitation: %v", err)
	}
	e.mustRefuseEdge(t, forged, attacker, "attacker", "is not a member of this server")
	if got := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, laptop, "laptop"))); got.ID != string(m.ID) {
		t.Fatalf("the approved device connects as %s, want %s", got.ID, m.ID)
	}
}

// Revoking an invitation removes the devices waiting on it, and only an
// admin approves a device waiting on an invitation that creates a member.
func TestRevokedInvitationDropsItsWaitingDevices(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	inv := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	code := e.refusedForApproval(t, octo, laptop, "laptop")
	bob, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	var pe *protocol.Error
	err := approveByCode(controlAs(t, e, bob), code, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeNotFound {
		t.Fatalf("a member who is not an admin approving an invitation device = %v, want not found", err)
	}
	if err := controlClient(t, e).Call(protocol.MethodMemberInvitationRevoke,
		protocol.MemberInvitationRevokeParams{InvitationID: string(inv.ID)}, nil); err != nil {
		t.Fatalf("revoke invitation: %v", err)
	}
	if _, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(laptop.PublicKey())); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a device waiting on a revoked invitation: %v, want removed", err)
	}
	e.mustRefuseEdge(t, octo, laptop, "laptop", "is not a member of this server")
}

// member.identity.list shows a member's accounts and the account each of
// the member's devices signed in as; member.identity.remove unbinds one
// account, revokes its devices and closes their connections, and keeps
// the member. Both are the member's or an admin's, and under
// approved-devices removal needs a credential a person approved.
func TestMemberIdentityListAndRemove(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	approveAsAdmin(t, e, e.refusedForApproval(t, octo, laptop, "laptop"))
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	self := controlClientOn(t, live)
	m, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject)
	if err != nil {
		t.Fatal(err)
	}

	var list protocol.MemberIdentityListResult
	if err := self.Call(protocol.MethodMemberIdentityList, protocol.MemberIdentityListParams{MemberID: string(m.ID)}, &list); err != nil {
		t.Fatalf("list own identities: %v", err)
	}
	if len(list.Identities) != 1 || list.Identities[0].Subject != octo.Subject || list.Identities[0].Login != "octo" ||
		len(list.Devices) != 1 || list.Devices[0].Account != "octo" || list.Devices[0].Provider != "github" ||
		list.PublicKeyFingerprint != "" || list.TailnetLogin != "" {
		t.Fatalf("identity list = %+v", list)
	}
	bob, bobMember := addKeyMember(t, e, "Bob", domain.RoleCollaborator, false)
	other := controlAs(t, e, bob)
	var own protocol.MemberIdentityListResult
	if err := other.Call(protocol.MethodMemberIdentityList, protocol.MemberIdentityListParams{MemberID: string(bobMember.ID)}, &own); err != nil ||
		own.PublicKeyFingerprint != ssh.FingerprintSHA256(bob.PublicKey()) {
		t.Fatalf("own identity list = %+v, %v; want the SSH key fingerprint", own, err)
	}
	var asAdmin protocol.MemberIdentityListResult
	if err := controlClient(t, e).Call(protocol.MethodMemberIdentityList, protocol.MemberIdentityListParams{MemberID: string(bobMember.ID)}, &asAdmin); err != nil ||
		asAdmin.PublicKeyFingerprint != own.PublicKeyFingerprint {
		t.Fatalf("admin's identity list of bob = %+v, %v; want the SSH key fingerprint", asAdmin, err)
	}
	var pe *protocol.Error
	for method, params := range map[string]any{
		protocol.MethodMemberIdentityList:   protocol.MemberIdentityListParams{MemberID: string(m.ID)},
		protocol.MethodMemberIdentityRemove: protocol.MemberIdentityRemoveParams{MemberID: string(m.ID), Provider: octo.Provider, Subject: octo.Subject},
	} {
		if err := other.Call(method, params, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
			t.Fatalf("%s by another member = %v, want denied", method, err)
		}
	}

	// A device awaiting approval, pending or registered, removes nothing.
	for _, status := range []domain.DeviceStatus{domain.DevicePending, domain.DeviceRegistered} {
		dev := &domain.Device{Member: m.ID, Provider: octo.Provider, Subject: octo.Subject,
			Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Label: string(status), Status: status}
		if err := identities(t, e).RegisterDevice(ctx, dev); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(protocol.MemberIdentityRemoveParams{MemberID: string(m.ID), Provider: octo.Provider, Subject: octo.Subject})
		_, perr := e.srv.dispatch(withDevice(m.ID, dev), m.ID, protocol.MethodMemberIdentityRemove, raw)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "needs an approved device") {
			t.Fatalf("remove from a %s device = %v, want denied", status, perr)
		}
	}

	removeParams := protocol.MemberIdentityRemoveParams{MemberID: string(m.ID), Provider: octo.Provider, Subject: octo.Subject}
	if err := controlClient(t, e).Call(protocol.MethodMemberIdentityRemove, removeParams, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("an admin removing another member's identity = %v, want denied", err)
	}
	setRole(t, e, domain.RoleSuperAdmin)
	var removed protocol.MemberIdentityRemoveResult
	if err := controlClient(t, e).Call(protocol.MethodMemberIdentityRemove, removeParams, &removed); err != nil {
		t.Fatalf("super admin removes the identity: %v", err)
	}
	if len(removed.Revoked) != 3 {
		t.Fatalf("revoked %+v, want the identity's three devices", removed.Revoked)
	}
	waitClosed(t, live)
	if _, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("identity after removal: %v", err)
	}
	if after, err := e.store.GetMember(ctx, m.ID); err != nil || after.Role != domain.RoleCollaborator {
		t.Fatalf("member after removal = %+v, %v; want kept", after, err)
	}
	if got := deviceStatus(t, e, laptop); got != domain.DeviceRevoked {
		t.Fatalf("laptop after removal is %s, want revoked", got)
	}
	e.mustRefuseEdge(t, octo, laptop, "laptop", "not a member of this server")
	if err := controlClient(t, e).Call(protocol.MethodMemberIdentityList,
		protocol.MemberIdentityListParams{MemberID: string(m.ID)}, &list); err != nil || len(list.Identities) != 0 || len(list.Devices) != 3 {
		t.Fatalf("list after removal = %+v, %v; want no identity and the revoked devices", list, err)
	}
}

// A claim code the machine's administrator issued for an existing admin
// binds the claiming account to that admin and approves the claiming
// device. It never creates a member or raises a role: a code naming a
// member who is not an admin, or an account of another member, is
// refused.
func TestClaimCodeForAnAdminRecoversThatAdmin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	laptop := newSigner(t)
	claim := func(admin domain.MemberID, account edgeproto.Account) (string, error) {
		codes := newFakeClaimCode()
		codes.admin = string(admin)
		c, banner, err := e.dialClaim(t, codes, claimGrantFor(account, laptop), laptop, claimUser(t, testClaimCode, account))
		if err == nil {
			t.Cleanup(func() { _ = c.Close() })
		}
		return banner, err
	}

	if banner, err := claim(bob.ID, octo); err == nil || !strings.Contains(banner, "is collaborator, not an admin") {
		t.Fatalf("recovery for a collaborator = %v, banner %q", err, banner)
	}
	if _, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused recovery bound the account: %v", err)
	}
	if banner, err := claim(e.member.ID, octo); err != nil {
		t.Fatalf("recovery for the admin: %v (banner %q)", err, banner)
	}
	m, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject)
	if err != nil || m.ID != e.member.ID || m.Role != domain.RoleAdmin {
		t.Fatalf("recovered account is %+v, %v; want the admin %s", m, err, e.member.ID)
	}
	if deviceStatus(t, e, laptop) != domain.DeviceApproved {
		t.Fatal("the claiming device is not approved")
	}
	if members, _ := e.store.ListMembers(ctx); len(members) != 2 {
		t.Fatalf("members after recovery = %d, want the same two", len(members))
	}
	if after, _ := e.store.GetMember(ctx, bob.ID); after.Role != domain.RoleCollaborator {
		t.Fatalf("bob's role changed to %s", after.Role)
	}

	// An account that is another member's is not moved to the admin.
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "mallory", Role: domain.RoleViewer})
	approveAsAdmin(t, e, e.refusedForApproval(t, mallory(), newSigner(t), "phone"))
	if banner, err := claim(e.member.ID, mallory()); err == nil || !strings.Contains(banner, "belongs to member") {
		t.Fatalf("recovery with another member's account = %v, banner %q", err, banner)
	}
}

// An admin claim code is spent once admission binds the account, before
// device approval.
func TestAdminClaimCodeIsSpentOnceItBoundTheAccount(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bobs := newSigner(t)
	if err := identities(t, e).BindIdentity(ctx, &domain.Identity{Member: bob.ID, Provider: "github", Subject: "3003", Login: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := identities(t, e).RegisterDevice(ctx, &domain.Device{Member: bob.ID, Provider: "github", Subject: "3003",
		Credential: edgeproto.DeviceKeyLine(bobs.PublicKey()), Label: "bob's laptop", Status: domain.DeviceApproved}); err != nil {
		t.Fatal(err)
	}
	codes := newFakeClaimCode()
	codes.admin = string(e.member.ID)
	if _, _, err := e.dialClaim(t, codes, claimGrantFor(octo, bobs), bobs, claimUser(t, testClaimCode, octo)); err == nil {
		t.Fatal("a claim with a device key registered to Bob succeeded")
	}
	if m, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject); err != nil || m.ID != e.member.ID {
		t.Fatalf("account after the refused device = %+v, %v; want bound to the admin", m, err)
	}
	laptop := newSigner(t)
	_, banner, err := e.dialClaim(t, codes, claimGrantFor(mallory(), laptop), laptop, claimUser(t, testClaimCode, mallory()))
	if err == nil || !strings.Contains(banner, string(edgeproto.RefusalClaimExhausted)) {
		t.Fatalf("second claim with the code = %v, banner %q; want refused", err, banner)
	}
	if _, err := identities(t, e).GetMemberByIdentity(ctx, "github", mallory().Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the second claim bound its account: %v", err)
	}
}

// A claim binds and admits nothing when admit fails, or when the server
// stops inside admit after the code is gone.
func TestClaimBindsNothingUnlessAdmitSucceeds(t *testing.T) {
	t.Parallel()
	refused := errors.New("edgeagent: remove claim.json: read-only file system")
	stop := errors.New("stopped")
	for name, tc := range map[string]struct {
		adminCode bool
		admit     func() error
	}{
		"admin code, admit fails":          {true, func() error { return refused }},
		"admin code, stop inside admit":    {true, func() error { panic(stop) }},
		"ordinary code, admit fails":       {false, func() error { return refused }},
		"ordinary code, stop inside admit": {false, func() error { panic(stop) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx := context.Background()
			var admin domain.MemberID
			if tc.adminCode {
				admin = e.member.ID
			}
			key := newSigner(t)
			func() {
				defer func() {
					if r := recover(); r != nil && r != stop {
						panic(r)
					}
				}()
				if _, err := e.srv.claimServer(ctx, claimGrantFor(octo, key), key.PublicKey(), admin, tc.admit); !errors.Is(err, refused) {
					t.Fatalf("claim = %v, want admit's error", err)
				}
			}()
			if _, err := identities(t, e).GetMemberByIdentity(ctx, octo.Provider, octo.Subject); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("account bound: %v", err)
			}
			if _, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key.PublicKey())); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("device registered: %v", err)
			}
			if members, _ := e.store.ListMembers(ctx); len(members) != 1 {
				t.Fatalf("members = %d, want the one admin", len(members))
			}
		})
	}
}

// TestGoogleIdentityFromAnEarlierVersion meets what a build from the
// v0.5.2-alpha.3 tag could store through an edge that signed people in with
// Google: an identity with its device, and an email invitation. The directory
// leaves them out while the listings show them, ownership cannot go to them,
// and the removal methods remove them.
func TestGoogleIdentityFromAnEarlierVersion(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withPolicy(edgeproto.PolicyAccount))
	asSuperAdmin(t, e)
	ctx := context.Background()
	ids := identities(t, e)
	admin := controlClient(t, e)
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	_, bob := addKeyMember(t, e, "Bob", domain.RoleAdmin, false)
	if err := ids.BindIdentity(ctx, &domain.Identity{Member: bob.ID, Provider: "google", Subject: "g-1", Email: "bob@example.com"}); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: bob.ID, Provider: "google", Subject: "g-1", Email: "bob@example.com",
		Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Label: "phone", Status: domain.DeviceApproved}
	if err := ids.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	inv := inviteAccount(t, e, domain.Invitation{Provider: "google", Email: "dana@example.com", Role: domain.RoleViewer})

	entries, err := e.srv.EdgeDirectory(ctx)
	if err != nil {
		t.Fatalf("directory with Google rows: %v", err)
	}
	for _, en := range entries {
		if en.Provider == "google" {
			t.Fatalf("directory carries %+v", en)
		}
	}
	var listed protocol.MemberIdentityListResult
	if err = admin.Call(protocol.MethodMemberIdentityList, protocol.MemberIdentityListParams{MemberID: string(bob.ID)}, &listed); err != nil ||
		len(listed.Identities) != 1 || listed.Identities[0].Provider != "google" || listed.Identities[0].Subject != "g-1" ||
		len(listed.Devices) != 1 || listed.Devices[0].Provider != "google" {
		t.Fatalf("identities of %s: %+v, %v", bob.ID, listed, err)
	}
	var invs protocol.MemberInvitationListResult
	if err = admin.Call(protocol.MethodMemberInvitationList, nil, &invs); err != nil ||
		len(invs.Invitations) != 1 || invs.Invitations[0].Provider != "google" {
		t.Fatalf("invitations: %+v, %v", invs, err)
	}

	var pe *protocol.Error
	err = admin.Call(protocol.MethodServerOwnerTransfer, protocol.ServerOwnerTransferParams{MemberID: string(bob.ID)}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState || !strings.Contains(pe.Message, "has no GitHub identity, only google:g-1") {
		t.Fatalf("transfer to a Google identity = %v, want refused with the reason", err)
	}

	var removed protocol.MemberIdentityRemoveResult
	if err = admin.Call(protocol.MethodMemberIdentityRemove,
		protocol.MemberIdentityRemoveParams{MemberID: string(bob.ID), Provider: "google", Subject: "g-1"}, &removed); err != nil ||
		len(removed.Revoked) != 1 || removed.Revoked[0].ID != string(dev.ID) {
		t.Fatalf("unlink the Google identity: %+v, %v", removed, err)
	}
	if err = admin.Call(protocol.MethodMemberInvitationRevoke, protocol.MemberInvitationRevokeParams{InvitationID: string(inv.ID)}, nil); err != nil {
		t.Fatalf("revoke the Google invitation: %v", err)
	}
	if all, _ := ids.ListIdentities(ctx); slices.ContainsFunc(all, func(i *domain.Identity) bool { return i.Member == bob.ID }) {
		t.Fatalf("identities of %s left: %+v", bob.ID, all)
	}
	if left, _ := ids.ListInvitations(ctx); len(left) != 0 {
		t.Fatalf("invitations left: %+v", left)
	}
}

// registerFailsOnce fails the first RegisterDevice, as a busy store or the
// connection's spent deadline does right after an invitation was accepted.
type registerFailsOnce struct {
	storetest.Unscoped
	failed *atomic.Bool
}

func (r registerFailsOnce) RegisterDevice(ctx context.Context, dev *domain.Device) error {
	if r.failed.CompareAndSwap(false, true) {
		return errors.New("database is locked (5) (SQLITE_BUSY)")
	}
	return r.Unscoped.RegisterDevice(ctx, dev)
}

// joinedState is where a join leaves its account and device.
type joinedState struct {
	role    domain.Role
	pending bool
	device  domain.DeviceStatus
	same    bool // the device belongs to the member the account maps to
}

func joinedStateOf(t *testing.T, e *testEnv, account edgeproto.Account, key ssh.Signer) joinedState {
	t.Helper()
	ctx := context.Background()
	m, err := identities(t, e).GetMemberByIdentity(ctx, account.Provider, account.Subject)
	if err != nil {
		t.Fatalf("member of %s: %v", account.Subject, err)
	}
	dev, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key.PublicKey()))
	if err != nil {
		t.Fatalf("device of %s: %v", account.Subject, err)
	}
	return joinedState{role: m.Role, pending: m.Pending, device: dev.Status, same: dev.Member == m.ID}
}

// A store error after the join accepted the invitation refuses the device
// with a banner that says admission failed and carries nothing of the
// error. Connecting again with the same link leaves the account and device
// where a join without the failure leaves them.
func TestStoreErrorAfterAJoinIsAnAdmissionRefusal(t *testing.T) {
	t.Parallel()
	failed := new(atomic.Bool)
	e := newTestEnv(t, func(c *Config) {
		c.EdgeAccess = edgeproto.PolicyAccount
		c.Store = registerFailsOnce{c.Store.(storetest.Unscoped), failed}
	})
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	signer := newSigner(t)
	user := e.edgeUser(t, octo)

	_, banner, err := e.dialEdge(t, grantFor(octo, signer, "laptop"), signer, user)
	if want := (&edgeproto.Refused{Kind: edgeproto.RefusedAdmitFailed, Refusal: edgeproto.RefusalAdmitFailed}).Banner(); err == nil || banner != want {
		t.Fatalf("join whose device registration failed = %v, banner %q; want banner %q", err, banner, want)
	}
	if !failed.Load() {
		t.Fatal("RegisterDevice was not reached")
	}
	if _, err = identities(t, e).GetMemberByIdentity(context.Background(), octo.Provider, octo.Subject); err != nil {
		t.Fatalf("member after the accepted join: %v", err)
	}

	c, banner, err := e.dialEdge(t, grantFor(octo, signer, "laptop"), signer, user)
	if err != nil {
		t.Fatalf("connecting again = %v (banner %q), want the joined member admitted", err, banner)
	}
	if got := serverInfoMember(t, controlClientOn(t, c)); got.Role != string(domain.RoleCollaborator) || got.Pending {
		t.Fatalf("member after connecting again = %+v, want an approved collaborator", got)
	}

	hubot := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1003", Login: "hubot", IdentityAt: time.Now()}
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "hubot", Role: domain.RoleCollaborator})
	hubotKey := newSigner(t)
	e.mustDialEdge(t, hubot, hubotKey, "laptop")
	retried, uninterrupted := joinedStateOf(t, e, octo, signer), joinedStateOf(t, e, hubot, hubotKey)
	if retried != uninterrupted || !retried.same {
		t.Fatalf("join retried after the failure ends at %+v, a join without it at %+v", retried, uninterrupted)
	}
}

// beforeInvitationDevice runs step before RegisterInvitationDevice, as a
// person acting between joinedInvitation's check and the guarded insert.
type beforeInvitationDevice struct {
	storetest.Unscoped
	step *func(context.Context)
}

func (b beforeInvitationDevice) RegisterInvitationDevice(ctx context.Context, dev *domain.Device, now time.Time) error {
	(*b.step)(ctx)
	return b.Unscoped.RegisterInvitationDevice(ctx, dev, now)
}

// Under approved-devices, an invitation revoked while a device joins
// through it refuses the link as not valid, and an account that became a
// member meanwhile has its device wait as that member's: neither is a
// failed admission.
func TestInvitationClosedDuringAJoinIsNoAdmissionFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		closed func(t *testing.T, e *testEnv, inv *domain.Invitation)
		check  func(t *testing.T, e *testEnv, r *edgeproto.Refused)
	}{
		{
			name: "revoked",
			closed: func(t *testing.T, e *testEnv, inv *domain.Invitation) {
				if err := identities(t, e).DeleteInvitation(context.Background(), inv.ID); err != nil {
					t.Errorf("revoke: %v", err)
				}
			},
			check: func(t *testing.T, e *testEnv, r *edgeproto.Refused) {
				if r.Kind != edgeproto.RefusedJoinWrong {
					t.Fatalf("refusal = %+v, want %s", r, edgeproto.RefusedJoinWrong)
				}
			},
		},
		{
			name: "accepted by another device",
			closed: func(t *testing.T, e *testEnv, inv *domain.Invitation) {
				if _, err := identities(t, e).AcceptInvitation(context.Background(), inv.ID, identityOf(octo),
					&domain.Member{DisplayName: "Octo", Color: "#3cb44b"}, time.Now()); err != nil {
					t.Errorf("accept: %v", err)
				}
			},
			check: func(t *testing.T, e *testEnv, r *edgeproto.Refused) {
				m, err := identities(t, e).GetMemberByIdentity(context.Background(), octo.Provider, octo.Subject)
				if err != nil || r.Kind != edgeproto.RefusedDevicePending || r.MemberID != string(m.ID) || r.Invitation != "" {
					t.Fatalf("refusal = %+v (member %+v, %v), want the device waiting as the new member's", r, m, err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			step := new(func(context.Context))
			*step = func(context.Context) {}
			e := newTestEnv(t, func(c *Config) {
				c.Store = beforeInvitationDevice{c.Store.(storetest.Unscoped), step}
			})
			inv := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
			user := e.edgeUser(t, octo)
			*step = func(context.Context) { tc.closed(t, e, inv) }
			signer := newSigner(t)
			_, banner, err := e.dialEdge(t, grantFor(octo, signer, "laptop"), signer, user)
			r, ok := edgeproto.ParseRefusedBanner(banner)
			if err == nil || !ok {
				t.Fatalf("join = %v, banner %q; want a refusal", err, banner)
			}
			tc.check(t, e, r)
		})
	}
}

// A device key that is a host's on this server is refused as another
// account's when a join tries to register it, under either policy: a
// retry cannot fix it, so it is no failed admission.
func TestJoinWithAKeyHeldElsewhereIsRefusedAsAnotherAccounts(t *testing.T) {
	t.Parallel()
	for _, policy := range []edgeproto.AccessPolicy{edgeproto.PolicyAccount, edgeproto.PolicyApprovedDevices} {
		t.Run(string(policy), func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, withPolicy(policy))
			hostKey, _ := e.joinHost(t)
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
			_, banner, err := e.dialEdge(t, grantFor(octo, hostKey, "laptop"), hostKey, e.edgeUser(t, octo))
			if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedKeyOfAnotherAccount {
				t.Fatalf("join with a host's key = %v, banner %q; want %s", err, banner, edgeproto.RefusedKeyOfAnotherAccount)
			}
		})
	}
}
