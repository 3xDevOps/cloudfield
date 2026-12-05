package edgetest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// TestServerRecordedAsSigningIsRefusedUnsigned has the edge hold the
// record that a server signs its control messages, as after its update,
// while the server runs a release that sends them plain, as after its
// rollback. The edge refuses it at its next enrollment, applies nothing,
// and the server's status shows the reason with the ways back. Once the
// edge's operator clears the record, the server connects again.
func TestServerRecordedAsSigningIsRefusedUnsigned(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]
	h.claimServer(al, s)
	s.waitStatus("connected", live)

	ctx := context.Background()
	es := h.edgeStore()
	since := time.Now()
	if _, err := es.RecordSigning(ctx, s.id, since); err != nil {
		t.Fatal(err)
	}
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

	if err := es.AcceptUnsigned(ctx, s.id); err != nil {
		t.Fatal(err)
	}
	s.waitStatus("connected after accept-unsigned", live)
	h.mustDial(al, s)
}
