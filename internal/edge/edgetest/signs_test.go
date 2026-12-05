package edgetest

import (
	"context"
	"errors"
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
