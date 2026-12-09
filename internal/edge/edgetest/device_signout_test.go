package edgetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// A sign-out of a device key naming an account other than the one the
// server recorded that key for leaves the device as it was, and the
// server still answers that it applied the sign-out, so the edge stops
// sending it.
func TestSignOutNamingAnotherAccountIsAnsweredAndChangesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.newServer()
	cs := h.login(alice, erin)
	al, er := cs[0], cs[1]
	h.claimServer(al, a)
	ctl := h.control(al, a)
	h.join(ctl, er, a, "collaborator")
	direct, err := h.dial(er, directLink(a))
	if err != nil {
		t.Fatalf("direct connection: %v", err)
	}
	defer direct.Close() //nolint:errcheck // test

	before := a.snapshot(t)
	notice := edgeproto.DeviceRevoked{DeviceID: "erin-laptop", DeviceKey: edgeproto.DeviceKeyLine(er.signer(t).PublicKey()),
		RevokedAt: time.Now().Add(time.Hour).UTC(), Account: alice.account()}
	from := h.proxy.mark()
	h.proxy.inject(t, a.id, notice, true)
	h.proxy.await(t, "the server's answer", from, func(e logEntry) bool {
		applied, ok := e.msg.(edgeproto.DeviceSignOutApplied)
		return ok && !e.fromEdge && e.serverID == a.id && applied.DeviceKey == notice.DeviceKey && applied.RevokedAt.Equal(notice.RevokedAt)
	})

	dev, err := a.db.GetDeviceByCredential(context.Background(), notice.DeviceKey)
	if err != nil {
		t.Fatal(err)
	}
	if dev.SignedOut() || !dev.SignedOutAt.IsZero() {
		t.Fatalf("erin's device after a sign-out naming alice: signed out at %s", dev.SignedOutAt)
	}
	if after := a.snapshot(t); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a sign-out naming another account changed the server: %+v -> %+v", before, after)
	}
	if _, _, err = direct.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("the direct connection after a sign-out naming another account: %v", err)
	}
	sc, err := h.dial(er, directLink(a))
	if err != nil {
		t.Fatalf("a new direct connection after a sign-out naming another account: %v", err)
	}
	_ = sc.Close()
}
