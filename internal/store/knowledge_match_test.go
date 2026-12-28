package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	m, err := db.MatchKnowledge(context.Background(), "w1", "m-ada", "Old", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m == nil || m.State != string(KnowledgeSuperseded) || !m.At.Equal(replaced) {
		t.Fatalf("match = %+v, want superseded at %s", m, replaced)
	}
}

// A live member item duplicates a note only for the member who holds it,
// under an id a merge moved into theirs too: one written for someone else
// is not the importer's note.
func TestMatchKnowledgeKeepsAMemberItemToItsHolder(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `INSERT INTO members (id, display_name, color, role, merged_into, created_at) VALUES
		('m-old', 'Root (old)', '#4363d8', 'admin', 'm-root', 1);`)
	ctx := context.Background()
	for _, ref := range []string{"m-root", "m-old"} {
		body := "Run the slow suite for " + ref + "."
		item := mustCreateKnowledge(t, db, &KnowledgeItem{Type: KnowledgeRule, WorkspaceID: "w1", ScopeKind: KnowledgeScopeMember, ScopeRef: ref,
			Current: KnowledgeVersion{Body: body, Source: MemoryFromMember, AuthorID: "m-ada"}})
		for member, want := range map[string]string{"m-root": item.ID, "m-ada": ""} {
			m, err := db.MatchKnowledge(ctx, "w1", domain.MemberID(member), body, nil)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if m != nil {
				got = m.ItemID
			}
			if got != want {
				t.Errorf("a rule held by %s, imported by %s, matches %q; want %q", ref, member, got, want)
			}
		}
	}
}
