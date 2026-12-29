package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func forgetRule(t *testing.T, db *DB, member domain.MemberID, r *MemberRule) {
	t.Helper()
	e, err := db.GetMemoryEntry(context.Background(), member, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	forgetIDs(t, db, member, e)
}

// A rule with an end and its entry lapse together in the minute sweep: the
// sweep retires the rule as lapsed in the transaction that retires its
// entry, so no read ever finds one ended and the other not.
func TestExpiryRuleTogether(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := enforced(m.ID, "ask me about migrations until the freeze ends", `{"path_glob":["**/migrations/**"]}`)
	end := time.Now().Add(time.Hour)
	w.UntilAt = &end
	r, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExpireMemory(ctx, end.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
	if err != nil || e.State != memstore.StateRetired {
		t.Fatalf("the rule's entry after the sweep = %+v, %v; want retired", e, err)
	}
	var state, reason string
	if err = db.db.QueryRow(`SELECT state, ended_reason FROM member_rules WHERE id = ?`, r.ID).Scan(&state, &reason); err != nil ||
		state != "retired" || reason != "lapsed" {
		t.Fatalf("the rule after the sweep = %s %s, %v; want retired lapsed with its entry", state, reason, err)
	}
	if n := count(t, db, `SELECT count(*) FROM member_rule_events WHERE rule_id = ? AND kind = 'lapsed'`, r.ID); n != 1 {
		t.Fatalf("%d lapsed events, want 1", n)
	}
	if _, err = db.ListMemberRules(ctx, m.ID, RuleList{View: "all"}); err != nil {
		t.Fatalf("a read after the sweep: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM member_rule_events WHERE rule_id = ? AND kind = 'lapsed'`, r.ID); n != 1 {
		t.Fatalf("a read after the sweep lapsed the rule again: %d events", n)
	}
}

// Forgetting an enforced narrowing's words keeps it active, enforced and
// held with its predicate and scope, and leaves its words nowhere.
func TestForgetNarrowKeepsHold(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := mustCreateMember(t, db), mustCreateWorkspace(t, db)
	w := enforced(m.ID, "ask me about thetaword migrations first", `{"path_glob":["**/migrations/**"]}`)
	w.Workspace = ws.ID
	r, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	forgetRule(t, db, m.ID, r)
	held, err := db.GetMemberRule(ctx, m.ID, r.ID)
	if err != nil || held.State != "active" || !held.Held || held.Enforcement != "enforced" || held.Workspace != ws.ID ||
		string(held.Predicate) != string(r.Predicate) || held.Words != "" || held.Reason != "" || held.EntryID != "" {
		t.Fatalf("after Forget = %+v, %v; want the same restriction held without words", held, err)
	}
	if n := wordsLeft(t, db, "thetaword") + count(t, db, `SELECT count(*) FROM member_rules WHERE words LIKE '%thetaword%'`); n != 0 {
		t.Fatalf("%d rows still hold the forgotten words", n)
	}
}

// Forget writes no grant version and changes no grant table.
func TestForgetTouchesNoGrant(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := mustCreateMember(t, db), mustCreateWorkspace(t, db)
	if _, err := db.SetGrant(ctx, GrantChange{Member: m.ID, Workspace: ws.ID, Capabilities: []GrantCapability{CapAnswerQuestions},
		Writer: GrantWriter{By: m.ID, Via: "dashboard", Device: "dev-phone"}}); err != nil {
		t.Fatal(err)
	}
	grants := func() string {
		t.Helper()
		var dump string
		if err := db.db.QueryRow(`SELECT json_array(
			(SELECT json_group_array(json_array(member_id, workspace_id)) FROM delegate_grants),
			(SELECT json_group_array(json_array(grant_id, version)) FROM delegate_grant_versions),
			(SELECT count(*) FROM delegate_ceilings), (SELECT count(*) FROM delegate_pauses))`).Scan(&dump); err != nil {
			t.Fatal(err)
		}
		return dump
	}
	before := grants()
	for _, w := range []RuleWrite{enforced(m.ID, "ask me before you answer any question", `{"capability":"answer.questions"}`),
		judged(m.ID, "ask me before merging anything")} {
		r, err := db.AddMemberRule(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		forgetRule(t, db, m.ID, r)
	}
	if after := grants(); after != before {
		t.Fatalf("grant tables changed by Forget:\n%s\n%s", before, after)
	}
}

// No Forget lets a call pass that a rule held before: every rule that
// restricted calls (an enforced narrowing, a judged rule MEMORY.md left
// out) still restricts at least as much afterwards, in the same scope, and
// a judged rule MEMORY.md loaded restricted nothing before.
func TestForgetNeverWidens(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := mustCreateMember(t, db), mustCreateWorkspace(t, db)
	var rules []*MemberRule
	for _, w := range []RuleWrite{
		enforced(m.ID, "ask me before you message a session", `{"capability":"act.message"}`),
		enforced(m.ID, "ask me about migrations first", `{"path_glob":["**/migrations/**"]}`),
		judged(m.ID, "ask me before touching the billing code"),
		judged(m.ID, "ask me before merging anything"),
	} {
		w.Workspace = ws.ID
		r, err := db.AddMemberRule(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, r)
	}
	if err := db.SetUnloadedRules(ctx, m.ID, []string{rules[2].ID}); err != nil {
		t.Fatal(err)
	}
	restricts := func() map[string]string {
		t.Helper()
		gate, err := db.EnforcedNarrowings(ctx, m.ID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range gate {
			out[r.ID] = string(r.Workspace) + " " + string(r.Predicate)
		}
		var left string
		if err = db.db.QueryRow(`SELECT json_group_array(id) FROM member_rules WHERE member_id = ? AND state = 'active'
			AND enforcement = 'judged' AND left_out = 1`, m.ID).Scan(&left); err != nil {
			t.Fatal(err)
		}
		var ids []string
		if err = json.Unmarshal([]byte(left), &ids); err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			out[id] = string(ws.ID) + " {}"
		}
		return out
	}
	before := restricts()
	if len(before) != 3 {
		t.Fatalf("before = %v; want the two enforced rules and the left-out judged one", before)
	}
	for _, r := range rules {
		forgetRule(t, db, m.ID, r)
		after := restricts()
		for id, what := range before {
			if after[id] != what {
				t.Fatalf("after forgetting %s, rule %s restricts %q; before it restricted %q", r.ID, id, after[id], what)
			}
		}
	}
}

// From the moment Forget returns, the kept restriction is listed with the
// member's active rules, and the preview before it said one is kept.
func TestForgetHoldListedAtOnce(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	r, err := db.AddMemberRule(ctx, enforced(m.ID, "ask me before you message a session", `{"capability":"act.message"}`))
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if p, perr := db.MemoryForgetPreview(ctx, m.ID, e.ID, e.Version); perr != nil || !p.KeepsRestriction {
		t.Fatalf("preview = %+v, %v; want it to name the kept restriction", p, perr)
	}
	forgetIDs(t, db, m.ID, e)
	list, err := db.ListMemberRules(ctx, m.ID, RuleList{View: "active"})
	if err != nil || len(list) != 1 || list[0].ID != r.ID || !list[0].Held {
		t.Fatalf("active rules right after Forget = %+v, %v; want the held restriction", list, err)
	}
}
