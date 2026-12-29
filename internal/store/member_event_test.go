package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMemberEventOncePerNeed(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)

	const racers = 8
	created := make([]bool, racers)
	ids := make([]string, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Go(func() {
			e := &MemberEvent{MemberID: m.ID, NeedKey: "question:q-1", Kind: "question", State: MemberEventOpen,
				Payload: MemberEventPayload{Urgency: "blocking", Route: "inside a grant"}}
			ok, err := db.RecordMemberEvent(ctx, e)
			if err != nil {
				t.Errorf("record %d: %v", i, err)
				return
			}
			created[i], ids[i] = ok, e.ID
		})
	}
	wg.Wait()
	if n := len(slices.DeleteFunc(slices.Clone(created), func(c bool) bool { return !c })); n != 1 {
		t.Fatalf("%d of %d concurrent inserts for one need created an event; want 1", n, racers)
	}
	if len(slices.Compact(slices.Clone(ids))) != 1 || ids[0] == "" {
		t.Fatalf("concurrent inserts returned events %q; want the one event", ids)
	}
	open, err := db.OpenMemberEvents(ctx, m.ID)
	if err != nil || len(open) != 1 || open[0].ID != ids[0] || open[0].Payload.Urgency != "blocking" || open[0].HandledAt != nil {
		t.Fatalf("open events = %+v, %v; want the one event, typed payload kept, not handled", open, err)
	}
	other := mustCreateMember(t, db)
	if ok, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: other.ID, NeedKey: "question:q-1", Kind: "question", State: MemberEventInbox}); err != nil || !ok {
		t.Fatalf("the same need for another member = %v, %v; want an event of its own", ok, err)
	}
}

func TestMemberEventMovesOnlyFromTheStateItIsIn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	if _, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: m.ID, NeedKey: "input:run-1:p1", Kind: "input", State: MemberEventOpen}); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(100, 0).UTC()
	move := func(from, to string, want bool) {
		t.Helper()
		if moved, err := db.MoveMemberEvent(ctx, m.ID, "input:run-1:p1", from, to, at); err != nil || moved != want {
			t.Fatalf("move %s to %s = %v, %v; want %v", from, to, moved, err, want)
		}
	}
	move(MemberEventInbox, MemberEventHandled, false)
	move(MemberEventOpen, MemberEventWoken, true)
	move(MemberEventOpen, MemberEventHandled, false)
	if open, err := db.OpenMemberEvents(ctx, m.ID); err != nil || len(open) != 0 {
		t.Fatalf("open events after the move = %+v, %v; want none", open, err)
	}
	e := &MemberEvent{MemberID: m.ID, NeedKey: "input:run-1:p1", Kind: "input", State: MemberEventOpen}
	if _, err := db.RecordMemberEvent(ctx, e); err != nil || e.State != MemberEventWoken || e.HandledAt == nil || !e.HandledAt.Equal(at) {
		t.Fatalf("event after the move = %+v, %v; want woken at %v", e, err, at)
	}
	if _, err := db.db.Exec(`UPDATE member_events SET state = 'later'`); err == nil {
		t.Error("member_events.state took a state outside the plan's")
	}
}

// The member events migration takes events on an existing database's
// members.
func TestMemberEventMigrationOnAnExistingDatabase(t *testing.T) {
	t.Parallel()
	version := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "CREATE TABLE member_events") }) + 1
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, version-1)
	if _, err := raw.Exec(`INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1)`,
		testKey(t, "")); err != nil {
		t.Fatalf("seed v%d: %v", version-1, err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration to v%d): %v", version, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	if ok, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: "m1", NeedKey: "card:c1:failed", Kind: "card", State: MemberEventDigest}); err != nil || !ok {
		t.Fatalf("RecordMemberEvent after the migration = %v, %v", ok, err)
	}
	if _, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: "m-missing", NeedKey: "card:c1:failed", Kind: "card", State: MemberEventDigest}); err == nil {
		t.Error("an event of a member that does not exist was recorded")
	}
}

// A session handed to another member takes its earlier owner's open and
// inbox events off their queue, by either transfer path; the new owner's
// events stay.
func TestMemberEventsDropWhenTheSessionChangesHands(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	mustGrantWorkspace(t, db, w.ID, ada.ID, bob.ID)
	byHandoff := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	byTransfer := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	for _, e := range []*MemberEvent{
		{MemberID: ada.ID, RunID: byHandoff.ID, NeedKey: "question:q-1", Kind: "question", State: MemberEventOpen},
		{MemberID: ada.ID, RunID: byTransfer.ID, NeedKey: "question:q-2", Kind: "question", State: MemberEventInbox},
		{MemberID: ada.ID, RunID: byHandoff.ID, NeedKey: domain.ReportNeed(byHandoff.ID, 1), Kind: "report", State: MemberEventDigest},
	} {
		if _, err := db.RecordMemberEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-1", WorkspaceID: w.ID, RunID: byHandoff.ID,
		ActorID: ada.ID, FromMemberID: ada.ID, ToMemberID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	if err := db.TransferRun(ctx, byTransfer.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.AdoptRun(ctx, byTransfer.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: bob.ID, RunID: byTransfer.ID, NeedKey: "question:q-3", Kind: "question",
		State: MemberEventOpen}); err != nil {
		t.Fatal(err)
	}
	for member, want := range map[domain.MemberID]int{ada.ID: 0, bob.ID: 1} {
		if open, err := db.OpenMemberEvents(ctx, member); err != nil || len(open) != want {
			t.Fatalf("open events of %s after the handoffs = %+v, %v; want %d", member, open, err, want)
		}
	}
	var dropped int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_events WHERE member_id = ? AND state = ? AND handled_at IS NOT NULL`,
		ada.ID, MemberEventDropped).Scan(&dropped); err != nil || dropped != 2 {
		t.Fatalf("Ada's dropped events = %d, %v; want both", dropped, err)
	}
	var linked int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_events WHERE member_id = ? AND batch_id IS NOT NULL`, ada.ID).Scan(&linked); err != nil || linked != 0 {
		t.Fatalf("Ada's events still in a batch = %d, %v; want none", linked, err)
	}
}

func TestHandoffDropsWokenEvents(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	mustGrantWorkspace(t, db, w.ID, ada.ID)
	run := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	e := &MemberEvent{MemberID: ada.ID, RunID: run.ID, TreeRoot: run.ID, Level: "own", NeedKey: "question:q-1", Kind: "question", State: MemberEventOpen}
	if _, err := db.RecordMemberEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if e.BatchID == "" || e.TreeRoot != run.ID || e.Level != "own" {
		t.Fatalf("recorded event = %+v; want it in a batch with its tree root and level", e)
	}
	if moved, err := db.MoveMemberEvent(ctx, ada.ID, e.NeedKey, MemberEventOpen, MemberEventWoken, time.Now()); err != nil || !moved {
		t.Fatalf("move to woken = %v, %v", moved, err)
	}
	if err := db.TransferRun(ctx, run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	var state, batch string
	if err := db.db.QueryRowContext(ctx, `SELECT state, COALESCE(batch_id, '') FROM member_events WHERE id = ?`, e.ID).Scan(&state, &batch); err != nil ||
		state != MemberEventDropped || batch != "" {
		t.Fatalf("woken event after the handoff = %s in batch %q, %v; want dropped and out of its batch", state, batch, err)
	}
}

func mustGrantWorkspace(t *testing.T, db *DB, ws domain.WorkspaceID, members ...domain.MemberID) {
	t.Helper()
	for _, m := range members {
		if err := db.GrantWorkspace(context.Background(), ws, m, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// A need recorded again while open re-arms its event, as new and in a
// batch, once it was dropped for a session not yet adopted, or handled for
// a question that is open again; a closed question's stays handled.
func TestAnOpenNeedReArmsItsSettledEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	w := mustCreateWorkspace(t, db)
	if _, err := db.db.ExecContext(ctx, `UPDATE workspaces SET questions = 1 WHERE id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	mustGrantWorkspace(t, db, w.ID, ada.ID, bob.ID)
	run := mustCreateRun(t, db, w.ID, bob.ID, domain.RunRunning)
	if err := db.TransferRun(ctx, run.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	q := &Question{RunID: run.ID, Source: QuestionFromAsk, IdempotencyKey: "k", Text: "keep the token?", Urgency: "blocking", CreatedAt: time.Now()}
	if _, err := db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	need := domain.QuestionNeed(q.ID)
	record := func(state string) (bool, *MemberEvent) {
		t.Helper()
		e := &MemberEvent{MemberID: ada.ID, RunID: run.ID, TreeRoot: run.ID, Level: "own", NeedKey: need, Kind: "question", State: state,
			Priority: BlockingPriority, CreatedAt: time.Now()}
		created, err := db.RecordMemberEvent(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		return created, e
	}
	armed := func(when string, created bool, e *MemberEvent) {
		t.Helper()
		if !created || e.State != MemberEventOpen || e.BatchID == "" || e.HandledAt != nil || e.Attempts != 0 {
			t.Fatalf("%s: record = %v, %+v; want the event open again, in a batch", when, created, e)
		}
	}

	if _, e := record(MemberEventDropped); e.State != MemberEventDropped {
		t.Fatalf("event before adoption = %+v; want dropped", e)
	}
	if err := db.AdoptRun(ctx, run.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	created, e := record(MemberEventOpen)
	armed("after adoption", created, e)

	if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "keep", AnsweredBy: ada.ID,
		AnsweredThrough: "cli", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if moved, err := db.SettleMemberEvent(ctx, ada.ID, need, time.Now()); err != nil || !moved {
		t.Fatalf("settle = %v, %v", moved, err)
	}
	if created, e = record(MemberEventOpen); created || e.State != MemberEventHandled {
		t.Fatalf("record while the question is closed = %v, %+v; want it left handled", created, e)
	}
	if state, err := db.ReopenQuestion(ctx, q.ID, ada.ID, time.Now()); err != nil || state != "open" {
		t.Fatalf("reopen = %s, %v", state, err)
	}
	created, e = record(MemberEventOpen)
	armed("after the question reopened", created, e)
	if open, err := db.OpenMemberEvents(ctx, ada.ID); err != nil || len(open) != 1 {
		t.Fatalf("open events = %+v, %v; want exactly one", open, err)
	}
}

// An event that went to the member without a pick counts as missed from
// then on, even once it is settled.
func TestMissedEventsStayCountedOnceSettled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	m := mustCreateMember(t, db)
	since := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	for i, key := range []string{"question:q-1", "question:q-2"} {
		if _, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: m.ID, NeedKey: key, Kind: "question", State: MemberEventInbox,
			CreatedAt: since.Add(time.Duration(i+1) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.RecordMemberEvent(ctx, &MemberEvent{MemberID: m.ID, NeedKey: "question:q-3", Kind: "question", State: MemberEventOpen,
		CreatedAt: since.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if moved, err := db.MoveMemberEvent(ctx, m.ID, "question:q-3", MemberEventOpen, MemberEventOverBudget, since.Add(2*time.Minute)); err != nil || !moved {
		t.Fatalf("over budget = %v, %v", moved, err)
	}
	if moved, err := db.SettleMemberEvent(ctx, m.ID, "question:q-1", since.Add(time.Hour)); err != nil || !moved {
		t.Fatalf("settle = %v, %v", moved, err)
	}
	if n, err := db.MissedMemberEvents(ctx, m.ID, since); err != nil || n != 3 {
		t.Fatalf("missed = %d, %v; want 3, the answered one too", n, err)
	}
	if n, err := db.MissedMemberEvents(ctx, m.ID, since.Add(90*time.Second)); err != nil || n != 2 {
		t.Fatalf("missed since the second = %d, %v; want 2", n, err)
	}
	if n, err := db.MissedMemberEvents(ctx, m.ID, since.Add(2*time.Minute)); err != nil || n != 0 {
		t.Fatalf("missed after the hold's start = %d, %v; want 0, the ones handed back as it began", n, err)
	}
}
