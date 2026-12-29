package edgetest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// controlOver opens the control channel on a raw SSH connection.
func controlOver(t *testing.T, sc *ssh.Client) *protocol.Client {
	t.Helper()
	ch, reqs, err := sc.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Subsystem string }{protocol.SubsystemControl}))
	if err != nil || !ok {
		t.Fatalf("control subsystem: %v %v", ok, err)
	}
	return protocol.NewClient(ch)
}

// deniedCall asserts that method is refused on ctl with a message
// containing want.
func deniedCall(t *testing.T, ctl *protocol.Client, method string, params any, want string) {
	t.Helper()
	err := ctl.Call(method, params, nil)
	var pe *protocol.Error
	if !errors.As(err, &pe) || !strings.Contains(pe.Message, want) {
		t.Fatalf("%s: %v, want a refusal saying %q", method, err, want)
	}
}

// An invited person signs in and works on every device: no approval,
// and each device is recorded as registered. The servers list says which
// policy the server announced.
func TestAccountAccess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.newServer()
	cs := h.login(alice, bob, bob)
	al, bo, bo2 := cs[0], cs[1], cs[2]
	h.claimServer(al, a)
	ctl := h.control(al, a)
	res, err := h.joinBy(bo, inviteLogin(t, ctl, bo, a.id, "collaborator"))
	if err != nil || res.Info.Member.Role != "collaborator" {
		t.Fatalf("bob joined as %+v, %v", res.Info.Member, err)
	}
	h.mustDial(bo2, a)
	for _, c := range []*client{bo, bo2} {
		if got := a.deviceStatus(t, c); got != domain.DeviceRegistered {
			t.Fatalf("%s's device is %q, want registered", c.user.Login, got)
		}
	}
	if got := a.deviceStatus(t, al); got != domain.DeviceApproved {
		t.Fatalf("the claiming device is %q, want approved", got)
	}
	list, err := bo.edge.Servers(context.Background())
	servers := list.Servers
	if err != nil || len(servers) != 1 || servers[0].AccessPolicy != edgeproto.PolicyAccount || servers[0].Kind != edgeproto.ServerSelfHosted {
		t.Fatalf("bob's servers = %+v %v", servers, err)
	}
}

// A server that announces approved-devices, as an older one does, is
// listed with that policy, and the edge relays every device the server
// admits: the policy is the server's to enforce, never the edge's.
func TestAnOlderServersPolicyIsOnlyReported(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.announceOlder(t)
	a := h.newServer()
	cs := h.login(alice, alice, bob)
	al, al2, bo := cs[0], cs[1], cs[2]
	h.claimServer(al, a)
	h.join(h.control(al, a), bo, a, "collaborator")
	h.mustDial(al2, a)
	list, err := bo.edge.Servers(context.Background())
	servers := list.Servers
	if err != nil || len(servers) != 1 || servers[0].AccessPolicy != edgeproto.PolicyApprovedDevices {
		t.Fatalf("bob's servers = %+v %v", servers, err)
	}
}
