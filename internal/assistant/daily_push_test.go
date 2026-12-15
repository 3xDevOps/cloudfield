package assistant

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestRestartDoesNotPushExpiredDailyCards: a card the store still lists as
// waiting past its expiry, as a server that was down when it expired finds
// it, is not a card a push announces, and its member has none waiting.
func TestRestartDoesNotPushExpiredDailyCards(t *testing.T) {
	w, _ := dailyWorld(t)
	now := time.Now().UTC()
	raw, err := json.Marshal(protocol.AssistantConfirmation{ID: "card-old", Method: testDaily, Summary: "Run the test action",
		Daily: &protocol.DailyCard{Title: "Run the test action", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: "run-1", Label: "Fix login"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: "card-old", MemberID: w.member, Method: testDaily, Params: dailyParams,
		Card: string(raw), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	cards, err := w.svc.PendingCards(t.Context(), w.member)
	if err != nil || len(cards) != 0 {
		t.Fatalf("cards to push = %+v, %v; want none", cards, err)
	}
	members, err := w.svc.CardMembers(t.Context())
	if err != nil || len(members) != 0 {
		t.Fatalf("members with a waiting card = %v, %v; want none", members, err)
	}
}

// TestACardThatExpiredWhileTheServerWasDownIsWithdrawnAsExpired: with
// assistant-actions off, a card whose expiry passed while the server was
// down reads as expired to the push that ends its notice, before the
// starting server records the expiry.
func TestACardThatExpiredWhileTheServerWasDownIsWithdrawnAsExpired(t *testing.T) {
	w := newCardWorld(t)
	w.m().confirms.ttl = 500 * time.Millisecond
	c := w.leaveCard()
	w.stop()
	w.stop = func() {}
	time.Sleep(time.Until(c.ExpiresAt) + 100*time.Millisecond)
	if row, err := w.db.AssistantCard(t.Context(), w.member, c.ID); err != nil || row.State != protocol.AssistantCardPending {
		t.Fatalf("card while the server is down = %+v, %v; want it stored waiting", row, err)
	}
	svc := New(Config{Dir: filepath.Join(w.dir, "assistant"), Store: w.db, Host: &fakeHost{},
		Caller: func(domain.MemberID) tools.Caller { return w.caller }})
	t.Cleanup(func() { _ = svc.Close() })
	state, summary, err := svc.CardState(t.Context(), w.member, c.ID)
	if err != nil || state != protocol.AssistantCardExpired || summary != c.Summary {
		t.Fatalf("card state before the start records the expiry = %q %q, %v; want expired %q", state, summary, err, c.Summary)
	}
}
