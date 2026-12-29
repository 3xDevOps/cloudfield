package assistant

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// In a conversation that read a private note, the next write is stored
// touched_private, so a wake turn never reads it.
func TestWriteAfterPrivateReadIsMarkedOnTheStore(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	f.a.mustWrite("private/review-talk.md", "private", "the review talk with member-b")
	f.a.say(2)
	clean := f.a.mustWrite("lessons/before.md", "lesson", "written before any private read")
	f.a.say(3)
	if _, perr := f.a.read("private/review-talk.md"); perr != nil {
		t.Fatal(perr)
	}
	f.a.say(4)
	after := f.a.mustWrite("lessons/review.md", "lesson", "the review talk with member-b")
	for id, want := range map[string]bool{clean.ID: false, after.ID: true} {
		e, err := f.db.GetMemoryEntry(ctx, f.a.m.id, id, memstore.AudiencePage)
		if err != nil {
			t.Fatal(err)
		}
		if e.TouchedPrivate != want {
			t.Errorf("entry %s touched_private = %t, want %t", e.Path(), e.TouchedPrivate, want)
		}
	}
	if _, err := f.db.GetMemoryEntry(ctx, f.a.m.id, after.ID, memstore.AudienceWake); err == nil {
		t.Fatal("a wake reads an entry written after a private read")
	}
}
