package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

	if err = db.UnmarkAssistantCardAskedAgain(ctx, ada, "card-1", first.CreatedAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if asked, _ = db.AskedAgainCards(ctx, ada, 0); len(asked) != 1 {
		t.Fatalf("unmark at another time cleared the mark: %v", asked)
	}
	if err = db.UnmarkAssistantCardAskedAgain(ctx, ada, "card-1", first.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if asked, _ = db.AskedAgainCards(ctx, ada, 0); len(asked) != 0 {
		t.Fatalf("unmark kept the mark: %v", asked)
	}
}
