package sshd

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A claiming device key a host holds is refused by the check before the
// claim is reported, as admission's device registration refuses it.
func TestClaimCheckRefusesAHostsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newFreshTestEnv(t, nil)
	laptop := newSigner(t)
	if err := e.db.SetHostJoinCode(ctx, "hash-h", time.Now().Add(time.Hour), 5); err != nil {
		t.Fatal(err)
	}
	if err := e.db.JoinHost(ctx, "hash-h", &domain.Host{Name: "h", PublicKey: string(ssh.MarshalAuthorizedKey(laptop.PublicKey()))}, time.Now()); err != nil {
		t.Fatal(err)
	}
	grant := claimGrantFor(octo, laptop)
	checked := e.srv.checkClaim(ctx, grant, laptop.PublicKey(), "")
	if !errors.Is(checked, store.ErrKeyHeld) {
		t.Fatalf("check of a claim with a host's key: %v, want %v", checked, store.ErrKeyHeld)
	}
	if _, err := e.srv.claimServer(ctx, grant, laptop.PublicKey(), ""); !errors.Is(err, store.ErrKeyHeld) {
		t.Fatalf("admission of a claim with a host's key: %v, want %v", err, store.ErrKeyHeld)
	}
}

// A device that tried to join with an admin's identity link waits on
// that link, as no member's device. The claim through that link consumes
// it, which deletes the waiting device, then registers the key: the check
// passes it, as admission does.
func TestClaimCheckPassesADeviceWaitingOnTheLinkItUses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newTestEnv(t, nil)
	ada := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "3003", Login: "ada", IdentityAt: time.Now()}
	laptop := newSigner(t)
	link := e.invite(t, controlClient(t, e), protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "ada"})
	ids := identities(t, e)
	if err := ids.RegisterInvitationDevice(ctx, &domain.Device{Invitation: domain.InvitationID(link.Invitation.ID), Provider: ada.Provider,
		Subject: ada.Subject, Login: ada.Login, Credential: edgeproto.DeviceKeyLine(laptop.PublicKey()), Label: "laptop",
		Status: domain.DevicePending}, time.Now()); err != nil {
		t.Fatal(err)
	}
	grant := claimGrantFor(ada, laptop)
	if err := e.srv.checkClaim(ctx, grant, laptop.PublicKey(), ""); err != nil {
		t.Fatalf("check of a claim whose device waits on the link it uses: %v", err)
	}
	if _, err := e.srv.claimServer(ctx, grant, laptop.PublicKey(), ""); err != nil {
		t.Fatalf("admission of that claim: %v", err)
	}
}

// A refusal that an admission after the edge recorded the claim returns
// shows inside the agent's whole text: what happened to the claim and
// the code stays in front of the claimant.
func TestClaimRefusalKeepsTheTextAroundAWrappedRefusal(t *testing.T) {
	t.Parallel()
	revoked := refusal(errors.New("sshd: claim: device revoked"),
		&edgeproto.Refused{Kind: edgeproto.RefusedClaimDeviceRevoked, Device: "laptop"})
	const next = "Claim with a new code."
	err := claimRefusal(fmt.Errorf("the edge recorded the claim, and the server did not admit the claimant: %w. %s", revoked, next))
	var banner *ssh.BannerError
	if !errors.As(err, &banner) {
		t.Fatalf("claim refusal %v is no banner", err)
	}
	r, ok := edgeproto.ParseRefusedBanner(banner.Message)
	want := "the claim failed on the server: the edge recorded the claim, and the server did not admit the claimant: " +
		"device \"laptop\" was revoked on this server; claim from another device. " + next
	if !ok || r.Error() != want {
		t.Fatalf("wrapped refusal shows %q, want %q", banner.Message, want)
	}
	if got := claimRefusal(revoked); got != error(revoked) {
		t.Fatalf("a refusal on its own became %v", got)
	}
}
