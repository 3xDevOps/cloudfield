package server

import (
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A member's Assistant records a pick only on an item of that member: a
// question they own, a request on their session nobody else controls, or
// their own card; and keeps only references to what they reach.
func TestReachRefusesAnotherMembersItem(t *testing.T) {
	ctx := t.Context()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "reach", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Role: domain.RoleCollaborator}
	bob := &domain.Member{DisplayName: "Bob", TailnetLogin: "bob@example.com", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{ada, bob} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.GrantWorkspace(ctx, ws.ID, ada.ID, ""); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "k1", Text: "Merge?",
		Options: []store.QuestionOption{{ID: "yes", Label: "Yes"}}}
	if _, err = db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	leases := control.New(control.Config{})
	reach := wakeReach{db: db, control: leases}
	permission := shadow.PermissionItem(run.ID, "req-1")
	for _, c := range []struct {
		member domain.MemberID
		key    string
		want   bool
	}{
		{ada.ID, shadow.QuestionItem(q.ID), true},
		{bob.ID, shadow.QuestionItem(q.ID), false},
		{ada.ID, permission, true},
		{bob.ID, permission, false},
		{ada.ID, shadow.CallItem("no-such-card"), false},
		{ada.ID, "watch:w-1", false},
	} {
		got, rerr := reach.ItemIsMembers(ctx, shadow.Item{Member: c.member, Key: c.key})
		if rerr != nil || got != c.want {
			t.Fatalf("%s's %s = %v, %v; want %v", c.member, c.key, got, rerr, c.want)
		}
	}
	if _, _, err = leases.Acquire(string(run.ID), string(bob.ID), "s-1", false); err != nil {
		t.Fatal(err)
	}
	if got, rerr := reach.ItemIsMembers(ctx, shadow.Item{Member: ada.ID, Key: permission}); rerr != nil || got {
		t.Fatalf("a request on Ada's session Bob controls = %v, %v; want not Ada's", got, rerr)
	}
	for _, c := range []struct {
		member domain.MemberID
		ref    shadow.Ref
		want   bool
	}{
		{ada.ID, shadow.Ref{Kind: "run", ID: string(run.ID)}, true},
		{bob.ID, shadow.Ref{Kind: "run", ID: string(run.ID)}, false},
		{ada.ID, shadow.Ref{Kind: "file", ID: "README.md"}, false},
	} {
		if got, rerr := reach.Reaches(ctx, c.member, c.ref); rerr != nil || got != c.want {
			t.Fatalf("%s reaches %+v = %v, %v; want %v", c.member, c.ref, got, rerr, c.want)
		}
	}
}
