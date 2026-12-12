package sshd

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// expireLease records the edge's last word on signer's device as just
// over deviceLease ago.
func expireLease(t *testing.T, e *testEnv, signer ssh.Signer) *domain.Device {
	t.Helper()
	ids := identities(t, e)
	ctx := context.Background()
	dev, err := ids.GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(signer.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	if err = ids.TouchDevice(ctx, dev.ID, time.Now().Add(-deviceLease-time.Minute).UTC()); err != nil {
		t.Fatalf("TouchDevice: %v", err)
	}
	if dev, err = ids.GetDevice(ctx, dev.ID); err != nil {
		t.Fatalf("device: %v", err)
	}
	return dev
}

// A device the edge has not vouched for within the lease is refused on
// the direct path with the command that renews it, and a connection
// through the edge renews it.
func TestDeviceLeaseRefusesDirectUntilTheEdgeVouches(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	_ = e.mustDialEdge(t, octo, laptop, "laptop").Close()
	dev := expireLease(t, e, laptop)

	// The test client sends no client banner, so the server names the
	// command of a client from before cloudfield.
	var banner strings.Builder
	if _, err := e.dialWith(laptop, &banner); err == nil {
		t.Fatal("direct dial with a device whose lease ran out succeeded")
	}
	refused, ok := edgeproto.ParseRefusedBanner(banner.String())
	want := `the edge has not vouched for device "laptop" in the last 24 hours (last at ` + dev.SignedInAt.Format(time.RFC3339) +
		"), so this server admits it only through the edge until it connects through the edge again; to do that now, run: aether link " +
		edgeproto.ServerID(e.srv.HostKey().PublicKey())
	if !ok || refused.Kind != edgeproto.RefusedDeviceLease || refused.Error() != want {
		t.Fatalf("direct refusal = %+v from banner %q, want %s: %s", refused, banner.String(), edgeproto.RefusedDeviceLease, want)
	}

	e.mustDialEdge(t, octo, laptop, "laptop")
	direct, err := e.dialWith(laptop, nil)
	if err != nil {
		t.Fatalf("direct dial after a connection through the edge: %v", err)
	}
	serverInfoMember(t, controlClientOn(t, direct))
}

// An open direct connection closes once its device's lease runs out; a
// connection through the edge, which vouches for each one, stays.
func TestDeviceLeaseClosesDirectConnectionsOnly(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = 20 * time.Millisecond })
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	relayed := e.mustDialEdge(t, octo, laptop, "laptop")
	direct, err := e.dialWith(laptop, nil)
	if err != nil {
		t.Fatalf("direct dial within the lease: %v", err)
	}
	serverInfoMember(t, controlClientOn(t, direct))

	expireLease(t, e, laptop)
	waitClosed(t, direct)
	time.Sleep(10 * e.srv.cfg.revalidateInterval)
	serverInfoMember(t, controlClientOn(t, relayed))
}

// A claim through the edge vouches for the claiming device too.
func TestDeviceLeaseRenewedByAClaim(t *testing.T) {
	t.Parallel()
	e := newFreshTestEnv(t, nil)
	laptop := newSigner(t)
	claim := func() {
		t.Helper()
		if _, banner, err := e.dialClaim(t, newFakeClaimCode(), claimGrantFor(octo, laptop), laptop, claimUser(t, testClaimCode, octo)); err != nil {
			t.Fatalf("claim: %v (banner %q)", err, banner)
		}
	}
	claim()
	expireLease(t, e, laptop)
	if _, err := e.dialWith(laptop, nil); err == nil {
		t.Fatal("direct dial with a device whose lease ran out succeeded")
	}
	claim()
	if _, err := e.dialWith(laptop, nil); err != nil {
		t.Fatalf("direct dial after a claim through the edge: %v", err)
	}
}
