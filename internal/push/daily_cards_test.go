package push

import (
	"maps"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestPendingCardUnpushedBeforeARestartIsPushedAfterIt: a card raised
// while its member used a dashboard, and still waiting when the server
// restarted before pushing it, is pushed by the next server.
func TestPendingCardUnpushedBeforeARestartIsPushedAfterIt(t *testing.T) {
	t.Parallel()
	h, cards := newCardHarness(t)
	phone := h.subscribe(h.ada)
	h.svc.Active(h.ada.ID)
	cards.set(h.ada.ID, Card{ID: "c1", Summary: "Stop run-8x2", CreatedAt: h.clock.now()})
	h.cardsChanged(h.ada)
	phone.expectNone(t, testQuiet/4)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(burstWindow)
	h.start()
	phone.expect(t, notification{Title: cardTitle, Body: "Stop run-8x2", Card: "c1"})
	phone.expectNone(t, testQuiet)
}

// recorded waits until member's announced cards are ids, each with
// whether it has a notification of its own.
func (h *harness) recorded(member domain.MemberID, ids map[string]bool) {
	h.t.Helper()
	deadline := time.Now().Add(testWait)
	for {
		got, err := h.db.PushedCards(h.ctx)
		if err != nil {
			h.t.Fatal(err)
		}
		if maps.Equal(got[member], ids) {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("announced cards = %v, want %v", got[member], ids)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestACardJoinedIntoASummaryIsNotPushedAgainAfterARestart: a card whose
// notice went out inside a summary was told of, so a restarted server
// neither pushes it again nor withdraws a notification it never had.
func TestACardJoinedIntoASummaryIsNotPushedAgainAfterARestart(t *testing.T) {
	t.Parallel()
	h, cards := newCardHarness(t)
	phone := h.subscribe(h.ada)
	a, b := Card{ID: "c1", Summary: "Stop run-8x2", CreatedAt: h.clock.now()}, Card{ID: "c2", Summary: "Stop run-9y3", CreatedAt: h.clock.now()}
	cards.set(h.ada.ID, a)
	h.cardsChanged(h.ada)
	phone.expect(t, notification{Title: cardTitle, Body: "Stop run-8x2", Card: "c1"})
	cards.set(h.ada.ID, a, b)
	h.cardsChanged(h.ada)
	phone.expect(t, notification{Title: "2 things need you", Body: "Assistant asks for approval: Stop run-8x2\nAssistant asks for approval: Stop run-9y3", Quiet: true})
	h.recorded(h.ada.ID, map[string]bool{"c1": true, "c2": false})

	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(burstWindow)
	h.start()
	phone.expectNone(t, testQuiet)

	cards.set(h.ada.ID)
	h.cardsChanged(h.ada)
	phone.expect(t, notification{Title: cardDecidedTitle, Body: "Declined: card c1", Clear: true})
	phone.expectNone(t, testQuiet)
	h.recorded(h.ada.ID, nil)
}

// TestACardSentInADigestIsNotQueuedAgainAfterARestart: a card the digest
// told of is not queued for the next digest by a restarted server.
func TestACardSentInADigestIsNotQueuedAgainAfterARestart(t *testing.T) {
	t.Parallel()
	h, cards := newCardHarness(t)
	phone := h.subscribe(h.ada)
	now := h.clock.now().UTC()
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, store.NotifyPrefs{
		Push: true, Level: protocol.NotifyBatched, DigestAt: "09:00",
		QuietStart: now.Add(-time.Hour).Format("15:04"), QuietEnd: now.Add(time.Hour).Format("15:04"), QuietTZ: "UTC",
	}); err != nil {
		t.Fatal(err)
	}
	cards.set(h.ada.ID, Card{ID: "c1", Summary: "Stop run-8x2", CreatedAt: now})
	h.cardsChanged(h.ada)
	h.eventuallyQueued(h.ada, 1)
	h.recorded(h.ada.ID, map[string]bool{"c1": false})
	h.clock.advance(time.Hour + time.Minute)
	if err := h.svc.sendDigest(h.ctx, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	phone.expect(t, notification{Title: "Cloudfield · 1 to approve", Body: "Overnight: Assistant asks for approval: Stop run-8x2  [Approve]", Notice: true})
	h.eventuallyQueued(h.ada, 0)

	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	h.start()
	phone.expectNone(t, testQuiet)
	if n := len(h.digestItems(h.ada)); n != 0 {
		t.Fatalf("digest holds %d items after the restart, want none", n)
	}
}
