package store

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Stored work that a stopped server would miss holds it awake, and work
// that is over does not.
func TestSleepHolds(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	if holds, err := db.SleepHolds(ctx, time.Now()); err != nil || len(holds) != 0 {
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
	holds, err := db.SleepHolds(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(holds, "; "), "1 schedules (scheduled launches)"; got != want {
		t.Fatalf("holds %q, want %q", got, want)
	}

	if err = db.DeleteSchedule(ctx, tmpl.ID, ""); err != nil {
		t.Fatal(err)
	}
	if holds, err = db.SleepHolds(ctx, time.Now()); err != nil || len(holds) != 0 {
		t.Fatalf("after the work ended: %q, %v", holds, err)
	}
}

// Work a watch still owes after its last check holds the server awake:
// a result not yet written to its session, a notice not yet sent, and a
// notice kept for a digest. A paused watch's notice does not.
func TestSleepHoldsOwedWatchWork(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunCompleted}
	if err := db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	w := &Watch{MemberID: member.ID, WorkspaceID: ws.ID, TargetKind: "run", RunID: run.ID, Conditions: []string{"finished"},
		Source: "dashboard", State: "active", IdempotencyKey: "k1", CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := db.CreateWatch(ctx, w); err != nil {
		t.Fatal(err)
	}
	w.State, w.EndedAt = "done", &now
	w.Fired["finished"] = "k"
	notes, err := db.CommitWatchEvaluation(ctx, w, []*WatchNotification{{Condition: "finished", Key: "k", Title: "t", CreatedAt: now, PushState: WatchPushPending}})
	if err != nil || len(notes) != 1 {
		t.Fatalf("record the notice: %d, %v", len(notes), err)
	}
	holds := func(what string) string {
		t.Helper()
		got, herr := db.SleepHolds(ctx, time.Now())
		if herr != nil {
			t.Fatalf("%s: %v", what, herr)
		}
		return strings.Join(got, "; ")
	}
	if got := holds("a notice to send"); got != "1 watch notices not sent yet" {
		t.Fatalf("with a finished watch's notice to send: %q", got)
	}
	if _, err = db.db.ExecContext(ctx, `UPDATE watches SET state = 'paused' WHERE id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	if got := holds("a paused watch"); got != "" {
		t.Fatalf("with a paused watch's notice: %q", got)
	}
	if err = db.SetWatchPush(ctx, notes[0].ID, WatchPushNone, 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `UPDATE watches SET state = 'done', wait_delivery_next_at = 1 WHERE id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	if got := holds("a result to deliver"); got != "1 watch results not delivered yet" {
		t.Fatalf("with a result to deliver: %q", got)
	}
	if _, err = db.db.ExecContext(ctx, `UPDATE watches SET wait_delivery_next_at = NULL WHERE id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	item := &DigestItem{MemberID: member.ID, Source: "watch", Key: notes[0].ID, Kind: "done", Title: "t", Overnight: true, CreatedAt: now}
	if err = db.AddDigestItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if got := holds("a digest"); got != "1 notices waiting for a digest" {
		t.Fatalf("with a notice kept for a digest: %q", got)
	}
	if err = db.DeleteDigestItems(ctx, member.ID, []*DigestItem{item}); err != nil {
		t.Fatal(err)
	}
	if got := holds("nothing owed"); got != "" {
		t.Fatalf("with nothing owed: %q", got)
	}
}

// A connector holds the server awake until its access has lapsed.
func TestSleepHoldsLeavesOutLapsedConnectors(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	member := mustCreateMember(t, db)
	now := time.Now().UTC()
	conn := &Connector{Member: member.ID, ClientID: "client", ClientName: "Example", RedirectHost: "client.example", Resource: "https://cloudfield.test/mcp",
		Scopes: []string{"read"}, CreatedAt: now}
	if err := db.CreateConnector(ctx, conn, ConnectorTokens{Access: "a", AccessExpiresAt: now.Add(time.Minute),
		Refresh: "r", RefreshExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if holds, err := db.SleepHolds(ctx, now); err != nil || strings.Join(holds, "; ") != "1 connectors" {
		t.Fatalf("with a live connector: %q, %v", holds, err)
	}
	if holds, err := db.SleepHolds(ctx, now.Add(2*time.Hour)); err != nil || len(holds) != 0 {
		t.Fatalf("once its access lapsed: %q, %v", holds, err)
	}
}
