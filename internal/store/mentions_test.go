package store

import (
	"maps"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A mention another message takes over is still the one its member's devices
// were told of.
func TestAMentionKeepsItsOriginInTheMessageThatTakesItOver(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	first := &RoomMessage{WorkspaceID: workspace.ID, RunID: run.ID, ActorID: member.ID, Kind: RoomMessageComment, Body: "Lin and Lin", IdempotencyKey: "first",
		Mentions: []RoomMention{{MemberID: member.ID, Length: 3}, {MemberID: member.ID, Start: 8, Length: 3}}}
	second := &RoomMessage{WorkspaceID: workspace.ID, RunID: run.ID, ActorID: member.ID, Kind: RoomMessageComment, Body: "Lin and Lin", IdempotencyKey: "second"}
	for _, m := range []*RoomMessage{first, second} {
		if err := db.CreateRoomMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	origins := func(want map[string]string) {
		t.Helper()
		if got, err := db.MentionOrigins(ctx, member.ID, []domain.RunID{run.ID}); err != nil || !maps.Equal(got, want) {
			t.Fatalf("MentionOrigins = %v, %v; want %v", got, err, want)
		}
	}
	origins(map[string]string{first.ID: first.ID})
	if _, err := db.db.ExecContext(ctx, `UPDATE room_mentions SET message_id = ? WHERE message_id = ?`, second.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	origins(map[string]string{second.ID: first.ID})
	if _, err := db.SeeMentions(ctx, member.ID, []string{second.ID}, run.CreatedAt); err != nil {
		t.Fatal(err)
	}
	origins(map[string]string{})
}
