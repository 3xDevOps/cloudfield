package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A replaced note is dated by when it was replaced, not by the later
// change to its row that removing the middle note of its chain makes.
func TestMatchKnowledgeDatesANoteByWhenItWasReplaced(t *testing.T) {
	t.Parallel()
	replaced := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	moved := replaced.AddDate(0, 0, 4)
	db := seedKnowledgeV130(t, fmt.Sprintf(`
		INSERT INTO memory (id, workspace_id, kind, scope, source, title, body, author_member_id, hash, superseded_by, invalid_at, created_at, updated_at) VALUES
			('note-a', 'w1', 'gotcha', 'workspace', 'member', 'Old', 'Old', 'm-ada', '%s', 'note-c', %d, 1, %d),
			('note-c', 'w1', 'gotcha', 'workspace', 'member', 'New', 'New', 'm-ada', '%s', '', NULL, 2, 2);`,
		MemoryHash("Old"), replaced.UnixNano(), moved.UnixNano(), MemoryHash("New")))
	m, err := db.MatchKnowledge(context.Background(), "w1", "Old", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m == nil || m.State != string(KnowledgeSuperseded) || !m.At.Equal(replaced) {
		t.Fatalf("match = %+v, want superseded at %s", m, replaced)
	}
}
