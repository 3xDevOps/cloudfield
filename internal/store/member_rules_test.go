package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// fakeRuleEntries stands in for the memory store's rules/ entries: it
// writes them to a table of its own in the rule's transaction, so a
// rollback is visible.
type fakeRuleEntries struct {
	failPut, failState, failMirror bool
	mirrored                       []RuleMirror
}

func (f *fakeRuleEntries) putRuleEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleID string, w RuleEntryWrite) (string, error) {
	if f.failPut {
		return "", errors.New("entry write failed")
	}
	id := "mem-" + ruleID
	_, err := tx.ExecContext(ctx, `INSERT INTO fake_rule_entries (id, member_id, rule_id, body, state) VALUES (?, ?, ?, ?, 'active')`,
		id, member, ruleID, w.Body)
	return id, err
}

func (f *fakeRuleEntries) setRuleEntryStateTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID, state string) error {
	if f.failState {
		return errors.New("entry state failed")
	}
	_, err := tx.ExecContext(ctx, `UPDATE fake_rule_entries SET state = ? WHERE id = ? AND member_id = ?`, state, entryID, member)
	return err
}

func (f *fakeRuleEntries) mirrorPreferenceTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string, change RuleMirror) error {
	if f.failMirror {
		return errors.New("mirror failed")
	}
	f.mirrored = append(f.mirrored, change)
	return nil
}

func openRulesDB(t *testing.T) (*DB, *fakeRuleEntries) {
	t.Helper()
	db := openTestDB(t)
	if _, err := db.db.Exec(`CREATE TABLE fake_rule_entries (id TEXT PRIMARY KEY, member_id TEXT, rule_id TEXT, body TEXT, state TEXT)`); err != nil {
		t.Fatal(err)
	}
	f := &fakeRuleEntries{}
	db.ruleEntries = f
	return db, f
}

func entryState(t *testing.T, db *DB, id string) string {
	t.Helper()
	var s string
	if err := db.db.QueryRow(`SELECT state FROM fake_rule_entries WHERE id = ?`, id).Scan(&s); err != nil {
		t.Fatalf("entry %s: %v", id, err)
	}
	return s
}

func count(t *testing.T, db *DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var device = RuleActor{Via: "dashboard", Device: "dev-phone"}

func judged(m domain.MemberID, words string) RuleWrite {
	return RuleWrite{Member: m, Words: words, Source: "settings", SaidAt: time.Now(), ReasonBy: "person", Actor: device}
}

func enforced(m domain.MemberID, words, predicate string) RuleWrite {
	w := judged(m, words)
	w.Source, w.Predicate = "message", json.RawMessage(predicate)
	return w
}

func TestMemberRuleWriteIsOneTransaction(t *testing.T) {
	t.Parallel()
	db, f := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)

	f.failPut = true
	if _, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything")); err == nil {
		t.Fatal("a failing entry write saved the rule")
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM member_rules) + (SELECT COUNT(*) FROM member_rule_events) +
		(SELECT COUNT(*) FROM audit WHERE method LIKE 'assistant.memory.rules.%')`); n != 0 {
		t.Fatalf("%d rows left by a failed entry write", n)
	}
	f.failPut = false
	w := judged(m.ID, "ask me before merging anything")
	w.Source = "bogus"
	if _, err := db.AddMemberRule(ctx, w); err == nil {
		t.Fatal("a failing row insert saved the rule")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM fake_rule_entries`); n != 0 {
		t.Fatalf("a failed row insert left %d entries", n)
	}
	r, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(r.ID, "rul-") || r.EntryID != "mem-"+r.ID || r.State != "active" || r.Enforcement != "judged" || r.Direction != "narrow" {
		t.Fatalf("rule = %+v", r)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rule_events WHERE rule_id = ? AND kind = 'saved' AND device = 'dev-phone'`, r.ID); n != 1 {
		t.Fatalf("saved events = %d", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = 'assistant.memory.rules.add' AND target = ? AND member_id = ?`, r.ID, m.ID); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
}

func TestMemberRuleChecks(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	m := mustCreateMember(t, db)
	insert := func(set string) error {
		cols := map[string]string{
			"id": "'rul-x'", "member_id": "'" + string(m.ID) + "'", "entry_id": "'mem-x'", "words": "'ask me first'",
			"source": "'settings'", "said_at": "1", "direction": "'narrow'", "enforcement": "'judged'", "predicate": "NULL",
			"state": "'active'", "ended_reason": "''", "held": "0", "until_at": "NULL", "until_event": "NULL",
			"created_at": "1", "changed_at": "1",
		}
		for _, kv := range strings.Split(set, ";") {
			if k, v, ok := strings.Cut(kv, "="); ok {
				cols[k] = v
			}
		}
		var names, values []string
		for k, v := range cols {
			names, values = append(names, k), append(values, v)
		}
		_, err := db.db.Exec(`INSERT INTO member_rules (` + strings.Join(names, ", ") + `) VALUES (` + strings.Join(values, ", ") + `)`)
		if err == nil {
			_, _ = db.db.Exec(`DELETE FROM member_rules`)
		}
		return err
	}
	if err := insert(""); err != nil {
		t.Fatalf("a valid judged rule: %v", err)
	}
	for name, set := range map[string]string{
		"judged widening":          "direction='widen'",
		"enforced, no predicate":   "enforcement='enforced'",
		"judged with a predicate":  "predicate='{}'",
		"both untils":              "until_at=5;until_event='session_ended:run-1'",
		"widening, no grant":       "direction='widen';enforcement='enforced';predicate='{}'",
		"held with words":          "held=1;enforcement='enforced';predicate='{}';entry_id=NULL",
		"no words, not held":       "words=''",
		"active with an end":       "ended_reason='off'",
		"off without off":          "state='off'",
		"superseded but undone":    "state='superseded';ended_reason='undo'",
		"retired with no reason":   "state='retired'",
		"bad until event":          "until_event='tomorrow'",
		"words over 500":           "words='" + strings.Repeat("a", 501) + "'",
		"bad source":               "source='assistant'",
		"predicate not json":       "enforcement='enforced';predicate='{'",
		"another member's id kept": "member_id='member-nobody'",
	} {
		if err := insert(set); err == nil {
			t.Errorf("%s: inserted", name)
		}
	}
}

func TestMemberRuleDuplicateReturnsExisting(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	p := `{"path_glob": ["**/migrations/**"]}`
	a, err := db.AddMemberRule(ctx, enforced(m.ID, "Ask me about  migrations first", p))
	if err != nil {
		t.Fatal(err)
	}
	b, err := db.AddMemberRule(ctx, enforced(m.ID, "ask me about migrations first", p))
	if err != nil || b.ID != a.ID {
		t.Fatalf("duplicate = %+v, %v; want %s", b, err, a.ID)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rule_events`); n != 1 {
		t.Fatalf("events after a duplicate = %d", n)
	}
	other := enforced(m.ID, "ask me about migrations first", `{"path_glob":["db/**"]}`)
	if c, err := db.AddMemberRule(ctx, other); err != nil || c.ID == a.ID {
		t.Fatalf("another predicate = %+v, %v", c, err)
	}
}

func TestMemberRuleEditSupersedes(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	old, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	edit := judged(m.ID, "ask me before merging to main")
	edit.Supersedes, edit.BaseChangedAt = old.ID, old.ChangedAt.Add(-time.Second)
	if _, err = db.AddMemberRule(ctx, edit); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit = %v; want ErrConflict", err)
	}
	edit.BaseChangedAt = old.ChangedAt
	cur, err := db.AddMemberRule(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Supersedes != old.ID || cur.State != "active" {
		t.Fatalf("new rule = %+v", cur)
	}
	got, err := db.GetMemberRule(ctx, m.ID, old.ID)
	if err != nil || got.State != "superseded" || got.EndedReason != "edit" || entryState(t, db, old.EntryID) != "superseded" {
		t.Fatalf("old rule = %+v, %v", got, err)
	}
	evs, err := db.MemberRuleEvents(ctx, m.ID, cur.ID)
	if err != nil || len(evs) != 1 || evs[0].Kind != "edited" {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM audit WHERE method = 'assistant.memory.rules.edit' AND target = ?`, cur.ID); n != 1 {
		t.Fatalf("edit audit rows = %d", n)
	}
}

func TestMemberRuleUndoRestoresSuperseded(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	old, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	edit := judged(m.ID, "ask me before merging to main")
	edit.Supersedes, edit.BaseChangedAt = old.ID, old.ChangedAt
	cur, err := db.AddMemberRule(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.UndoMemberRule(ctx, m.ID, cur.ID, device, cur.CreatedAt.Add(25*time.Hour)); !errors.Is(err, ErrRuleUndoWindow) {
		t.Fatalf("undo after 25 hours = %v", err)
	}
	undone, restored, err := db.UndoMemberRule(ctx, m.ID, cur.ID, device, cur.CreatedAt.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if undone.State != "retired" || undone.EndedReason != "undo" || entryState(t, db, cur.EntryID) != "retired" {
		t.Fatalf("undone = %+v", undone)
	}
	if restored == nil || restored.ID != old.ID || restored.State != "active" || entryState(t, db, old.EntryID) != "active" {
		t.Fatalf("restored = %+v", restored)
	}
	if _, _, err := db.UndoMemberRule(ctx, m.ID, cur.ID, device, cur.CreatedAt.Add(time.Hour)); err == nil {
		t.Fatal("undo of an undone rule")
	}
}

func TestMemberRuleLimit(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	if _, err := db.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO member_rules (id, member_id, entry_id, words, source, said_at, direction, enforcement, state, created_at, changed_at)
		SELECT 'rul-' || i, ?, 'mem-' || i, 'ask me before step ' || i, 'settings', 1, 'narrow', 'judged', 'active', 1, 1 FROM n`,
		maxActiveRules-1, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddMemberRule(ctx, judged(m.ID, fmt.Sprintf("ask me before step %d", maxActiveRules))); err != nil {
		t.Fatalf("the 200th rule: %v", err)
	}
	_, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before step 201"))
	if !errors.Is(err, ErrRuleLimit) || err.Error() != "You keep 200 rules; turn some off or remove them first." {
		t.Fatalf("201st rule = %v", err)
	}
}

func TestMemberRuleMergeTurnsMergedOff(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	j1, _ := db.AddMemberRule(ctx, judged(a.ID, "ask me before merging anything"))
	j2, _ := db.AddMemberRule(ctx, judged(a.ID, "ask me before closing sessions"))
	e, _ := db.AddMemberRule(ctx, enforced(a.ID, "ask me about migrations first", `{}`))
	other, _ := db.AddMemberRule(ctx, judged(b.ID, "ask me before launching"))

	for name, ids := range map[string][]string{"enforced": {j1.ID, e.ID}, "another member's": {j1.ID, other.ID}} {
		w := judged(a.ID, "ask me before merging or closing")
		w.Merges = ids
		if _, err := db.AddMemberRule(ctx, w); err == nil {
			t.Fatalf("merge with an %s rule saved", name)
		}
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE state = 'active'`); n != 4 {
		t.Fatalf("active rules after refused merges = %d", n)
	}
	w := judged(a.ID, "ask me before merging or closing")
	w.Merges = []string{j1.ID, j2.ID}
	merged, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{j1.ID, j2.ID} {
		r, _ := db.GetMemberRule(ctx, a.ID, id)
		if r.State != "off" || r.EndedReason != "off" || entryState(t, db, r.EntryID) != "retired" {
			t.Fatalf("merged rule %s = %+v", id, r)
		}
	}
	if merged.State != "active" || merged.Enforcement != "judged" {
		t.Fatalf("merged = %+v", merged)
	}
}

func TestMemberRulesNeverCrossMembers(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	ra, err := db.AddMemberRule(ctx, enforced(a.ID, "ask me about migrations first", `{}`))
	if err != nil {
		t.Fatal(err)
	}
	ja, _ := db.AddMemberRule(ctx, judged(a.ID, "ask me before merging anything"))
	missing := "rul-0000000000"
	notFound := func(what string, call func(id string) error) {
		t.Helper()
		errA, errMissing := call(ra.ID), call(missing)
		if !errors.Is(errA, ErrNotFound) {
			t.Fatalf("%s of A's rule by B = %v; want ErrNotFound", what, errA)
		}
		if strings.ReplaceAll(errA.Error(), ra.ID, "ID") != strings.ReplaceAll(errMissing.Error(), missing, "ID") {
			t.Fatalf("%s: A's rule answers %q, a missing one %q", what, errA, errMissing)
		}
	}
	notFound("read", func(id string) error { _, e := db.GetMemberRule(ctx, b.ID, id); return e })
	notFound("events", func(id string) error { _, e := db.MemberRuleEvents(ctx, b.ID, id); return e })
	notFound("set_state", func(id string) error {
		_, e := db.SetMemberRuleState(ctx, b.ID, id, ra.ChangedAt, "off", device, time.Now())
		return e
	})
	notFound("undo", func(id string) error { _, _, e := db.UndoMemberRule(ctx, b.ID, id, device, time.Now()); return e })
	notFound("lift_hold", func(id string) error { _, e := db.LiftRuleHold(ctx, b.ID, id, device); return e })
	notFound("remove", func(id string) error { _, e := db.RemoveLapsedRule(ctx, b.ID, id, device, time.Now()); return e })
	notFound("edit", func(id string) error {
		w := judged(b.ID, "ask me before merging to main")
		w.Supersedes, w.BaseChangedAt = id, ra.ChangedAt
		_, e := db.AddMemberRule(ctx, w)
		return e
	})
	w := judged(b.ID, "ask me before merging or closing")
	w.Merges = []string{ja.ID}
	if _, err = db.AddMemberRule(ctx, w); !errors.Is(err, ErrNotFound) {
		t.Fatalf("merge of A's rule by B = %v", err)
	}
	list, err := db.ListMemberRules(ctx, b.ID, RuleList{View: "all"})
	if err != nil || len(list) != 0 {
		t.Fatalf("B's list = %+v, %v", list, err)
	}
	rules, left, err := db.RulesForMemory(ctx, b.ID, time.Now())
	if err != nil || len(rules)+len(left) != 0 {
		t.Fatalf("B's RulesForMemory = %v %v %v", rules, left, err)
	}
	gate, err := db.EnforcedNarrowings(ctx, b.ID, time.Now())
	if err != nil || len(gate) != 0 {
		t.Fatalf("B's gate rules = %+v, %v", gate, err)
	}
	if err = db.CountRuleApplied(ctx, b.ID, ra.ID, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B counting A's rule = %v", err)
	}
	got, err := db.GetMemberRule(ctx, a.ID, ra.ID)
	if err != nil || got.State != "active" || got.AppliedCount != 0 {
		t.Fatalf("A's rule after B's calls = %+v, %v", got, err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE member_id = ?`, b.ID); n != 0 {
		t.Fatalf("B owns %d rules", n)
	}
}

func TestMemberRuleLapsesOnRead(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	ws := mustCreateWorkspace(t, db)
	ended := mustCreateRun(t, db, ws.ID, m.ID, domain.RunCompleted)
	merged := mustCreateRun(t, db, ws.ID, m.ID, domain.RunMerged)
	open := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	now := time.Now().UTC()
	soon := now.Add(time.Hour)
	add := func(words string, set func(*RuleWrite)) *MemberRule {
		w := judged(m.ID, words)
		set(&w)
		r, err := db.AddMemberRule(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	byTime := add("ask me before merging until friday", func(w *RuleWrite) { w.UntilAt = &soon })
	byEnd := add("ask me before closing this one", func(w *RuleWrite) { w.UntilEvent = "session_ended:" + string(ended.ID) })
	byMerge := add("ask me until it is merged", func(w *RuleWrite) { w.UntilEvent = "session_merged:" + string(merged.ID) })
	notYet := add("ask me until the open one ends", func(w *RuleWrite) { w.UntilEvent = "session_ended:" + string(open.ID) })
	notMerged := add("ask me until the open one merges", func(w *RuleWrite) { w.UntilEvent = "session_merged:" + string(ended.ID) })

	if _, err := db.EnforcedNarrowings(ctx, m.ID, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*MemberRule{byTime, byEnd, byMerge} {
		got, err := db.GetMemberRule(ctx, m.ID, r.ID)
		if err != nil || got.State != "retired" || got.EndedReason != "lapsed" || entryState(t, db, r.EntryID) != "retired" {
			t.Fatalf("%q = %+v, %v; want lapsed with its entry retired", r.Words, got, err)
		}
		if evs, _ := db.MemberRuleEvents(ctx, m.ID, r.ID); evs[len(evs)-1].Kind != "lapsed" {
			t.Fatalf("%q events = %+v", r.Words, evs)
		}
	}
	for _, r := range []*MemberRule{notYet, notMerged} {
		if got, _ := db.GetMemberRule(ctx, m.ID, r.ID); got.State != "active" {
			t.Fatalf("%q = %+v; want active", r.Words, got)
		}
	}
	if _, err := db.RemoveLapsedRule(ctx, m.ID, byTime.ID, device, now); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetMemberRule(ctx, m.ID, byTime.ID); got.ReviewedAt == nil || got.State != "retired" {
		t.Fatalf("removed lapsed rule = %+v; want reviewed and kept in History", got)
	}
}

func TestMemberRuleForgetKeepsHold(t *testing.T) {
	t.Parallel()
	db, _ := openRulesDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	e, err := db.AddMemberRule(ctx, enforced(m.ID, "ask me about migrations first", `{"path_glob":["**/migrations/**"]}`))
	if err != nil {
		t.Fatal(err)
	}
	j, _ := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything"))
	if err = db.SetUnloadedRules(ctx, m.ID, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		tx, berr := db.db.BeginTx(ctx, nil)
		if berr != nil {
			t.Fatal(berr)
		}
		for _, entry := range []string{e.EntryID, j.EntryID} {
			if err = HoldRuleForForgetTx(ctx, tx, m.ID, entry); err != nil {
				t.Fatal(err)
			}
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		held, _ := db.GetMemberRule(ctx, m.ID, e.ID)
		if held.State != "active" || !held.Held || held.Words != "" || held.EntryID != "" || held.Enforcement != "enforced" || string(held.Predicate) != `{"path_glob":["**/migrations/**"]}` {
			t.Fatalf("held = %+v; want an active enforced restriction with no words", held)
		}
		gone, _ := db.GetMemberRule(ctx, m.ID, j.ID)
		if gone.State != "retired" || gone.EndedReason != "forgotten" || gone.Words != "" || gone.EntryID != "" {
			t.Fatalf("judged = %+v; want retired forgotten with no words", gone)
		}
	}
	gate, err := db.EnforcedNarrowings(ctx, m.ID, time.Now())
	if err != nil || len(gate) != 1 || gate[0].ID != e.ID {
		t.Fatalf("gate rules = %+v, %v; want the kept restriction", gate, err)
	}
	other := mustCreateMember(t, db)
	if _, err = db.LiftRuleHold(ctx, other.ID, e.ID, device); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member lifting = %v", err)
	}
	lifted, err := db.LiftRuleHold(ctx, m.ID, e.ID, device)
	if err != nil || lifted.State != "retired" || lifted.EndedReason != "lifted" {
		t.Fatalf("lifted = %+v, %v", lifted, err)
	}
	if gate, _ := db.EnforcedNarrowings(ctx, m.ID, time.Now()); len(gate) != 0 {
		t.Fatalf("gate rules after Lift = %+v", gate)
	}
}
