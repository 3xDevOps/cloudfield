package store

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestAssistantCardAskedAgainOnceWithItsPrompt(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	bob := mustCreateMember(t, db).ID
	now := time.Now()
	if err := db.AddAssistantCard(ctx, &AssistantCard{ID: "card-1", MemberID: ada, Method: "x", Params: "{}", Card: "{}", Origin: "{}",
		State: "expired", CreatedAt: now, ExpiresAt: now}); err != nil {
		t.Fatal(err)
	}
	ask := func(member domain.MemberID, id, key string, max int) (AssistantQueueEntry, error) {
		t.Helper()
		e := &AssistantQueueEntry{ID: key, MemberID: member, Key: key, Text: "Ask again: x", View: "{}", Origin: "{}", AskAgain: id}
		got, _, err := db.EnqueueAssistantPrompt(ctx, e, max)
		return got, err
	}
	queued := func() int {
		t.Helper()
		var n int
		if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_queue`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if _, err := ask(ada, "card-1", "full", 0); !errors.Is(err, ErrAssistantQueueFull) {
		t.Fatalf("full queue: %v", err)
	}
	if _, err := ask(bob, "card-1", "bob", 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member's card: %v", err)
	}
	if asked, err := db.AskedAgainCards(ctx, ada, 0); err != nil || len(asked) != 0 || queued() != 0 {
		t.Fatalf("refused asks marked %v (%v) or queued %d", asked, err, queued())
	}

	first, err := ask(ada, "card-1", "k1", 5)
	if err != nil {
		t.Fatal(err)
	}
	asked, err := db.AskedAgainCards(ctx, ada, 0)
	if err != nil || len(asked) != 1 || asked["card-1"].UnixMilli() != first.CreatedAt.UnixMilli() {
		t.Fatalf("asked %v (%v), want card-1 at %v", asked, err, first.CreatedAt)
	}

	var again *AskedAgainError
	if _, err = ask(ada, "card-1", "k2", 5); !errors.As(err, &again) || again.At.UnixMilli() != first.CreatedAt.UnixMilli() {
		t.Fatalf("second ask: %v, want AskedAgainError at %v", err, first.CreatedAt)
	}
	if queued() != 1 {
		t.Fatalf("second ask queued: %d entries", queued())
	}
}

// TestAskedAgainMarkGoesWithAPromptThatNeverReachedTheAgent: the mark is
// released with the move that removes the asking prompt before the agent
// had it, or fails it unsent, and kept while the agent may have had it.
func TestAskedAgainMarkGoesWithAPromptThatNeverReachedTheAgent(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	now := time.Now()
	queued, running := []string{"queued"}, []string{"running"}
	for name, moves := range map[string]struct {
		moves []AssistantQueueMove
		from  [][]string
		kept  bool
	}{
		"removed while queued":           {[]AssistantQueueMove{{State: "removed"}}, [][]string{queued}, false},
		"failed before the agent had it": {[]AssistantQueueMove{{State: "running"}, {State: "failed", Error: "no"}}, [][]string{queued, running}, false},
		"failed after the agent had it":  {[]AssistantQueueMove{{State: "running"}, {State: "failed", Error: "no", Sent: true}}, [][]string{queued, running}, true},
		"interrupted by a restart, then removed": {[]AssistantQueueMove{{State: "running"}, {State: "interrupted"}, {State: "removed"}},
			[][]string{queued, running, {"interrupted"}}, true},
		"done": {[]AssistantQueueMove{{State: "running"}, {State: "done", Sent: true}}, [][]string{queued, running}, true},
	} {
		card := "card-" + name
		if err := db.AddAssistantCard(ctx, &AssistantCard{ID: card, MemberID: ada, Method: "x", Params: "{}", Card: "{}", Origin: "{}",
			State: "expired", CreatedAt: now, ExpiresAt: now}); err != nil {
			t.Fatal(err)
		}
		e, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "entry-" + name, MemberID: ada, Key: "key-" + name, Text: "Ask again: x",
			View: "{}", Origin: "{}", AskAgain: card}, 50)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := db.AssistantQueueEntry(ctx, ada, e.ID)
		if err != nil || got.AskAgain != card {
			t.Fatalf("%s: stored entry %+v (%v); want it asking again for %q", name, got, err, card)
		}
		for i, move := range moves.moves {
			ok, moveErr := db.MoveAssistantQueueEntry(ctx, ada, e.ID, moves.from[i], move)
			if moveErr != nil || !ok {
				t.Fatalf("%s: move %d: %v, %v", name, i, ok, moveErr)
			}
		}
		asked, err := db.AskedAgainCards(ctx, ada, 0)
		if _, marked := asked[card]; err != nil || marked != moves.kept {
			t.Fatalf("%s: card marked %v (%v); want %v", name, marked, err, moves.kept)
		}
		if !moves.kept {
			if _, _, err = db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "again-" + name, MemberID: ada, Key: "again-" + name, Text: "Ask again: x",
				View: "{}", Origin: "{}", AskAgain: card}, 50); err != nil {
				t.Fatalf("%s: asking again after the release: %v", name, err)
			}
		}
	}
}

// TestAskAgainOfAnEarlierConversationMarksNothing: a card, its asking
// prompt and the member's conversation share a generation; a tap that
// arrives after a new conversation began marks nothing and queues nothing.
func TestAskAgainOfAnEarlierConversationMarksNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	now := time.Now()
	if err := db.AddAssistantCard(ctx, &AssistantCard{ID: "card-g0", MemberID: ada, Method: "x", Params: "{}", Card: "{}", Origin: "{}",
		State: "expired", CreatedAt: now, ExpiresAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ResetAssistantSession(ctx, ada); err != nil {
		t.Fatal(err)
	}
	for _, generation := range []int64{0, 1} {
		_, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: "entry-" + strconv.FormatInt(generation, 10), MemberID: ada, Generation: generation,
			Key: "key-" + strconv.FormatInt(generation, 10), Text: "Ask again: x", View: "{}", Origin: "{}", AskAgain: "card-g0"}, 50)
		if !errors.Is(err, ErrAskAgainEarlier) {
			t.Fatalf("ask again queued in generation %d = %v; want ErrAskAgainEarlier", generation, err)
		}
	}
	var queued int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_queue`).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued %d (%v); want none", queued, err)
	}
	if asked, err := db.AskedAgainCards(ctx, ada, 0); err != nil || len(asked) != 0 {
		t.Fatalf("marks %v (%v); want none", asked, err)
	}
}
