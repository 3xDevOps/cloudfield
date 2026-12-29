package sshd

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// An open session whose diff a refusal stopped is its owner's row, read
// from the store alone, so no watch need run, since the time the store
// keeps, with the refusal's way out and the VM's own words; its record says
// the same. Another member has no row, and a session whose diff is current
// again none either.
func TestAttentionListsARefusedCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	if it, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Fatalf("a working session is listed: %+v", it)
	}
	refusedAt := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	ceiling := "the 2048-byte pack's check passed its 2h0m0s maximum: split it in the session with git repack -a -d --max-pack-size=64m, or close it and Discard its checkout"
	if err := e.db.SetCheckoutRefused(ctx, e.run.ID, e.run.ID, refusedAt, ceiling, "git fsck: missing blob"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetCheckoutRefused(ctx, e.run.ID, e.run.ID, refusedAt.Add(time.Hour), ceiling, "git fsck: missing blob"); err != nil {
		t.Fatal(err)
	}
	want := refusedAt.Format(time.RFC3339Nano)
	it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]
	if it.Kind != protocol.AttentionKindCheckoutRefused || it.Reason != "Diff not current: "+ceiling+" Reported by the session: git fsck: missing blob" || it.Since != want {
		t.Fatalf("refused checkout item = %+v, want its owner's checkout-refused row since %s", it, want)
	}
	if got := e.srv.runSnapshot(ctx, e.member.ID, e.run).CheckoutRefused; got == nil || got.Error != ceiling || got.Reported != "git fsck: missing blob" || got.Since != want {
		t.Fatalf("session record's checkout_refused = %+v, want the refusal since %s", got, want)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if it, ok := attentionItems(t, e, bob.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Errorf("another member is asked about the owner's refused checkout: %+v", it)
	}
	if err := e.db.EndCheckoutRefusal(ctx, e.run.ID); err != nil {
		t.Fatal(err)
	}
	if it, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; ok {
		t.Fatalf("a session whose diff is current again is listed: %+v", it)
	}
	if got := e.srv.runSnapshot(ctx, e.member.ID, e.run).CheckoutRefused; got != nil {
		t.Fatalf("session record's checkout_refused once current = %+v", got)
	}
}

func TestOnlyAnUnseenFailureComesBeforeARefusedCheckout(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	refusedAt := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	if err := e.db.SetCheckoutRefused(ctx, e.run.ID, e.run.ID, refusedAt, "file .git/objects/ab/cd is cut short", ""); err != nil {
		t.Fatal(err)
	}
	refused := func(state string) {
		t.Helper()
		if it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; it.Kind != protocol.AttentionKindCheckoutRefused ||
			it.Since != refusedAt.Format(time.RFC3339Nano) {
			t.Fatalf("a refused checkout beside %s is listed as %+v, want the refused checkout since %s", state, it, refusedAt)
		}
	}
	if _, err := e.db.FinishRunReported(ctx, e.run.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatal(err)
	}
	if it := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[e.run.ID]; it.Kind != protocol.AttentionKindFailed {
		t.Fatalf("a refused checkout beside an unseen failure is listed as %+v, want the failure", it)
	}
	if _, err := e.db.ClearRunOutcomeUnseen(ctx, e.run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	refused("a seen failure")
	if _, err := e.db.FinishRunReported(ctx, e.run.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	refused("a success awaiting review")
	if _, _, err := e.db.SetRunReview(ctx, e.run.ID, domain.ReviewAccepted, domain.ReviewReady); err != nil {
		t.Fatal(err)
	}
	refused("a reviewed success")
}
