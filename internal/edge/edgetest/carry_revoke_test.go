package edgetest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestRevocationsEndRelayedSessions holds one connection per member
// through a regional relay and ends each by another cause: the member is
// removed, the device signs out at the edge, the account is deleted, the
// owner changes and the new owner removes the server. Every connection
// closes within seconds, and the edge ends up holding none.
//
// The proxy keeps alice, the first owner, out of every directory the
// server pushes, so her connection is admitted as the owner's alone, and
// a transfer of ownership is what ends it.
func TestRevocationsEndRelayedSessions(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if d, ok := e.msg.(edgeproto.Directory); ok {
			d.Entries = slices.DeleteFunc(slices.Clone(d.Entries), func(e edgeproto.DirectoryEntry) bool { return e.Subject == fmt.Sprint(alice.ID) })
			return d, true
		}
		return e.msg, true
	})
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	cs := h.login(alice, bob, carol, dave, erin)
	al, bo, ca, da, er := cs[0], cs[1], cs[2], cs[3], cs[4]
	h.claimServer(al, s)
	ctl := h.control(al, s)
	for _, c := range []*client{bo, da, er} {
		h.join(ctl, c, s, "collaborator")
	}
	h.join(ctl, ca, s, "admin")
	live := map[*client]*ssh.Client{}
	for _, c := range cs {
		live[c] = h.dialThrough(c, s, g)
	}

	start := time.Now()
	call[struct{}](t, ctl, protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(s.memberOf(t, bob).ID)})
	closedWithin(t, "member.remove", live[bo], start, 3*time.Second)

	start = time.Now()
	if _, err := da.edge.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	closedWithin(t, "aether logout", live[da], start, 3*time.Second)

	start = time.Now()
	h.deleteAccount(er)
	closedWithin(t, "account deletion", live[er], start, 3*time.Second)

	for _, c := range []*client{al, ca} {
		alive(t, c.user.Login+"'s connection before the owner changes", live[c])
	}
	start = time.Now()
	if err := s.local(t, s.memberOf(t, alice).ID, protocol.MethodServerOwnerTransfer,
		protocol.ServerOwnerTransferParams{MemberID: string(s.memberOf(t, carol).ID)}, nil); err != nil {
		t.Fatal(err)
	}
	closedWithin(t, "the owner changing", live[al], start, 3*time.Second)
	h.waitEdgeOwner(t, s, &carol)
	alive(t, "the new owner's connection", live[ca])

	b, err := h.signIn(carol)
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	resp, page, err := b.post("/servers/remove", url.Values{"server": {s.id}})
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove on the Servers page: %v %v\n%s", err, resp, page)
	}
	closedWithin(t, "the owner removing the server", live[ca], start, 3*time.Second)
	h.carriedBy(g.origin, 0)
}

// carriedTo is the Carried the edge sent on the nth control channel that
// enrolled as s after from.
func (h *harness) carriedTo(s *serverNode, from, nth int) edgeproto.Carried {
	h.t.Helper()
	var got edgeproto.Carried
	eventually(h.t, fmt.Sprintf("carried on control channel %d of %s", nth, s.id), func() (err error) {
		got, err = h.carriedOn(s, from, nth)
		return err
	})
	return got
}

// carriedOn is the Carried the edge has sent on the nth control channel
// that enrolled as s after from, or an error while it has sent none.
// Channels count by their Hello, which the proxy records before the edge
// reads it: a channel that leaves at Ready, as edge move's probe does, can
// be gone before its Carried crosses the proxy.
func (h *harness) carriedOn(s *serverNode, from, nth int) (edgeproto.Carried, error) {
	h.proxy.mu.Lock()
	defer h.proxy.mu.Unlock()
	var links []*controlLink
	for _, e := range h.proxy.log[from:] {
		if e.serverID != s.id {
			continue
		}
		switch m := e.msg.(type) {
		case edgeproto.Hello:
			links = append(links, e.link)
		case edgeproto.Carried:
			if e.fromEdge && len(links) >= nth && e.link == links[nth-1] {
				return m, nil
			}
		}
	}
	return edgeproto.Carried{}, fmt.Errorf("%d channels and no Carried on that one so far", len(links))
}

// TestRelayedSessionsAcrossControlChannels follows two connections
// through a regional relay while their server's control channel comes
// and goes. Both survive the channel being replaced and an enrollment by
// `aether-server edge move`'s probe, because the edge lists them in
// Carried each time. A device signed out while the server is away keeps
// its connection until the server is back, when a Carried without it
// closes it. An edge restart ends the last one once the server enrolls at
// the new edge, which holds nothing.
func TestRelayedSessionsAcrossControlChannels(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	cs := h.login(alice, bob)
	al, bo := cs[0], cs[1]
	h.claimServer(al, s)
	h.join(h.control(al, s), bo, s, "collaborator")
	sa, sb := h.dialThrough(al, s, g), h.dialThrough(bo, s, g)

	from := h.proxy.mark()
	h.proxy.closeLinks()
	if c := h.carriedTo(s, from, 1); len(c.Conns) < 2 {
		t.Fatalf("after its control channel dropped the server was told %+v", c)
	}
	backOnline(t, h, s)
	alive(t, "alice after the control channel was replaced", sa)
	alive(t, "bob after the control channel was replaced", sb)

	// The probe enrolls from another process, which holds no connection,
	// reads Ready and leaves before any message of its own. The edge
	// records the server as signing, so the probe's channel never counts
	// and the server's own stays.
	from = h.proxy.mark()
	if _, err := moveHeld(t, s, h.relayURL, "http://127.0.0.3:9"); err == nil {
		t.Fatal("the move to an address the edge does not serve went through")
	}
	if c, err := h.carriedOn(s, from, 1); err == nil {
		t.Fatalf("the probe's channel was told %+v", c)
	}
	backOnline(t, h, s)
	alive(t, "alice after the probe", sa)
	alive(t, "bob after the probe", sb)

	h.proxy.cutServers()
	eventually(t, "server off the edge", func() error {
		if h.relay().Online(s.id) {
			return errors.New("still online")
		}
		return nil
	})
	if _, err := bo.edge.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	alive(t, "bob's connection while the server cannot hear of the revocation", sb)
	start := time.Now()
	h.proxy.restoreServers()
	closedWithin(t, "the server back at the edge after the revocation", sb, start, waitTimeout)
	alive(t, "alice after bob's revocation", sa)

	h.stopEdge()
	alive(t, "alice while the edge is stopped", sa)
	start = time.Now()
	h.startEdge()
	closedWithin(t, "the server enrolling at the restarted edge", sa, start, waitTimeout)
}

// TestRelayedSessionEndsWhenItsServerStaysAway cuts a server off the
// edge under a connection through a regional relay, which the relay still
// carries: the server closes it after CarriedGrace without a Carried, and
// the edge forgets it.
func TestRelayedSessionEndsWhenItsServerStaysAway(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	sc := h.dialThrough(al, s, g)

	start := time.Now()
	h.proxy.cutServers()
	closedWithin(t, "the server away past the grace", sc, start, edgeproto.CarriedGrace+15*time.Second)
	if took := time.Since(start); took < edgeproto.CarriedGrace-time.Second {
		t.Fatalf("the connection closed %s after the server lost the edge, before the grace of %s", took, edgeproto.CarriedGrace)
	}
	h.carriedBy(g.origin, 0)
}

// TestRelayedSessionOutlivesAFlappingControlChannel drops a server's
// control channel nine times in a row under a connection through a
// regional relay, each drop as soon as the edge listed the connection on
// the channel before. However far the server's reconnect backoff has
// grown, it dials again within the grace, so the connection stays open.
func TestRelayedSessionOutlivesAFlappingControlChannel(t *testing.T) {
	t.Parallel()
	h, g := carrying(t)
	s := h.serverAt(g.origin, edgeproto.PolicyAccount, 1)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	sc := h.dialThrough(al, s, g)
	closed := make(chan struct{})
	go func() {
		_ = sc.Wait()
		close(closed)
	}()

	for drop := 1; drop <= 9; drop++ {
		from, start := h.proxy.mark(), time.Now()
		h.proxy.closeLinks()
		for listed := false; !listed; {
			select {
			case <-closed:
				t.Fatalf("drop %d: the connection closed %s after it, with the server still away", drop, time.Since(start).Round(time.Millisecond))
			case <-time.After(25 * time.Millisecond):
				_, err := h.carriedOn(s, from, 1)
				listed = err == nil
			}
		}
		alive(t, fmt.Sprintf("the connection after drop %d", drop), sc)
		t.Logf("drop %d: the server was back in %s", drop, time.Since(start).Round(time.Millisecond))
	}
}
