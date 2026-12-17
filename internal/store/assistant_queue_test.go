package store

import (
	"context"
	"slices"
	"testing"
)

func TestDeleteAssistantQueueKeepsThePromptsWaitingForANewerGeneration(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db).ID
	add := func(id string, generation int64, state string) {
		t.Helper()
		if _, _, err := db.EnqueueAssistantPrompt(ctx, &AssistantQueueEntry{ID: id, MemberID: ada, Generation: generation, Key: id,
			Text: "hi", Origin: `{"door":"dashboard"}`}, 5); err != nil {
			t.Fatal(err)
		}
		if state != "queued" {
			if _, err := db.MoveAssistantQueueEntry(ctx, ada, id, []string{"queued"}, AssistantQueueMove{State: state}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("old-queued", 1, "queued")
	add("old-done", 1, "done")
	add("waiting", 2, "queued")
	add("unsent", 2, "failed")
	add("later", 3, "queued")
	if err := db.DeleteAssistantQueue(ctx, ada, 2); err != nil {
		t.Fatal(err)
	}
	rows, err := db.AssistantQueue(ctx, ada)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, r := range rows {
		kept = append(kept, r.ID)
	}
	if !slices.Equal(kept, []string{"waiting", "later"}) {
		t.Fatalf("entries kept = %q, want only those queued in generation 2 or later", kept)
	}
}
