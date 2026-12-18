package store

import (
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Stored work that a stopped server would miss holds it awake, and work
// that is over does not.
func TestSleepHolds(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	if holds, err := db.SleepHolds(ctx); err != nil || len(holds) != 0 {
		t.Fatalf("an empty store: %q, %v", holds, err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	if err := db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "w", BaseBranch: "main", OwnerID: member.ID}
	if err := db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	tmpl := &Template{WorkspaceID: ws.ID, Name: "nightly", Task: "t", Harness: "claude"}
	if err := db.SaveTemplate(ctx, tmpl); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSchedule(ctx, &Schedule{TemplateID: tmpl.ID, Cron: "0 3 * * *", MemberID: member.ID}, false); err != nil {
		t.Fatal(err)
	}
	holds, err := db.SleepHolds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(holds, "; "), "1 schedules (scheduled launches)"; got != want {
		t.Fatalf("holds %q, want %q", got, want)
	}

	if err = db.DeleteSchedule(ctx, tmpl.ID, ""); err != nil {
		t.Fatal(err)
	}
	if holds, err = db.SleepHolds(ctx); err != nil || len(holds) != 0 {
		t.Fatalf("after the work ended: %q, %v", holds, err)
	}
}
