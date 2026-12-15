package push

import (
	"testing"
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
