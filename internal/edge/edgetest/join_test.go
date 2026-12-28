package edgetest

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// linkByID links s as c by its server id alone, as `cloudfield link
// <server id>` and the dashboard's Trust and open do.
func (h *harness) linkByID(c *client, s *serverNode) (cli.LinkResult, error) {
	res, err := as(c, func() (cli.LinkResult, error) {
		return cli.Link(context.Background(), cli.LinkOptions{EdgeURL: h.relayURL, ServerID: s.id}, cli.Config{})
	})
	if err == nil {
		h.t.Cleanup(func() { _ = res.Conn.Close() })
	}
	return res, err
}

// invitedOn reports whether c's server list marks serverID invited.
func invitedOn(t *testing.T, c *client, serverID string) bool {
	t.Helper()
	list, err := c.edge.Servers(context.Background())
	servers := list.Servers
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range servers {
		if s.ID == serverID {
			return s.Invited
		}
	}
	t.Fatalf("%s's servers %+v lack %s", c.user.Login, servers, serverID)
	return false
}

// The admin invites a GitHub login, the edge lists the server to the
// invitee as invited, the invitee links it by its id with no link, and is
// a member with the invited role on that device and every other one its
// account signs in on. An invitation that binds an account to an existing
// member still takes its link, and the edge does not mark it invited.
func TestJoinBySigningIn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.newServer()
	cs := h.login(alice, bob, bob, carol)
	al, bo, bo2, ca := cs[0], cs[1], cs[2], cs[3]
	h.claimServer(al, a)
	ctl := h.control(al, a)

	inviteLogin(t, ctl, bo, a.id, "collaborator")
	if !invitedOn(t, bo, a.id) {
		t.Fatal("bob's server list does not mark the server invited")
	}
	res, err := h.linkByID(bo, a)
	if err != nil || res.Info.Member.Role != "collaborator" || res.Config.ServerID != a.id {
		t.Fatalf("bob links by server id: %+v, %v", res.Info.Member, err)
	}
	member := a.memberOf(t, bob)
	eventually(t, "the edge lists bob as a member", func() error {
		if invitedOn(t, bo, a.id) {
			return errors.New("still invited")
		}
		return nil
	})
	if invs := call[protocol.MemberInvitationListResult](t, ctl, protocol.MethodMemberInvitationList, struct{}{}); len(invs.Invitations) != 0 {
		t.Fatalf("invitations after bob joined = %+v", invs.Invitations)
	}
	again, err := h.linkByID(bo2, a)
	if err != nil || again.Info.Member.ID != string(member.ID) {
		t.Fatalf("bob's second device: %+v, %v; want member %s", again.Info.Member, err, member.ID)
	}
	if devs := a.devicesOf(t, member.ID); len(devs) != 2 {
		t.Fatalf("bob's devices = %d, want 2", len(devs))
	}

	// Bob links carol's account to his own member: signing in as carol
	// alone binds nothing, and the refusal names the link.
	linkRes := call[protocol.MemberInvitationResult](t, h.control(bo, a), protocol.MethodMemberIdentityLink,
		protocol.MemberIdentityLinkParams{Login: ca.user.Login})
	waitRole(t, ca, a.id, "collaborator")
	if invitedOn(t, ca, a.id) {
		t.Fatal("carol's server list marks an account link invited, which signing in does not join")
	}
	_, err = h.linkByID(ca, a)
	var refused *edgeproto.Refused
	if !errors.As(err, &refused) || refused.Kind != edgeproto.RefusedInvitationNeedsLink {
		t.Fatalf("carol by server id for an account link: %v, want %s", err, edgeproto.RefusedInvitationNeedsLink)
	}
	if m, gerr := a.db.GetMemberByIdentity(context.Background(), edgeproto.ProviderGitHub, carol.account().Subject); !errors.Is(gerr, store.ErrNotFound) {
		t.Fatalf("carol without the link is member %+v, %v; want none", m, gerr)
	}
	if res, err = h.joinBy(ca, linkRes.Link); err != nil || res.Info.Member.ID != string(member.ID) {
		t.Fatalf("carol with the link: %+v, %v; want bob's member %s", res.Info.Member, err, member.ID)
	}
}
