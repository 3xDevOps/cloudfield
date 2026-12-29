package store

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// The Assistant's memory counts as used once an entry or a conversation
// mark exists, and not before.
func TestAssistantMemoryUsedOnlyOnceSomethingIsSaved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	used := func(db *DB) bool {
		t.Helper()
		u, err := db.AssistantMemoryUsed(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	converse(t, db, a, "sess-a")
	if used(db) {
		t.Fatal("a database with no entry, rule or mark counts as used")
	}
	mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	if !used(db) {
		t.Fatal("a database with an entry counts as unused")
	}

	marked := openTestDB(t)
	b, _ := memoryMembers(t, marked)
	converse(t, marked, b, "sess-b")
	if err := marked.MarkMemoryRead(ctx, b); err != nil {
		t.Fatal(err)
	}
	if !used(marked) {
		t.Fatal("a database with a conversation mark counts as unused")
	}
}
