package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func TestRuleEntriesFollowTheirRules(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	entry := func(id string) memstore.Entry {
		t.Helper()
		e, err := db.GetMemoryEntry(ctx, m.ID, id, memstore.AudiencePage)
		if err != nil {
			t.Fatalf("entry %s: %v", id, err)
		}
		return e
	}

	first, err := db.AddMemberRule(ctx, enforced(m.ID, "ask me about migrations first", `{"path_glob":["**/migrations/**"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if e := entry(first.EntryID); e.Kind != memstore.KindRule || e.State != memstore.StateActive || e.RuleID != first.ID ||
		e.Body != first.Words || e.Trust != memstore.LevelPerson || e.WrittenBy != memstore.ByPerson {
		t.Fatalf("the rule's entry = %+v", e)
	}
	edit := enforced(m.ID, "ask me about database migrations first", `{"path_glob":["**/migrations/**"]}`)
	edit.Supersedes, edit.BaseChangedAt = first.ID, first.ChangedAt
	cur, err := db.AddMemberRule(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	old, now := entry(first.EntryID), entry(cur.EntryID)
	if old.State != memstore.StateSuperseded || old.SupersededBy != now.ID || now.Supersedes != old.ID || now.State != memstore.StateActive {
		t.Fatalf("after Edit the old entry = %+v, the new = %+v; want them linked, the new one active", old, now)
	}
	judgedRule, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	for id, keeps := range map[string]bool{cur.EntryID: true, judgedRule.EntryID: false} {
		e := entry(id)
		if p, perr := db.MemoryForgetPreview(ctx, m.ID, id, e.Version); perr != nil || p.KeepsRestriction != keeps {
			t.Fatalf("the Forget preview of %s = %+v, %v; want keeps a restriction %t", id, p, perr, keeps)
		}
	}
	for _, id := range []string{cur.EntryID, judgedRule.EntryID} {
		e := entry(id)
		if _, _, err = db.ForgetMemoryEntry(ctx, m.ID, id, e.Version, memstore.PurgeForget, "dev-phone",
			func([]memstore.PurgedEntry) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{first.EntryID, cur.EntryID, judgedRule.EntryID} {
		if _, err = db.GetMemoryEntry(ctx, m.ID, id, memstore.AudiencePage); !isNotFound(err) {
			t.Fatalf("entry %s after Forget: %v", id, err)
		}
	}
	held, err := db.GetMemberRule(ctx, m.ID, cur.ID)
	if err != nil || held.State != "active" || !held.Held || held.Words != "" || held.EntryID != "" {
		t.Fatalf("the enforced rule after Forget = %+v, %v; want its restriction kept with no words", held, err)
	}
	gone, err := db.GetMemberRule(ctx, m.ID, judgedRule.ID)
	if err != nil || gone.State != "retired" || gone.EndedReason != "forgotten" || gone.Words != "" {
		t.Fatalf("the judged rule after Forget = %+v, %v; want it ended with no words", gone, err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM member_rules WHERE member_id = ? AND words LIKE '%migrations%'`, m.ID); n != 0 {
		t.Fatalf("%d rules still hold the forgotten words", n)
	}
}

// A judged rule saved or turned back on counts as loaded until a MEMORY.md
// leaves it out, so Forget of its words retires it.
func TestNewJudgedRuleCountsAsLoaded(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	r, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before touching the billing code"))
	if err != nil {
		t.Fatal(err)
	}
	if _, left, lerr := db.RulesForMemory(ctx, m.ID, time.Now()); lerr != nil || len(left) != 0 {
		t.Fatalf("left out after add = %v, %v; want none", left, lerr)
	}
	if err = db.SetUnloadedRules(ctx, m.ID, []string{r.ID}); err != nil {
		t.Fatal(err)
	}
	if r, err = db.SetMemberRuleState(ctx, m.ID, r.ID, r.ChangedAt, "off", device, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, err = db.SetMemberRuleState(ctx, m.ID, r.ID, r.ChangedAt, "active", device, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, left, lerr := db.RulesForMemory(ctx, m.ID, time.Now()); lerr != nil || len(left) != 0 {
		t.Fatalf("left out after turning back on = %v, %v; want none", left, lerr)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if p, perr := db.MemoryForgetPreview(ctx, m.ID, e.ID, e.Version); perr != nil || p.KeepsRestriction {
		t.Fatalf("preview = %+v, %v; want no restriction kept", p, perr)
	}
	if _, _, err = db.ForgetMemoryEntry(ctx, m.ID, e.ID, e.Version, memstore.PurgeForget, "dev-phone",
		func([]memstore.PurgedEntry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	gone, err := db.GetMemberRule(ctx, m.ID, r.ID)
	if err != nil || gone.State != "retired" || gone.EndedReason != "forgotten" || gone.Held {
		t.Fatalf("after Forget = %+v, %v; want it retired", gone, err)
	}
}

func TestOverflowHeldAcrossForget(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	left, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before touching the billing code"))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := db.AddMemberRule(ctx, judged(m.ID, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetUnloadedRules(ctx, m.ID, []string{left.ID}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*MemberRule{left, loaded} {
		e, gerr := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
		if gerr != nil {
			t.Fatal(gerr)
		}
		if _, _, err = db.ForgetMemoryEntry(ctx, m.ID, e.ID, e.Version, memstore.PurgeForget, "dev-phone",
			func([]memstore.PurgedEntry) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	held, err := db.GetMemberRule(ctx, m.ID, left.ID)
	if err != nil || held.State != "active" || !held.Held || held.Enforcement != "enforced" || string(held.Predicate) != "{}" || held.Words != "" {
		t.Fatalf("the left-out rule after Forget = %+v, %v; want a held restriction with predicate {}", held, err)
	}
	gone, err := db.GetMemberRule(ctx, m.ID, loaded.ID)
	if err != nil || gone.State != "retired" || gone.EndedReason != "forgotten" {
		t.Fatalf("the loaded judged rule after Forget = %+v, %v; want it ended", gone, err)
	}
	gate, err := db.EnforcedNarrowings(ctx, m.ID, time.Now())
	if err != nil || len(gate) != 1 || gate[0].ID != left.ID {
		t.Fatalf("gate rules = %+v, %v; want the held restriction until Lift", gate, err)
	}
}

func TestForgetScrubsRuleRequests(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := mustCreateMember(t, db), mustCreateWorkspace(t, db)
	req := addParkedRule(t, db, m.ID, ws.ID, "k1")
	r, _, err := db.AddMemberRuleFromRequest(ctx, judged(m.ID, "ask me about database migrations first"), req.ID, req.PayloadHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	if named, nerr := db.PresentRuleRequestsNaming(ctx, m.ID, r.ID); nerr != nil || len(named) != 1 {
		t.Fatalf("requests naming the saved rule = %v, %v", named, nerr)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.ForgetMemoryEntry(ctx, m.ID, e.ID, e.Version, memstore.PurgeForget, "dev-phone",
		func([]memstore.PurgedEntry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := db.PresentRequest(ctx, m.ID, req.ID)
	if err != nil || got.State != "closed" || got.Body != "{}" || got.Reason != "" || got.PayloadHash != "" || got.Key == "k1" {
		t.Fatalf("the request after Forget = %+v, %v; want it closed with no words", got, err)
	}
}

func TestForgetRuleIgnoresRefusedRequests(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, w := mustCreateMember(t, db), mustCreateWorkspace(t, db)
	refused := PresentRequest{MemberID: m.ID, WorkspaceID: string(w.ID), Kind: "rule", Key: "k0", PayloadHash: "hash-k0",
		Subject: `{"workspace":"` + string(w.ID) + `"}`, State: "refused", Refusal: "present: the rule was refused",
		Origin: "conversation", ContextLevel: "outside", CreatedAt: time.Now()}
	if err := db.AddPresentRequest(ctx, &refused); err != nil {
		t.Fatal(err)
	}
	req := addParkedRule(t, db, m.ID, w.ID, "k1")
	r, _, err := db.AddMemberRuleFromRequest(ctx, judged(m.ID, "ask me about database migrations first"), req.ID, req.PayloadHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.ForgetMemoryEntry(ctx, m.ID, e.ID, e.Version, memstore.PurgeForget, "dev-phone", noPurgeCommit); err != nil {
		t.Fatalf("Forget with a refused request stored: %v", err)
	}
	if _, err = db.GetMemoryEntry(ctx, m.ID, e.ID, memstore.AudiencePage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the forgotten entry reads %v; want not found", err)
	}
	got, err := db.PresentRequest(ctx, m.ID, req.ID)
	if err != nil || got.State != "closed" || got.Body != "{}" || got.Key == "k1" {
		t.Fatalf("the request after Forget = %+v, %v; want it closed with no words", got, err)
	}
}

// TestClearedKeyIsNoCallerKey: a request whose caller key is the
// "cleared-" text of another request's id does not stop that request's
// Dismiss or a Forget from clearing it.
func TestClearedKeyIsNoCallerKey(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := mustCreateMember(t, db), mustCreateWorkspace(t, db)
	dismissed := addParkedRule(t, db, m.ID, ws.ID, "k1")
	addParkedRule(t, db, m.ID, ws.ID, "cleared-"+dismissed.ID)
	if got, err := db.DismissPresentRule(ctx, m.ID, dismissed.ID); err != nil || got.State != "dismissed" {
		t.Fatalf("dismiss = %+v, %v; want it dismissed", got, err)
	}

	waiting := addParkedRule(t, db, m.ID, ws.ID, "k2")
	addParkedRule(t, db, m.ID, ws.ID, "cleared-"+waiting.ID)
	saved := addParkedRule(t, db, m.ID, ws.ID, "k3")
	r, _, err := db.AddMemberRuleFromRequest(ctx, judged(m.ID, "ask me about database migrations first"), saved.ID, saved.PayloadHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.ForgetMemoryEntry(ctx, m.ID, e.ID, e.Version, memstore.PurgeForget, "dev-phone", noPurgeCommit); err != nil {
		t.Fatalf("Forget beside a request keyed with another's cleared key: %v", err)
	}
	if got, gerr := db.PresentRequest(ctx, m.ID, waiting.ID); gerr != nil || got.State != "closed" || got.Body != "{}" {
		t.Fatalf("the waiting request after Forget = %+v, %v; want it closed with no words", got, gerr)
	}
}
