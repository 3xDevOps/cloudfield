package shadow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/shadow"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// fakeReach lets the member reach every item, ref and cite unless listed.
type fakeReach struct {
	notMine   map[string]bool
	unreached map[string]bool
	badCites  map[string]bool
	outside   map[domain.WorkspaceID]bool
	err       error
	// checked runs after the item check, as a close landing then would.
	checked func()
}

func (f *fakeReach) ItemIsMembers(_ context.Context, it shadow.Item) (bool, error) {
	if f.checked != nil {
		f.checked()
	}
	return !f.notMine[it.Key], f.err
}

func (f *fakeReach) Reaches(_ context.Context, _ domain.MemberID, ref shadow.Ref) (bool, error) {
	return !f.unreached[ref.Kind+":"+ref.ID], f.err
}

func (f *fakeReach) Cites(_ context.Context, _ domain.MemberID, c shadow.Cite) (bool, error) {
	return !f.badCites[c.Kind+":"+c.ID], f.err
}

func (f *fakeReach) ReachesWorkspace(_ context.Context, _ domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	return !f.outside[ws], f.err
}

// draws is a Rand that makes each draw hidden (true) or visible (false).
func draws(hidden ...bool) *bytes.Buffer {
	var b bytes.Buffer
	for _, h := range hidden {
		// rand.Int(r, 5) reads one byte, masks it to three bits and
		// retries values of 5 or more.
		if h {
			b.WriteByte(0)
		} else {
			b.WriteByte(1)
		}
	}
	return &b
}

type env struct {
	db     *store.DB
	path   string
	member domain.MemberID
	other  domain.MemberID
	ws     domain.WorkspaceID
	reach  *fakeReach
	rec    *shadow.Recorder
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	db, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "demo"}
	if err := db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	alice := &domain.Member{DisplayName: "Alice", Role: domain.RoleCollaborator}
	bob := &domain.Member{DisplayName: "Bob", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{alice, bob} {
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	reach := &fakeReach{notMine: map[string]bool{}, unreached: map[string]bool{}, badCites: map[string]bool{}, outside: map[domain.WorkspaceID]bool{}}
	return &env{db: db, path: path, member: alice.ID, other: bob.ID, ws: ws.ID, reach: reach,
		rec: &shadow.Recorder{Store: db, Reach: reach}}
}

func (e *env) answer(key, pick string) shadow.Call {
	return shadow.Call{
		Item: shadow.Item{Member: e.member, Key: key, Workspace: e.ws, Run: "run-a", Tree: "run-a", Version: 1},
		Wake: "wb-1", Context: "ctx-1", Level: contextlevel.Own, Trees: []domain.RunID{"run-a"}, LevelVerdict: contextlevel.None,
		Method: "question.answer", Params: json.RawMessage(`{"option":"` + pick + `"}`), Door: shadow.DoorRecorded,
		Pick: pick, Reason: "the tests pass on " + pick,
		Evidence: []shadow.Ref{{Kind: "run", ID: "run-a"}},
		Cites:    []shadow.Cite{{Kind: "preference", ID: "pref-1", Version: 2}},
		Facts:    shadow.Facts{"question_version": json.RawMessage(`1`)},
	}
}

func (e *env) park(card string) shadow.Call {
	return shadow.Call{
		Item: shadow.Item{Member: e.member, Key: shadow.CallItem(card), Workspace: e.ws, Run: "run-a", Tree: "run-a"},
		Wake: "wb-1", Context: "ctx-1", Level: contextlevel.Own, LevelVerdict: contextlevel.Card,
		Method: "run.launch", Params: json.RawMessage(`{"task":"fix it"}`), Door: shadow.DoorPark, CardID: card,
		Reason: "a fix is ready", Facts: shadow.Facts{},
	}
}

func (e *env) view(t *testing.T, key string) shadow.PickView {
	t.Helper()
	got, err := e.rec.View(context.Background(), e.member, []string{key})
	if err != nil {
		t.Fatal(err)
	}
	return got[key]
}

func TestWakeCallIsRecordedWithPickReasonAndEvidence(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rec.Rand = draws(false)
	key := shadow.QuestionItem("q-1")
	id, err := e.rec.Record(context.Background(), e.answer(key, "opt-merge"))
	if err != nil || !strings.HasPrefix(id, "shc-") {
		t.Fatalf("Record = %q, %v", id, err)
	}
	v := e.view(t, key)
	if v.Hidden || v.Pick != "opt-merge" || v.Reason != "the tests pass on opt-merge" || v.CallID != id ||
		len(v.Evidence) != 1 || v.Evidence[0].ID != "run-a" || v.RevealedAt != nil {
		t.Fatalf("View = %+v; want the visible pick, reason, evidence and call", v)
	}
	recs, _, err := e.rec.List(context.Background(), e.member, shadow.ListQuery{})
	if err != nil || len(recs) != 1 {
		t.Fatalf("List = %+v, %v", recs, err)
	}
	r := recs[0]
	if r.Wake != "wb-1" || r.Level != contextlevel.Own || r.LevelVerdict != contextlevel.None || r.Door != shadow.DoorRecorded || r.Item.Version != 1 {
		t.Fatalf("record = %+v; want wake, level, verdict and door kept", r)
	}
}

func TestRecordRefusesWhatItMustNotKeep(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	key := shadow.QuestionItem("q-1")

	notWake := e.answer(key, "a")
	notWake.Wake = ""
	if _, err := e.rec.Record(ctx, notWake); err == nil || !strings.Contains(err.Error(), "only a wake turn's calls are recorded") {
		t.Fatalf("a call from no wake = %v", err)
	}
	e.reach.notMine[shadow.QuestionItem("q-bob")] = true
	if _, err := e.rec.Record(ctx, e.answer(shadow.QuestionItem("q-bob"), "a")); !errors.Is(err, shadow.ErrNotYours) ||
		err.Error() != "question.answer: question:q-bob is not yours, so your Assistant prepares nothing for it" {
		t.Fatalf("another member's item = %v", err)
	}
	long := e.answer(key, "a")
	long.Reason = strings.Repeat("x", shadow.MaxReasonBytes+1)
	if _, err := e.rec.Record(ctx, long); err == nil || err.Error() != "question.answer: reason exceeds 512 bytes" {
		t.Fatalf("a long reason = %v", err)
	}
	ctrl := e.answer(key, "a")
	ctrl.Reason = "fine\x1b[31m"
	if _, err := e.rec.Record(ctx, ctrl); err == nil {
		t.Fatal("a reason with a control character was recorded")
	}
	big := e.answer(key, "a")
	big.Params = json.RawMessage(`{"text":"` + strings.Repeat("x", shadow.MaxParamsBytes) + `"}`)
	if _, err := e.rec.Record(ctx, big); err == nil || err.Error() != "question.answer: the call's arguments exceed 16 KiB" {
		t.Fatalf("large params = %v", err)
	}
	refused := e.answer(key, "a")
	refused.Door = "refuse"
	if _, err := e.rec.Record(ctx, refused); err == nil {
		t.Fatal("a refused call was recorded; it belongs on the wake's tried list")
	}
	wrongCard := e.park("card-1")
	wrongCard.Item.Key = shadow.CallItem("card-2")
	if _, err := e.rec.Record(ctx, wrongCard); err == nil {
		t.Fatal("a park whose item names another card was recorded")
	}
	e.reach.err = errors.New("store gone")
	if _, err := e.rec.Record(ctx, e.answer(key, "a")); err == nil || !strings.Contains(err.Error(), "recording your Assistant's pick failed") {
		t.Fatalf("a failed reach read = %v", err)
	}
	if got, err := e.rec.View(ctx, e.member, []string{key}); err == nil && len(got) != 0 {
		t.Fatalf("refused calls left picks: %+v", got)
	}
}

func TestEvidenceTheMemberCannotReachIsDropped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rec.Rand = draws(false)
	e.reach.unreached["run:run-secret"] = true
	e.reach.badCites["rule:rule-bob"] = true
	c := e.answer(shadow.QuestionItem("q-1"), "a")
	c.Evidence = []shadow.Ref{{Kind: "run", ID: "run-secret"}}
	for i := range shadow.MaxEvidence + 2 {
		c.Evidence = append(c.Evidence, shadow.Ref{Kind: "run", ID: "run-" + string(rune('a'+i))})
	}
	c.Cites = []shadow.Cite{{Kind: "rule", ID: "rule-bob", Version: 1}, {Kind: "preference", ID: "pref-1", Version: 1}}
	if _, err := e.rec.Record(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	row := e.lastRow(t)
	if len(row.Evidence) != shadow.MaxEvidence || row.EvidenceDropped != 3 {
		t.Fatalf("evidence kept %d, dropped %d; want %d kept and 3 dropped", len(row.Evidence), row.EvidenceDropped, shadow.MaxEvidence)
	}
	for _, ref := range row.Evidence {
		if ref.ID == "run-secret" {
			t.Fatal("evidence the member cannot reach was stored")
		}
	}
	if len(row.Cites) != 1 || row.Cites[0].ID != "pref-1" || row.CitesDropped != 1 {
		t.Fatalf("cites = %+v dropped %d; want only the member's own", row.Cites, row.CitesDropped)
	}
}

func (e *env) lastRow(t *testing.T) shadow.Row {
	t.Helper()
	rows, err := e.db.ShadowCalls(context.Background(), e.member)
	if err != nil || len(rows) == 0 {
		t.Fatalf("ShadowCalls = %v, %v", rows, err)
	}
	return rows[len(rows)-1]
}

func TestHiddenDecisionIsMadeOnceAndKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	key := shadow.QuestionItem("q-1")
	e.rec.Rand = draws(true, false, false)
	if _, err := e.rec.Record(ctx, e.answer(key, "a")); err != nil {
		t.Fatal(err)
	}
	second := e.answer(key, "b")
	second.Wake = "wb-2"
	if _, err := e.rec.Record(ctx, second); err != nil {
		t.Fatal(err)
	}
	replaced := e.answer(key, "c")
	replaced.Item.Version = 2
	if _, err := e.rec.Record(ctx, replaced); err != nil {
		t.Fatal(err)
	}
	if v := e.view(t, key); !v.Hidden || v.Pick != "" || v.Reason != "" {
		t.Fatalf("after a second wake and a replaced question the view is %+v; want still hidden", v)
	}
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(e.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e.db, e.rec.Store = db, db
	if v := e.view(t, key); !v.Hidden {
		t.Fatalf("after a restart the view is %+v; want hidden", v)
	}
}

func TestRecorderRandForcesTheDraw(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rec.Rand = draws(true, false)
	if _, err := e.rec.Record(context.Background(), e.answer(shadow.QuestionItem("q-1"), "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rec.Record(context.Background(), e.answer(shadow.PermissionItem("run-a", "req-1"), "allow_once")); err != nil {
		t.Fatal(err)
	}
	if !e.view(t, shadow.QuestionItem("q-1")).Hidden || e.view(t, shadow.PermissionItem("run-a", "req-1")).Hidden {
		t.Fatal("a fixed Rand did not decide the draws")
	}
}

func TestHiddenDrawIgnoresTheCall(t *testing.T) {
	t.Parallel()
	for _, hidden := range []bool{true, false} {
		for _, pick := range []string{"a", "b", "a-very-different-pick"} {
			e := newEnv(t)
			src := draws(hidden)
			e.rec.Rand = src
			c := e.answer(shadow.QuestionItem("q-1"), pick)
			c.Reason = "reason for " + pick
			if _, err := e.rec.Record(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			if src.Len() != 0 {
				t.Fatalf("the draw did not read its source")
			}
			if got := e.view(t, c.Item.Key).Hidden; got != hidden {
				t.Fatalf("pick %q with source %v drew hidden=%v", pick, hidden, got)
			}
		}
	}
}

func TestCallItemIsNeverHidden(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rec.Rand = draws(true, true, true)
	if _, err := e.rec.Record(context.Background(), e.park("card-1")); err != nil {
		t.Fatal(err)
	}
	if v := e.view(t, shadow.CallItem("card-1")); v.Hidden || v.Reason != "a fix is ready" {
		t.Fatalf("a parked call's item = %+v; want visible", v)
	}
	if _, err := e.rec.Record(context.Background(), e.answer(shadow.QuestionItem("q-1"), "a")); err != nil {
		t.Fatal(err)
	}
	if !e.view(t, shadow.QuestionItem("q-1")).Hidden {
		t.Fatal("a question recorded with the same Rand was not hidden")
	}
}

func TestRecordedAnswerRaisesNoCard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rec.Rand = draws(false, false, false, false)
	for _, kind := range []string{"in_person", "pictures", "group", "later_version"} {
		c := e.answer(shadow.QuestionItem("q-"+kind), "a")
		c.Facts = shadow.Facts{kind: json.RawMessage(`true`)}
		if _, err := e.rec.Record(context.Background(), c); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if row := e.lastRow(t); row.Door != shadow.DoorRecorded || row.CardID != "" {
			t.Fatalf("%s: recorded as %s with card %q; want recorded with no card", kind, row.Door, row.CardID)
		}
	}
	withCard := e.answer(shadow.QuestionItem("q-x"), "a")
	withCard.CardID = "card-1"
	if _, err := e.rec.Record(context.Background(), withCard); err == nil {
		t.Fatal("a recorded answer carried a card")
	}
}

func TestOnlyARecordedPickHandlesItsEvent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	e.rec.Rand = draws(false, false)
	e.reach.notMine[shadow.QuestionItem("q-refused")] = true
	if _, err := e.rec.Record(ctx, e.answer(shadow.QuestionItem("q-refused"), "a")); err == nil {
		t.Fatal("a refused answer was recorded")
	}
	if _, err := e.rec.Record(ctx, e.answer(shadow.PermissionItem("run-a", "req-1"), "allow_once")); err != nil {
		t.Fatal(err)
	}
	got, err := e.rec.Handled(ctx, e.member, "wb-1")
	if err != nil {
		t.Fatal(err)
	}
	if got[domain.QuestionNeed("q-refused")] {
		t.Fatal("a refused answer handled its question event")
	}
	if !got[domain.InputNeed("run-a", "req-1")] || len(got) != 1 {
		t.Fatalf("Handled = %v; want only the permission request's input event", got)
	}
}

func TestHandledListsThisWakesItems(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	e.rec.Rand = draws(false, false)
	if _, err := e.rec.Record(ctx, e.answer(shadow.QuestionItem("q-1"), "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rec.Record(ctx, e.park("card-2")); err != nil {
		t.Fatal(err)
	}
	later := e.answer(shadow.QuestionItem("q-2"), "a")
	later.Wake = "wb-2"
	if _, err := e.rec.Record(ctx, later); err != nil {
		t.Fatal(err)
	}
	got, err := e.rec.Handled(ctx, e.member, "wb-1")
	if err != nil || len(got) != 1 || !got[domain.QuestionNeed("q-1")] {
		t.Fatalf("Handled(wb-1) = %v, %v; want question:q-1 only", got, err)
	}
	if got, _ := e.rec.Handled(ctx, e.other, "wb-1"); len(got) != 0 {
		t.Fatalf("another member's Handled = %v", got)
	}
}

func TestHiddenPickIsAbsentFromEveryRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	e.rec.Rand = draws(true)
	key := shadow.QuestionItem("q-1")
	c := e.answer(key, "opt-secret")
	c.Reason = "secret reason"
	if _, err := e.rec.Record(ctx, c); err != nil {
		t.Fatal(err)
	}
	check := func(where string, v shadow.PickView) {
		t.Helper()
		if !v.Hidden || v.Pick != "" || v.Reason != "" || len(v.Evidence) != 0 {
			t.Fatalf("%s shows %+v; want hidden and nothing else", where, v)
		}
	}
	check("View", e.view(t, key))
	recs, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{})
	if err != nil || len(recs) != 1 {
		t.Fatalf("List = %+v, %v", recs, err)
	}
	check("List", recs[0].View)
	av, err := e.rec.AssistantView(ctx, e.member, []string{key})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := av[key]; ok {
		t.Fatalf("the Assistant's read shows %+v", av[key])
	}
	if got, _ := e.rec.View(ctx, e.other, []string{key}); len(got) != 0 {
		t.Fatalf("another member sees %+v", got)
	}
}

func TestAssistantReadsNoOpenPick(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	e.rec.Rand = draws(true, false)
	hidden, visible := shadow.QuestionItem("q-hidden"), shadow.QuestionItem("q-visible")
	for _, k := range []string{hidden, visible} {
		if _, err := e.rec.Record(ctx, e.answer(k, "a")); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.rec.AssistantView(ctx, e.member, []string{hidden, visible})
	if err != nil || len(got) != 0 {
		t.Fatalf("the Assistant's read of open items = %+v, %v; want nothing, hidden or not", got, err)
	}
	if !e.view(t, hidden).Hidden || e.view(t, visible).Pick != "a" {
		t.Fatal("the person's view changed")
	}
	at := time.Unix(1_800_000_000, 0).UTC()
	for _, k := range []string{hidden, visible} {
		if err = e.db.RevealPick(ctx, e.member, k, shadow.Close{As: "answered", Answer: "a", Actor: shadow.ActorPerson, Version: 1, At: at}); err != nil {
			t.Fatal(err)
		}
	}
	got, err = e.rec.AssistantView(ctx, e.member, []string{hidden, visible})
	if err != nil || got[hidden].Pick != "a" || got[visible].Pick != "a" {
		t.Fatalf("after the items closed the Assistant reads %+v, %v; want both picks", got, err)
	}
}

func TestPickIsRevealedWhenTheItemCloses(t *testing.T) {
	t.Parallel()
	kinds := []string{"answered", "answered_late", "defaulted", "dismissed", "withdrawn", "superseded", "cancelled", "approved", "declined", "expired"}
	for _, as := range kinds {
		e := newEnv(t)
		ctx := context.Background()
		e.rec.Rand = draws(true)
		key := shadow.QuestionItem("q-1")
		if _, err := e.rec.Record(ctx, e.answer(key, "a")); err != nil {
			t.Fatal(err)
		}
		at := time.Unix(1_800_000_000, 0).UTC()
		if err := e.db.RevealPick(ctx, e.member, key, shadow.Close{As: as, Actor: "none", At: at}); err != nil {
			t.Fatalf("%s: %v", as, err)
		}
		v := e.view(t, key)
		if !v.Hidden || v.Pick != "a" || v.Reason == "" || v.RevealedAt == nil || !v.RevealedAt.Equal(at) {
			t.Fatalf("%s: view after the close = %+v; want the pick revealed", as, v)
		}
		if err := e.db.RevealPick(ctx, e.member, key, shadow.Close{As: "answered", Actor: shadow.ActorPerson, Answer: "a", Version: 1, At: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		recs, _, _ := e.rec.List(ctx, e.member, shadow.ListQuery{})
		if recs[0].ClosedAs != as {
			t.Fatalf("a second close rewrote %s to %s", as, recs[0].ClosedAs)
		}
		if _, err := e.rec.Record(ctx, e.answer(key, "b")); err == nil {
			t.Fatalf("%s: a call on a closed item was recorded", as)
		}
	}
	e := newEnv(t)
	if err := e.db.RevealPick(context.Background(), e.member, "question:q-none", shadow.Close{As: "answered", At: time.Now()}); err != nil {
		t.Fatalf("revealing an item with no pick = %v; want nothing done", err)
	}
	if err := e.db.RevealPick(context.Background(), e.member, "question:q-none", shadow.Close{As: "lost", At: time.Now()}); err == nil {
		t.Fatal("an unknown close kind was accepted")
	}
}

func TestAgreementCountsOnlyAPersonsAnswer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		as, actor, voucher, answer string
		want                       string
	}{
		{"answered", shadow.ActorPerson, "", "a", "same"},
		{"answered_late", shadow.ActorPerson, "", "b", "different"},
		{"answered", shadow.ActorPerson, "always:mem-alice", "a", "none"},
		{"answered", "connector", "", "a", "none"},
		{"answered", "assistant", "", "a", "none"},
		{"answered", "none", "", "", "none"},
		{"dismissed", shadow.ActorPerson, "", "a", "none"},
		{"withdrawn", shadow.ActorPerson, "", "a", "none"},
		{"superseded", shadow.ActorPerson, "", "a", "none"},
	}
	for _, c := range cases {
		e := newEnv(t)
		ctx := context.Background()
		e.rec.Rand = draws(true)
		key := shadow.QuestionItem("q-1")
		if _, err := e.rec.Record(ctx, e.answer(key, "a")); err != nil {
			t.Fatal(err)
		}
		if err := e.db.RevealPick(ctx, e.member, key, shadow.Close{As: c.as, Answer: c.answer, Actor: c.actor, Voucher: c.voucher, Version: 1, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		recs, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{})
		if err != nil || recs[0].Agreement != c.want || recs[0].AnswerActor != c.actor {
			t.Errorf("%s by %s %q answering %q: agreement %q actor %q, %v; want %q", c.as, c.actor, c.voucher, c.answer, recs[0].Agreement, recs[0].AnswerActor, err, c.want)
		}
	}
	e := newEnv(t)
	if _, err := e.rec.Record(context.Background(), e.park("card-1")); err != nil {
		t.Fatal(err)
	}
	if err := e.db.RevealPick(context.Background(), e.member, shadow.CallItem("card-1"), shadow.Close{As: "approved", Answer: "approved", Actor: shadow.ActorPerson, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if recs, _, _ := e.rec.List(context.Background(), e.member, shadow.ListQuery{}); recs[0].Agreement != "none" {
		t.Fatalf("a card decision recorded agreement %q; a call has no pick to agree with", recs[0].Agreement)
	}
}

func TestLaterVersionAnswerHasNoAgreement(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	e.rec.Rand = draws(true)
	key := shadow.QuestionItem("q-1")
	if _, err := e.rec.Record(ctx, e.answer(key, "a")); err != nil {
		t.Fatal(err)
	}
	if err := e.db.RevealPick(ctx, e.member, key, shadow.Close{As: "answered", Answer: "a", Actor: shadow.ActorPerson, Version: 2, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if recs, _, _ := e.rec.List(ctx, e.member, shadow.ListQuery{}); recs[0].Agreement != "none" {
		t.Fatalf("an answer at a later version recorded agreement %q; want none", recs[0].Agreement)
	}
}

func TestViewWithholdsEvidenceTheViewerNoLongerReaches(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	e.rec.Rand = draws(false)
	key := shadow.QuestionItem("q-1")
	c := e.answer(key, "a")
	c.Evidence = []shadow.Ref{{Kind: "run", ID: "run-a"}, {Kind: "run", ID: "run-in-b"}}
	if _, err := e.rec.Record(ctx, c); err != nil {
		t.Fatal(err)
	}
	e.reach.unreached["run:run-in-b"] = true
	const note = "Your Assistant's reason cites a workspace you no longer reach."
	withheld := func(where string, v shadow.PickView) {
		t.Helper()
		if v.Reason != "" || v.Note != note || len(v.Evidence) != 1 || v.Evidence[0].ID != "run-a" || v.Pick != "a" {
			t.Fatalf("%s after losing B = %+v; want no B ref, no reason, the note", where, v)
		}
	}
	withheld("View", e.view(t, key))
	recs, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	withheld("List", recs[0].View)
	delete(e.reach.unreached, "run:run-in-b")
	if v := e.view(t, key); v.Reason == "" || v.Note != "" || len(v.Evidence) != 2 {
		t.Fatalf("after B is restored the view is %+v; want both refs and the reason", v)
	}
}

func TestListPagesAndWithholdsHiddenPicks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	const n = 7
	hidden := make([]bool, n)
	hidden[2], hidden[5] = true, true
	e.rec.Rand = draws(hidden...)
	for i := range n {
		if _, err := e.rec.Record(ctx, e.answer(shadow.QuestionItem("q-"+string(rune('a'+i))), "opt")); err != nil {
			t.Fatal(err)
		}
	}
	var all []shadow.Record
	cursor := ""
	for range n {
		page, next, err := e.rec.List(ctx, e.member, shadow.ListQuery{Limit: 3, Before: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if len(page) > 3 {
			t.Fatalf("a page of limit 3 held %d", len(page))
		}
		all = append(all, page...)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(all) != n {
		t.Fatalf("paging returned %d records; want %d", len(all), n)
	}
	seen := map[string]bool{}
	hiddenCount := 0
	for _, r := range all {
		if seen[r.Item.Key] {
			t.Fatalf("%s returned twice", r.Item.Key)
		}
		seen[r.Item.Key] = true
		if r.View.Hidden {
			hiddenCount++
			if r.View.Pick != "" || r.View.Reason != "" {
				t.Fatalf("a hidden open record carries %+v", r.View)
			}
		}
	}
	if hiddenCount != 2 {
		t.Fatalf("%d hidden records; want 2", hiddenCount)
	}
	open := false
	if recs, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{Open: &open}); err != nil || len(recs) != 0 {
		t.Fatalf("closed records = %d, %v; want none", len(recs), err)
	}
	if _, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{Limit: 101}); err == nil {
		t.Fatal("a limit over 100 was accepted")
	}
	e.reach.outside[e.ws] = true
	if recs, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{}); err != nil || len(recs) != 0 {
		t.Fatalf("records in a workspace the member no longer reaches = %d, %v; want none", len(recs), err)
	}
}

func TestRecordOnAQuestionClosedMeanwhileIsRevealed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	rn := &domain.Run{WorkspaceID: e.ws, MemberID: e.member, Task: "fix the parser", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, rn); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: rn.ID, Source: "ask", IdempotencyKey: "ask-1", Text: "Merge now?", Urgency: "blocking",
		Options: []store.QuestionOption{{ID: "a", Label: "Yes"}, {ID: "b", Label: "No"}}}
	if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	e.reach.checked = func() {
		if _, err := e.db.DismissQuestion(ctx, q.ID, e.member, "", time.Now().UTC()); err != nil {
			t.Error(err)
		}
	}
	e.rec.Rand = draws(true)
	key := shadow.QuestionItem(q.ID)
	if _, err := e.rec.Record(ctx, e.answer(key, "a")); err != nil {
		t.Fatal(err)
	}
	v := e.view(t, key)
	if v.RevealedAt == nil || v.Pick != "a" {
		t.Fatalf("a pick recorded on a question dismissed meanwhile = %+v; want it revealed, never an open hidden row", v)
	}
	recs, _, err := e.rec.List(ctx, e.member, shadow.ListQuery{})
	if err != nil || len(recs) != 1 || recs[0].ClosedAs != "dismissed" || recs[0].Agreement != "none" {
		t.Fatalf("record = %+v, %v; want closed as dismissed with no agreement", recs, err)
	}
}
