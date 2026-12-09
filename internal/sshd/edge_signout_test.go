package sshd

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func mustRefuseDirect(t *testing.T, e *testEnv, signer ssh.Signer) {
	t.Helper()
	var banner strings.Builder
	if c, err := e.dialWith(signer, &banner); err == nil {
		_ = c.Close()
		t.Fatal("direct dial with a signed-out device key succeeded")
	}
	if !strings.Contains(banner.String(), "was revoked") {
		t.Fatalf("direct refusal banner = %q", banner.String())
	}
}

func deviceOf(t *testing.T, e *testEnv, signer ssh.Signer) *domain.Device {
	t.Helper()
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(signer.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	return dev
}

// dialEdgeIssued relays a connection of octo's device signer with a grant
// the edge issued at issued, by its clock.
func dialEdgeIssued(t *testing.T, e *testEnv, signer ssh.Signer, issued time.Time) (*ssh.Client, string, error) {
	t.Helper()
	g := grantFor(octo, signer, "laptop")
	g.IssuedAt = issued
	return e.dialEdge(t, g, signer, e.edgeUser(t, octo))
}

// The edge signing a device out ends its direct and relayed connections
// and refuses it on the direct path from then on. An hour's
// revalidateInterval leaves the close to the sign-out itself.
func TestEdgeSignOutEndsDirectConnections(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = time.Hour })
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop, phone := newSigner(t), newSigner(t)
	relayed := e.mustDialEdge(t, octo, laptop, "laptop")
	e.mustDialEdge(t, octo, phone, "phone")
	direct, err := e.dialWith(laptop, nil)
	if err != nil {
		t.Fatalf("direct dial with a registered device key: %v", err)
	}
	serverInfoMember(t, controlClientOn(t, direct))
	bystander, err := e.dialWith(phone, nil)
	if err != nil {
		t.Fatalf("direct dial with another device key: %v", err)
	}
	t.Cleanup(func() { _ = bystander.Close() })

	if err = e.srv.EdgeDeviceSignedOut(context.Background(), edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), octo, time.Now()); err != nil {
		t.Fatalf("sign-out of a key no device has: %v", err)
	}
	stranger := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002"}
	if err = e.srv.EdgeDeviceSignedOut(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()), stranger, time.Now()); err != nil {
		t.Fatalf("sign-out naming another account: %v", err)
	}
	if got := deviceOf(t, e, laptop); got.SignedOut() || !got.SignedOutAt.IsZero() {
		t.Fatalf("device %+v after a sign-out naming another account, want untouched", got)
	}
	serverInfoMember(t, controlClientOn(t, direct))
	at := time.Now().UTC()
	if err = e.srv.EdgeDeviceSignedOut(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()), octo, at); err != nil {
		t.Fatalf("EdgeDeviceSignedOut: %v", err)
	}
	waitClosed(t, direct)
	waitClosed(t, relayed)
	mustRefuseDirect(t, e, laptop)
	if got := deviceOf(t, e, laptop); !got.SignedOut() || !got.SignedOutAt.Equal(at) {
		t.Fatalf("device %+v, want signed out at %v", got, at)
	}
	serverInfoMember(t, controlClientOn(t, bystander))
}

// Only a grant issued after the sign-out admits the device again, which
// then reaches the server directly too. Direct attempts never do. Both
// times are the edge's, so an edge clock a year off the server's decides
// the same.
func TestEdgeGrantAfterSignOutAdmitsTheDeviceAgain(t *testing.T) {
	t.Parallel()
	for name, offset := range map[string]time.Duration{"same clock": 0, "edge a year ahead": 365 * 24 * time.Hour,
		"edge a year behind": -365 * 24 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
			laptop := newSigner(t)
			at := time.Now().UTC().Add(offset)
			if _, banner, err := dialEdgeIssued(t, e, laptop, at.Add(-time.Minute)); err != nil {
				t.Fatalf("relayed dial before the sign-out: %v, banner %q", err, banner)
			}
			if err := e.srv.EdgeDeviceSignedOut(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()), octo, at); err != nil {
				t.Fatalf("EdgeDeviceSignedOut: %v", err)
			}
			for range 3 {
				mustRefuseDirect(t, e, laptop)
			}
			if got := deviceOf(t, e, laptop); !got.SignedOut() || !got.SignedOutAt.Equal(at) {
				t.Fatalf("after direct attempts device %+v, want signed out at %v", got, at)
			}

			for _, issued := range []time.Time{at.Add(-time.Second), at} {
				if _, banner, err := dialEdgeIssued(t, e, laptop, issued); err == nil || !strings.Contains(banner, "was revoked") {
					t.Fatalf("relayed dial with a grant issued %v, at the sign-out %v: %v, banner %q", issued, at, err, banner)
				}
			}
			if got := deviceOf(t, e, laptop); !got.SignedOut() {
				t.Fatalf("after refused grants device %+v, want signed out", got)
			}

			in := at.Add(time.Millisecond)
			if _, banner, err := dialEdgeIssued(t, e, laptop, in); err != nil {
				t.Fatalf("relayed dial with a grant issued after the sign-out: %v, banner %q", err, banner)
			}
			if got := deviceOf(t, e, laptop); got.SignedOut() || !got.SignedInAt.Equal(in) {
				t.Fatalf("device %+v after a later grant, want signed in at %v", got, in)
			}
			direct, err := e.dialWith(laptop, nil)
			if err != nil {
				t.Fatalf("direct dial after signing in again: %v", err)
			}
			t.Cleanup(func() { _ = direct.Close() })
			serverInfoMember(t, controlClientOn(t, direct))
		})
	}
}

// A sign-out the edge sends again after the device signed in, or that
// reaches the server only after a grant issued later admitted the device,
// closes nothing and leaves the direct path working.
func TestEdgeSignOutOlderThanTheLastGrantClosesNothing(t *testing.T) {
	t.Parallel()
	for name, signOutFirst := range map[string]bool{"sent again after signing in": true, "server was offline": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) { c.revalidateInterval = time.Hour })
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
			laptop := newSigner(t)
			key := edgeproto.DeviceKeyLine(laptop.PublicKey())
			out := time.Now().UTC()
			if _, banner, err := dialEdgeIssued(t, e, laptop, out.Add(-time.Minute)); err != nil {
				t.Fatalf("relayed dial before the sign-out: %v, banner %q", err, banner)
			}
			if signOutFirst {
				if err := e.srv.EdgeDeviceSignedOut(context.Background(), key, octo, out); err != nil {
					t.Fatalf("EdgeDeviceSignedOut: %v", err)
				}
			}
			relayed, banner, err := dialEdgeIssued(t, e, laptop, out.Add(5*time.Second))
			if err != nil {
				t.Fatalf("relayed dial with a grant issued after the sign-out: %v, banner %q", err, banner)
			}
			direct, err := e.dialWith(laptop, nil)
			if err != nil {
				t.Fatalf("direct dial after signing in: %v", err)
			}
			t.Cleanup(func() { _ = direct.Close() })

			if err = e.srv.EdgeDeviceSignedOut(context.Background(), key, octo, out); err != nil {
				t.Fatalf("EdgeDeviceSignedOut: %v", err)
			}
			serverInfoMember(t, controlClientOn(t, relayed))
			serverInfoMember(t, controlClientOn(t, direct))
			again, err := e.dialWith(laptop, nil)
			if err != nil {
				t.Fatalf("direct dial after the older sign-out: %v", err)
			}
			_ = again.Close()
			if got := deviceOf(t, e, laptop); got.SignedOut() {
				t.Fatalf("device %+v, want signed in", got)
			}
		})
	}
}

// A device an admin revoked stays refused after a sign-out and a later
// grant.
func TestEdgeRevokedDeviceStaysRevokedAfterSignIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	e.mustDialEdge(t, octo, laptop, "laptop")
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	if err = controlClient(t, e).Call(protocol.MethodMemberDeviceRevoke,
		protocol.MemberDeviceRevokeParams{DeviceID: string(dev.ID)}, nil); err != nil {
		t.Fatalf("admin revoke: %v", err)
	}
	at := time.Now().UTC()
	if err = e.srv.EdgeDeviceSignedOut(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()), octo, at); err != nil {
		t.Fatalf("EdgeDeviceSignedOut: %v", err)
	}
	g := grantFor(octo, laptop, "laptop")
	g.IssuedAt = at.Add(time.Second)
	if _, banner, err := e.dialEdge(t, g, laptop, e.edgeUser(t, octo)); err == nil || !strings.Contains(banner, "was revoked") {
		t.Fatalf("relayed dial of a revoked device with a later grant: %v, banner %q", err, banner)
	}
	mustRefuseDirect(t, e, laptop)
	if got, err := identities(t, e).GetDevice(context.Background(), dev.ID); err != nil || got.Status != domain.DeviceRevoked {
		t.Fatalf("device = %+v, %v; want revoked", got, err)
	}
}

// A device the edge signed out claims with the admin's recovery code only
// with a grant issued after the sign-out, and stays connected; an earlier
// grant is refused before the code is spent.
func TestEdgeSignedOutDeviceClaimsWithALaterGrant(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = 20 * time.Millisecond })
	ada := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "3003", Login: "ada", IdentityAt: time.Now()}
	key := newSigner(t)
	e.invite(t, controlClient(t, e), protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "ada"})
	first, banner, err := e.dialClaim(t, newFakeClaimCode(), claimGrantFor(ada, key), key, claimUser(t, testClaimCode, ada))
	if err != nil {
		t.Fatalf("claim through the admin's link: %v (banner %q)", err, banner)
	}
	_ = first.Close()
	out := time.Now().UTC()
	if err = e.srv.EdgeDeviceSignedOut(context.Background(), edgeproto.DeviceKeyLine(key.PublicKey()), ada, out); err != nil {
		t.Fatalf("EdgeDeviceSignedOut: %v", err)
	}

	code := newFakeClaimCode()
	code.admin = string(e.member.ID)
	g := claimGrantFor(ada, key)
	g.IssuedAt = out
	if _, banner, err = e.dialClaim(t, code, g, key, claimUser(t, testClaimCode, ada)); err == nil || !strings.Contains(banner, "was revoked") {
		t.Fatalf("claim with a grant issued at the sign-out: %v, banner %q", err, banner)
	}
	if code.used {
		t.Fatal("a refused claim spent the code")
	}

	g.IssuedAt = out.Add(time.Millisecond)
	c, banner, err := e.dialClaim(t, code, g, key, claimUser(t, testClaimCode, ada))
	if err != nil {
		t.Fatalf("claim with a grant issued after the sign-out: %v (banner %q)", err, banner)
	}
	client := controlClientOn(t, c)
	serverInfoMember(t, client)
	time.Sleep(200 * time.Millisecond)
	if m := serverInfoMember(t, client); m.ID != string(e.member.ID) {
		t.Fatalf("claim bound %s, want %s", m.ID, e.member.ID)
	}
}
