package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// testReview is a confirmed method only accessTiers lists, for the tests.
const testReview = "test.review"

// TestApprovedCardOfAnAccessMethodFailsWhileAccessIsOff: a card of a
// method behind assistant-access, approved and left for a restart, fails
// at the restart while the option is off, and its call never runs.
func TestApprovedCardOfAnAccessMethodFailsWhileAccessIsOff(t *testing.T) {
	t.Cleanup(tools.AccessMethodForTest(testReview, true, secretscreen.Shape{Fields: []string{"state"}}))
	w := newCardWorld(t)
	kill := w.leaveCard()
	row, err := w.db.AssistantCard(t.Context(), w.member, kill.ID)
	if err != nil {
		t.Fatal(err)
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		t.Fatal(err)
	}
	c.ID, c.Method = "card-review", testReview
	card, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	review := *row
	review.ID, review.Method, review.Card, review.State = c.ID, testReview, string(card), protocol.AssistantCardApproved
	if err = w.db.AddAssistantCard(t.Context(), &review); err != nil {
		t.Fatal(err)
	}
	w.restart()
	got := w.settled(review.ID)
	if got.State != protocol.AssistantCardFailed || !strings.Contains(got.Error, "method not found: "+testReview) {
		t.Fatalf("approved %s card after a restart with access off = %s %q, want failed: method not found", testReview, got.State, got.Error)
	}
	w.caller.mu.Lock()
	defer w.caller.mu.Unlock()
	for call := range w.caller.runs {
		if strings.HasPrefix(call, testReview+" ") {
			t.Fatalf("%s ran: %s", testReview, call)
		}
	}
}
