package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/shadow"
)

type pickFixture struct {
	db   *DB
	path string
	m    *domain.Member
	run  *domain.Run
	n    int
}

func newPickFixture(t *testing.T) *pickFixture {
	t.Helper()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	wake := contextlevel.Ref{Member: m.ID, Kind: contextlevel.KindWake, Wake: "wb-1"}
	if err := db.Open(context.Background(), wake, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "event:question"}); err != nil {
		t.Fatal(err)
	}
	for _, batch := range []string{"wb-1", "wb-2"} {
		if _, err := db.db.ExecContext(context.Background(), `INSERT INTO wake_batches (id, member_id, state, blocking, opened_at, closes_at, closed_at)
			VALUES (?, ?, 'closed', 0, 0, 0, 0)`, batch, m.ID); err != nil {
			t.Fatal(err)
		}
	}
	return &pickFixture{db: db, path: path, m: m, run: run}
}

// woken puts the member's need in batch, as a claim of that batch leaves
// it.
func (f *pickFixture) woken(t *testing.T, need, batch string) {
	t.Helper()
	if _, err := f.db.db.ExecContext(context.Background(), `INSERT INTO member_events (id, member_id, need_key, kind, priority, payload, state, created_at, batch_id)
		VALUES (?1, ?2, ?3, 'question', 1, '{}', ?4, 0, ?5) ON CONFLICT (member_id, need_key) DO UPDATE SET state = ?4, batch_id = ?5`,
		"mev-"+need, f.m.ID, need, MemberEventWoken, batch); err != nil {
		t.Fatal(err)
	}
}

func (f *pickFixture) reopen(t *testing.T) {
	t.Helper()
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.db = db
}

func (f *pickFixture) question(t *testing.T) string {
	t.Helper()
	f.n++
	q := &Question{RunID: f.run.ID, Source: "ask", IdempotencyKey: "ask-" + string(rune('a'+f.n)), Text: "Merge " + string(rune('a'+f.n)) + "?", Urgency: "blocking",
		Options: []QuestionOption{{ID: "opt-a", Label: "Yes"}, {ID: "opt-b", Label: "No"}}}
	if _, err := f.db.CreateQuestion(context.Background(), q, 0); err != nil {
		t.Fatal(err)
	}
	return shadow.QuestionItem(q.ID)
}

func (f *pickFixture) card(t *testing.T, id string) string {
	t.Helper()
	now := time.Now()
	if err := f.db.AddAssistantCard(context.Background(), &AssistantCard{ID: id, MemberID: f.m.ID, Generation: 1, Method: "run.launch",
		Params: "{}", Card: "{}", Origin: "{}", State: "pending", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return shadow.CallItem(id)
}

func (f *pickFixture) record(t *testing.T, key, pick string, version int, hidden bool) {
	t.Helper()
	if err := f.recordFrom(t, "wb-1", key, pick, version, hidden); err != nil {
		t.Fatal(err)
	}
}

// recordFrom records pick on key from wake, with the need it answers in
// that wake's batch.
func (f *pickFixture) recordFrom(t *testing.T, wake, key, pick string, version int, hidden bool) error {
	t.Helper()
	door, card, need := shadow.DoorRecorded, "", ""
	held := key
	if id, ok := strings.CutPrefix(key, "call:"); ok {
		door, card, need = shadow.DoorPark, id, "stall:"+string(f.run.ID)+":idle"
		held = need
	} else if id, ok := strings.CutPrefix(key, "permission:"); ok {
		held = "input:" + id
	}
	f.woken(t, held, wake)
	id, err := newID("shc")
	if err != nil {
		t.Fatal(err)
	}
	return f.db.RecordCall(context.Background(), shadow.Row{ID: id, Hidden: hidden, CreatedAt: time.Now().UTC(), Call: shadow.Call{
		Item: shadow.Item{Member: f.m.ID, Key: key, Workspace: f.run.WorkspaceID, Run: f.run.ID, Version: version}, Wake: wake,
		Method: "question.answer", Params: json.RawMessage(`{}`), Door: door, CardID: card, Need: need, Pick: pick,
	}})
}

func (f *pickFixture) column(t *testing.T, col, key string) string {
	t.Helper()
	var v string
	if err := f.db.db.QueryRowContext(context.Background(), `SELECT `+col+` FROM assistant_picks WHERE member_id = ? AND item_key = ?`, f.m.ID, key).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAgreementNeedsTheSameVersionAndNoStandingChoice(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	at := time.Unix(1_800_000_000, 0).UTC()

	replaced := f.question(t)
	f.record(t, replaced, "opt-a", 1, true)
	if err := f.db.RevealPick(ctx, f.m.ID, replaced, shadow.Close{As: "answered", Answer: "opt-a", Actor: shadow.ActorPerson, Version: 2, At: at}); err != nil {
		t.Fatalf("the person's answer to the replaced question did not commit: %v", err)
	}
	if got := f.column(t, "agreement", replaced); got != "none" {
		t.Fatalf("an answer at v2 to a v1 pick recorded %q; want none", got)
	}

	always := shadow.PermissionItem(f.run.ID, "req-1")
	f.record(t, always, "allow_once", 0, true)
	if err := f.db.RevealPick(ctx, f.m.ID, always, shadow.Close{As: "answered", Answer: "allow_once", Actor: shadow.ActorPerson,
		Voucher: "always:" + string(f.m.ID), At: at}); err != nil {
		t.Fatal(err)
	}
	if got := f.column(t, "agreement", always); got != "none" {
		t.Fatalf("a request closed by an Always allow reply recorded %q; want none", got)
	}

	var same string
	for pick, want := range map[string]string{"opt-a": "same", "opt-b": "different"} {
		key := f.question(t)
		f.record(t, key, pick, 1, true)
		if err := f.db.RevealPick(ctx, f.m.ID, key, shadow.Close{As: "answered", Answer: "opt-a", Actor: shadow.ActorPerson, Version: 1, At: at}); err != nil {
			t.Fatal(err)
		}
		if got := f.column(t, "agreement", key); got != want {
			t.Fatalf("a v1 person answer to pick %s recorded %q; want %q", pick, got, want)
		}
		if want == "same" {
			same = key
		}
	}

	if _, err := f.db.db.ExecContext(ctx, `UPDATE assistant_picks SET answer_actor = 'connector' WHERE member_id = ? AND item_key = ?`,
		f.m.ID, same); err == nil {
		t.Fatal("the store kept agreement same on an answer that was not a person's")
	}
	if _, err := f.db.db.ExecContext(ctx, `UPDATE assistant_picks SET closed_as = 'dismissed' WHERE member_id = ? AND item_key = ?`,
		f.m.ID, same); err == nil {
		t.Fatal("the store kept agreement same on a dismissal")
	}
}

func TestCallItemCannotBeHidden(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	f.record(t, f.card(t, "card-1"), "", 0, false)
	if _, err := f.db.db.ExecContext(context.Background(), `UPDATE assistant_picks SET hidden = 1 WHERE member_id = ?`, f.m.ID); err == nil {
		t.Fatal("the store let a call item's pick be hidden")
	}
}

func TestStandingAnswerAndOverruleCloseAsThemselves(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	for _, state := range []string{"answered_by_standing", "overruled"} {
		key := f.question(t)
		if _, err := f.db.db.ExecContext(context.Background(), `UPDATE questions SET state = ?, answer = 'opt-a', closed_at = 1 WHERE id = ?`,
			state, strings.TrimPrefix(key, "question:")); err != nil {
			t.Fatal(err)
		}
		f.record(t, key, "opt-a", 0, true)
		if got := f.column(t, "closed_as", key); got != state {
			t.Fatalf("a pick on a question closed as %s closed as %q", state, got)
		}
		if got := f.column(t, "agreement", key); got != "none" {
			t.Fatalf("a pick on a question closed as %s recorded agreement %q; want none", state, got)
		}
	}
}

// claimWake gives run's member a claimed wake turn.
func claimWake(t *testing.T, db *DB, run *domain.Run) {
	t.Helper()
	ctx := context.Background()
	if err := db.GrantWorkspace(ctx, run.WorkspaceID, run.MemberID, ""); err != nil {
		t.Fatal(err)
	}
	e := &MemberEvent{MemberID: run.MemberID, NeedKey: "input:" + string(run.ID) + ":claim", Kind: "input", State: MemberEventOpen,
		RunID: run.ID, TreeRoot: run.ID, Level: "own", Priority: BlockingPriority, CreatedAt: wakeT0, Payload: MemberEventPayload{WorkspaceID: run.WorkspaceID}}
	if _, err := db.RecordMemberEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CloseWakeBatches(ctx, wakeT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimWake(ctx, e.BatchID, wakeT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestPermissionCloseIsKeptOnlyWhileAPickCanFollow(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	logged := func() int {
		t.Helper()
		var n int
		if err := f.db.db.QueryRowContext(ctx, `SELECT count(*) FROM shadow_item_closes WHERE member_id = ?`, f.m.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	answer := shadow.Close{As: "answered", Answer: "allow_once", Actor: shadow.ActorPerson, At: time.Unix(1_800_000_000, 0).UTC()}
	if err := f.db.RevealPick(ctx, f.m.ID, shadow.PermissionItem(f.run.ID, "req-quiet"), answer); err != nil {
		t.Fatal(err)
	}
	if n := logged(); n != 0 {
		t.Fatalf("an answer with no pick and no wake turn going logged %d closes; want none", n)
	}
	claimWake(t, f.db, f.run)
	late := shadow.PermissionItem(f.run.ID, "req-late")
	if err := f.db.RevealPick(ctx, f.m.ID, late, answer); err != nil {
		t.Fatal(err)
	}
	f.record(t, late, "allow_once", 0, true)
	if got := f.column(t, "closed_as", late); got != "answered" {
		t.Fatalf("a pick recorded after the answer, while the wake turn was going, closed as %q; want answered", got)
	}
}

func TestPermissionCloseGoesWithItsMember(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	claimWake(t, f.db, f.run)
	for _, col := range []string{"shadow_item_closes.member_id", "shadow_item_closes.answer_voucher", "assistant_picks.answer_voucher"} {
		if _, ok := memberRefs[col]; !ok {
			t.Fatalf("%s is not classified for a member merge", col)
		}
	}
	at := time.Unix(1_800_000_000, 0).UTC()
	always := shadow.Close{As: "answered", Answer: "allow_once", Actor: shadow.ActorPerson, Voucher: "always:" + string(f.m.ID), At: at}
	if err := f.db.RevealPick(ctx, f.m.ID, shadow.PermissionItem(f.run.ID, "req-unpicked"), always); err != nil {
		t.Fatal(err)
	}
	picked := shadow.PermissionItem(f.run.ID, "req-picked")
	f.record(t, picked, "allow_once", 0, true)
	if err := f.db.RevealPick(ctx, f.m.ID, picked, always); err != nil {
		t.Fatal(err)
	}
	other := mustCreateMember(t, f.db)
	claimWake(t, f.db, mustCreateRun(t, f.db, f.run.WorkspaceID, other.ID, domain.RunRunning))
	if err := f.db.RevealPick(ctx, other.ID, shadow.PermissionItem(f.run.ID, "req-unpicked"), always); err != nil {
		t.Fatal(err)
	}
	count := func() (mine, theirs int) {
		t.Helper()
		for m, n := range map[domain.MemberID]*int{f.m.ID: &mine, other.ID: &theirs} {
			if err := f.db.db.QueryRowContext(ctx, `SELECT count(*) FROM shadow_item_closes WHERE member_id = ?`, m).Scan(n); err != nil {
				t.Fatal(err)
			}
		}
		return mine, theirs
	}
	if mine, theirs := count(); mine != 2 || theirs != 1 {
		t.Fatalf("logged closes = %d mine, %d the other member's; want 2 and 1", mine, theirs)
	}
	if err := f.db.DeleteRun(ctx, f.run.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.DeleteMember(ctx, f.m.ID, ""); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	if mine, theirs := count(); mine != 0 || theirs != 1 {
		t.Fatalf("after the member was removed the log holds %d of theirs, %d of the other member's; want 0 and 1", mine, theirs)
	}
}

func TestCallKeepsTheExactContextOfItsTurn(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	other := contextlevel.Ref{Member: f.m.ID, Kind: contextlevel.KindWake, Wake: "wb-2"}
	if err := f.db.Open(ctx, other, contextlevel.Seen{Level: contextlevel.Team, Method: "event:report"}); err != nil {
		t.Fatal(err)
	}
	key := f.question(t)
	f.record(t, key, "opt-a", 1, false)
	var stored, want string
	if err := f.db.db.QueryRowContext(ctx, `SELECT context_id FROM shadow_calls WHERE member_id = ? AND item_key = ?`, f.m.ID, key).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if err := f.db.db.QueryRowContext(ctx, `SELECT id FROM assistant_contexts WHERE member_id = ? AND kind = 'wake' AND wake_id = 'wb-1'`, f.m.ID).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if stored == "" || stored != want {
		t.Fatalf("the call's context = %q; want wb-1's context %q", stored, want)
	}
}

// A pick is recorded only on a need the turn's own batch holds for the
// member: an answer to a question another turn holds, or a park naming a
// need of no turn, is refused and leaves the other turn's pick as it was.
func TestAPickIsRecordedOnlyForANeedOfItsOwnTurn(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	if err := f.db.Open(ctx, contextlevel.Ref{Member: f.m.ID, Kind: contextlevel.KindWake, Wake: "wb-2"},
		contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{f.run.ID}, Method: "event:question"}); err != nil {
		t.Fatal(err)
	}
	key := f.question(t)
	if err := f.recordFrom(t, "wb-2", key, "opt-b", 1, true); err != nil {
		t.Fatal(err)
	}
	card := f.card(t, "card-1")
	for _, c := range []shadow.Call{
		{Item: shadow.Item{Member: f.m.ID, Key: key, Workspace: f.run.WorkspaceID, Run: f.run.ID, Version: 1}, Door: shadow.DoorRecorded, Pick: "opt-a"},
		{Item: shadow.Item{Member: f.m.ID, Key: card, Workspace: f.run.WorkspaceID, Run: f.run.ID}, Door: shadow.DoorPark, CardID: "card-1",
			Need: "stall:" + string(f.run.ID) + ":idle"},
	} {
		c.Wake, c.Method, c.Params = "wb-1", "question.answer", json.RawMessage(`{}`)
		err := f.db.RecordCall(ctx, shadow.Row{ID: "shc-" + c.Door, Hidden: c.Door == shadow.DoorRecorded, CreatedAt: time.Now().UTC(), Call: c})
		if !errors.Is(err, shadow.ErrNotThisTurn) {
			t.Fatalf("%s on %s from a turn that does not hold its need = %v; want it refused", c.Door, c.Item.Key, err)
		}
	}
	if got := f.column(t, "pick", key); got != "opt-b" {
		t.Fatalf("the pick of the turn that holds the question = %q; want opt-b kept", got)
	}
	var calls int
	if err := f.db.db.QueryRowContext(ctx, `SELECT count(*) FROM shadow_calls WHERE member_id = ? AND wake_id = 'wb-1'`, f.m.ID).Scan(&calls); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("%d calls recorded from the turn that holds no need, want none", calls)
	}
}
