package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TypedMemory returns the live notes a member typed, under their own id or
// one merged into it, and only in the workspaces they reach: not a note
// someone else wrote and they pinned, an agent's, a replaced one, or one of
// a deleted session.
func TestTypedMemoryIsTheMembersOwnWithinReach(t *testing.T) {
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
		notes, err := db.TypedMemory(ctx, ada.ID, tc.reach)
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
