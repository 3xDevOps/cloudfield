package sshd

import (
	"context"
	"errors"
	"io"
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
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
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
		"), so this server admits it only through the edge until it connects through the edge again; to do that now, run: cloudfield link " +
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

// On a server with no edge the lease refusal names no link, which could
// not renew it, but what still reaches the server.
func TestDeviceLeaseRefusalWithoutAnEdge(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	_ = e.mustDialEdge(t, octo, laptop, "laptop").Close()
	dev := expireLease(t, e, laptop)

	var banner strings.Builder
	if _, err := e.dialWith(laptop, &banner); err == nil {
		t.Fatal("direct dial with a device whose lease ran out succeeded")
	}
	refused, ok := edgeproto.ParseRefusedBanner(banner.String())
	want := `this server has no edge, so nothing can renew the lease of device "laptop", which the edge last vouched for at ` +
		dev.SignedInAt.Format(time.RFC3339) + ", and the server refuses it on direct and tailnet connections; a member with a tailnet login " +
		"still signs in by it, and the server's admin can turn the edge back on with: sudo cloudfield-server config set edge-url <url> && " +
		"sudo systemctl restart cloudfield-server (after edge leave, also claim the server again with: sudo cloudfield-server edge claim-code --admin <member id>)"
	if !ok || refused.Kind != edgeproto.RefusedDeviceLease || refused.Error() != want {
		t.Fatalf("direct refusal = %+v from banner %q, want %s: %s", refused, banner.String(), edgeproto.RefusedDeviceLease, want)
	}
}

var errNoPrivateKey = errors.New("no private key")

// publicKeyOnly offers a device's public key without being able to sign.
type publicKeyOnly struct{ ssh.Signer }

func (publicKeyOnly) Sign(io.Reader, []byte) (*ssh.Signature, error) { return nil, errNoPrivateKey }

// A client with only a device's public key cannot tell from the server's
// answer whether the device's lease ran out, nor when the edge last
// vouched for it: before the signature the server answers the key the same
// either way.
func TestDeviceLeaseHiddenBeforeTheSignature(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	_ = e.mustDialEdge(t, octo, laptop, "laptop").Close()
	query := func() string {
		t.Helper()
		var banner strings.Builder
		if _, err := e.dialWith(publicKeyOnly{laptop}, &banner); !errors.Is(err, errNoPrivateKey) {
			t.Fatalf("dial with only the public key = %v (banner %q), want the server to accept the key and the client to fail signing", err, banner.String())
		}
		return banner.String()
	}
	within := query()
	dev := expireLease(t, e, laptop)
	expired := query()
	if expired != within {
		t.Fatalf("banner past the lease = %q, want the one within it: %q", expired, within)
	}
	if strings.Contains(expired, string(edgeproto.RefusedDeviceLease)) || strings.Contains(expired, dev.SignedInAt.Format(time.RFC3339)) {
		t.Fatalf("banner before the signature tells about the lease: %q", expired)
	}
}

// Before the signature the server answers a revoked device's key as it
// answers an admitted one; once the client signs, it refuses the revoked
// device by its label and fingerprint.
func TestRevokedDeviceAnsweredAfterTheSignature(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	_ = e.mustDialEdge(t, octo, laptop, "laptop").Close()
	query := func() string {
		t.Helper()
		var banner strings.Builder
		if _, err := e.dialWith(publicKeyOnly{laptop}, &banner); !errors.Is(err, errNoPrivateKey) {
			t.Fatalf("dial with only the public key = %v (banner %q), want the server to accept the key and the client to fail signing", err, banner.String())
		}
		return banner.String()
	}
	admitted := query()
	ids := identities(t, e)
	dev, err := ids.GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	if err = ids.RevokeDevice(context.Background(), dev.ID, ""); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	revoked := query()
	if revoked != admitted {
		t.Fatalf("banner for the revoked device's key = %q, want the admitted one's: %q", revoked, admitted)
	}
	if strings.Contains(revoked, string(edgeproto.RefusedDeviceRevoked)) || strings.Contains(revoked, "laptop") ||
		strings.Contains(revoked, ssh.FingerprintSHA256(laptop.PublicKey())) {
		t.Fatalf("banner before the signature names the device: %q", revoked)
	}

	var banner strings.Builder
	if _, err = e.dialWith(laptop, &banner); err == nil {
		t.Fatal("signed dial with a revoked device succeeded")
	}
	refused, ok := edgeproto.ParseRefusedBanner(banner.String())
	if !ok || refused.Kind != edgeproto.RefusedDeviceRevoked || refused.Device != "laptop" ||
		refused.Fingerprint != ssh.FingerprintSHA256(laptop.PublicKey()) {
		t.Fatalf("signed refusal = %+v from banner %q, want %s for laptop", refused, banner.String(), edgeproto.RefusedDeviceRevoked)
	}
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
