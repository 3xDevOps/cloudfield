package edgetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

// signsSince is when the edge records that serverID signs its control
// messages, zero for never.
func signsSince(t *testing.T, es *edgestore.Store, serverID string) time.Time {
	t.Helper()
	rows, err := es.ListServers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == serverID {
			return r.SignsSince
		}
	}
	return time.Time{}
}

// TestServerRecordedAsSigningIsRefusedUnsigned has a server sign its
// control messages, and the edge record it once the server's Signing
// comes with its claim. The server then sends them plain, as a release
// below the one that signs does after a rollback: the proxy takes
// sign_frames out of the ready it passes, which such a release ignores.
// The edge refuses it at its next enrollment, applies nothing, and the
// server's status shows the reason with the ways back. Once the edge's
// operator clears the record, the server connects again.
func TestServerRecordedAsSigningIsRefusedUnsigned(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	s.waitStatus("connected", live)

	es := h.edgeStore()
	var since time.Time
	eventually(t, "the edge records the server signing", func() error {
		if since = signsSince(t, es, s.id); since.IsZero() {
			return errors.New("no record")
		}
		return nil
	})
	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if r, ok := e.msg.(edgeproto.Ready); ok && e.fromEdge {
			r.SignFrames = false
			return r, true
		}
		return e.msg, true
	})
	h.stopEdge()
	h.startEdge()
	st := s.waitStatus("refused for unsigned messages", func(st edgeagent.Status) error {
		if st.Connected || !strings.Contains(st.Error, "accept-unsigned") {
			return errors.New("not refused for unsigned messages")
		}
		return nil
	})
	for _, want := range []string{"unsigned; signed since " + since.UTC().Format(time.DateOnly),
		"update the server again", "edge operator: accept-unsigned", "remove and claim again"} {
		if !strings.Contains(st.Error, want) {
			t.Errorf("status error %q does not hold %q", st.Error, want)
		}
	}
	t.Logf("edge status: disconnected: %s", st.Error)
	if owner := h.edgeOwner(s.id); owner == nil || owner.Login != alice.Login {
		t.Fatalf("owner after the refusal: %+v", owner)
	}

	if err := es.AcceptUnsigned(context.Background(), s.id); err != nil {
		t.Fatal(err)
	}
	s.waitStatus("connected after accept-unsigned", live)
	h.mustDial(al, s)
}

// TestClaimNeedsSignedMessages has the proxy take sign_frames out of the
// ready, so this build's server sends its control messages plain, as a
// release below the one that signs does. The edge refuses a claim of it
// before the code reaches the server, with the refusal that names what is
// missing, and records no owner; a server claimed before keeps its owner
// and its members. With the ready passed as sent, the same code claims it.
func TestClaimNeedsSignedMessages(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s, owned := h.newServer(edgeproto.PolicyAccount), h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, owned)
	// The claim recorded owned as signing; cleared, it is a claimed server
	// whose messages are plain, as one of a release below that is.
	es := h.edgeStore()
	eventually(t, "the edge records the claimed server signing", func() error {
		if signsSince(t, es, owned.id).IsZero() {
			return errors.New("no record")
		}
		return nil
	})
	if err := es.AcceptUnsigned(context.Background(), owned.id); err != nil {
		t.Fatal(err)
	}
	from := h.proxy.mark()
	h.proxy.setTamper(t, func(e logEntry) (edgeproto.Message, bool) {
		if r, ok := e.msg.(edgeproto.Ready); ok && e.fromEdge {
			r.SignFrames = false
			return r, true
		}
		return e.msg, true
	})
	h.proxy.closeLinks()
	h.reenrolled(t, s, from)
	h.reenrolled(t, owned, from)

	code := s.claimCode(t, time.Now())
	_, err := h.claim(al, code)
	wantClaimRefused(t, "claim of a server whose messages are not signed", err, edgeproto.RefusalClaimUnsigned)
	t.Logf("claim refused: %v", err)
	if left := s.claimAttemptsLeft(t); left != edgeproto.ClaimCodeAttempts {
		t.Fatalf("%d claim attempts left, want %d: the code reached the server", left, edgeproto.ClaimCodeAttempts)
	}
	servers, err := al.edge.Servers(context.Background())
	if err != nil || len(servers) != 1 || servers[0].ID != owned.id {
		t.Fatalf("alice's servers = %+v %v, want only the one claimed before", servers, err)
	}
	if owner := h.edgeOwner(owned.id); owner == nil || owner.Login != alice.Login {
		t.Fatalf("owner of the server claimed before: %+v", owner)
	}
	h.mustDial(al, owned)

	h.proxy.setTamper(t, nil)
	from = h.proxy.mark()
	h.proxy.closeLinks()
	h.reenrolled(t, s, from)
	if _, err = h.claim(al, code); err != nil {
		t.Fatalf("claim with the ready passed as sent: %v", err)
	}
	eventually(t, "the edge records the claim", func() error {
		if owner := h.edgeOwner(s.id); owner == nil || owner.Login != alice.Login {
			return fmt.Errorf("owner %+v", owner)
		}
		return nil
	})
}
