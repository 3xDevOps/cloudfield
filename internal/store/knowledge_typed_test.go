package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TypedKnowledge returns the live notes a member typed, under their own id or
// one merged into it, and only in the workspaces they reach: not a note
// someone else wrote and they pinned, an agent's, a replaced one, or one of
// a deleted session.
func TestTypedKnowledgeIsTheMembersOwnWithinReach(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	api := mustCreateWorkspace(t, db)
	docs := &domain.Workspace{Name: "docs"}
	if err := db.CreateWorkspace(ctx, docs); err != nil {
		t.Fatal(err)
	}
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	old := &domain.Member{DisplayName: "Ada (old)", PublicKey: testKey(t, "ada@old"), Color: "#4363d8", Role: domain.RoleCollaborator}
	if err := db.CreateMember(ctx, old); err != nil {
		t.Fatal(err)
	}
	note := func(ws domain.WorkspaceID, author domain.MemberID, source MemorySource, body string) *Memory {
		return mustAddNote(t, db, &Memory{WorkspaceID: ws, Source: source, AuthorID: author, Body: body})
	}
	mine := note(api.ID, ada.ID, MemoryFromMember, "Use bun in web/.")
	elsewhere := note(docs.ID, ada.ID, MemoryFromMember, "Write guides in the second person.")
	merged := note(api.ID, old.ID, MemoryFromMember, "Integration tests need Docker.")
	pinned := note(api.ID, bob.ID, MemoryFromMember, "Prefer table output.")
	if _, err := db.PinMemory(ctx, api.ID, pinned.ID, ada.ID, MemoryScopeMember, nil); err != nil {
		t.Fatal(err)
	}
	note(api.ID, ada.ID, MemoryFromAgent, "The build cache lives in /tmp.")
	replaced := note(api.ID, ada.ID, MemoryFromMember, "Use npm in web/.")
	if _, err := db.db.ExecContext(ctx, `UPDATE memory SET invalid_at = ? WHERE id = ?`, time.Now().UnixNano(), replaced.ID); err != nil {
		t.Fatal(err)
	}
	run := mustCreateRun(t, db, api.ID, ada.ID, domain.RunCompleted)
	gone := mustAddNote(t, db, &Memory{WorkspaceID: api.ID, Source: MemoryFromMember, AuthorID: ada.ID, RunID: run.ID, Body: "Run make deps first."})
	if _, err := db.PinMemory(ctx, api.ID, gone.ID, ada.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE members SET merged_into = ? WHERE id = ?`, ada.ID, old.ID); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		reach []domain.WorkspaceID
		want  []string
	}{
		{[]domain.WorkspaceID{api.ID, docs.ID}, []string{mine.ID, elsewhere.ID, merged.ID}},
		{[]domain.WorkspaceID{api.ID}, []string{mine.ID, merged.ID}},
		{[]domain.WorkspaceID{}, nil},
	} {
		notes, err := db.TypedKnowledge(ctx, ada.ID, tc.reach)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, n := range notes {
			got = append(got, n.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("Ada's notes reaching %v = %v, want %v", tc.reach, got, tc.want)
		}
	}
}

// Notes typed before the knowledge store read the same once migrated: a
// replaced note, an agent's and one of a session reaching a workspace
// outside the reader's are left out. An item no note made keeps the reach
// of the session that wrote it after a member revises it outside one.
func TestTypedKnowledgeAfterTheMigration(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `
		INSERT INTO memory (id, workspace_id, kind, scope, source, title, body, author_member_id, run_id, hash, superseded_by, invalid_at, created_at, updated_at) VALUES
			('note-a', 'w1', 'gotcha', 'workspace', 'member', 'A', 'A', 'm-ada', '', 'h1', '', NULL, 1, 1),
			('note-old', 'w1', 'gotcha', 'workspace', 'member', 'Old', 'Old', 'm-ada', '', 'h2', 'note-a', 2, 2, 2),
			('note-agent', 'w1', 'gotcha', 'workspace', 'agent', 'B', 'B', 'm-ada', 'r1', 'h3', '', NULL, 3, 3),
			('note-lib', 'w1', 'decision', 'member', 'member', 'C', 'C', 'm-ada', 'r2', 'h4', '', NULL, 4, 4);`)
	native := mustCreateKnowledge(t, db, &KnowledgeItem{Type: KnowledgeFact, WorkspaceID: "w1", ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "D", Source: MemoryFromMember, AuthorID: "m-ada", RunID: "r2"}})
	if _, err := db.ReviseKnowledge(context.Background(), "w1", native.ID, 1, KnowledgeVersion{Body: "E", Source: MemoryFromMember, AuthorID: "m-ada"}, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		reach []domain.WorkspaceID
		want  []string
	}{{[]domain.WorkspaceID{"w1"}, []string{"note-a"}}, {[]domain.WorkspaceID{"w1", "w2"}, []string{"note-a", "note-lib", native.ID}}} {
		items, err := db.TypedKnowledge(context.Background(), "m-ada", tc.reach)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range items {
			got = append(got, item.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("Ada's migrated notes reaching %v = %v, want %v", tc.reach, got, tc.want)
		}
	}
}
