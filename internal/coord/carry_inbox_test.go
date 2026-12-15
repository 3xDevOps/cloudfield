package coord

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestCarriedMailReadsAsTheLineOutsideItsTree: mail a carried session
// sends reads as the line in the inbox of a session outside its tree, even
// one of its owner's; an uncarried session's mail reads as sent.
func TestCarriedMailReadsAsTheLineOutsideItsTree(t *testing.T) {
	h := newHarness(t, 3)
	ctx := t.Context()
	carried, outside, plain := h.run(0), h.run(1), h.run(2)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[0].MemberID, []domain.RunID{carried}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	h.start()
	for from, body := range map[domain.RunID]string{carried: "quokka findings", plain: "plain findings"} {
		if _, err := h.svc.Send(ctx, from, sendParams(outside, body)); err != nil {
			t.Fatalf("send from %s: %v", from, err)
		}
	}
	got, err := h.svc.Inbox(ctx, outside, protocol.CoordInboxParams{})
	if err != nil {
		t.Fatalf("inbox: %v", err)
	}
	want := map[string]string{string(carried): carry.HiddenLineNoName, string(plain): "plain findings"}
	if len(got.Messages) != 2 {
		t.Fatalf("inbox = %+v, want both messages", got.Messages)
	}
	for _, m := range got.Messages {
		if m.Body != want[m.FromRunID] {
			t.Errorf("mail from %s reads %q, want %q", m.FromRunID, m.Body, want[m.FromRunID])
		}
	}
}
