package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// An Edit that changes only a rule's end or its reason saves a new
// version with them: the rule then applies until the new end.
func TestRuleEditOfEndOrReasonTakesEffect(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	friday := time.Now().UTC().Add(48 * time.Hour)
	w := enforced(m.ID, "ask me about database migrations first", `{"path_glob":["db/migrations/**"]}`)
	w.UntilAt = &friday
	old, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}

	extend := w
	extend.UntilAt, extend.Supersedes, extend.BaseChangedAt = nil, old.ID, old.ChangedAt
	cur, err := db.AddMemberRule(ctx, extend)
	if err != nil {
		t.Fatal(err)
	}
	if cur.ID == old.ID || cur.UntilAt != nil || cur.Supersedes != old.ID || cur.Enforcement != "enforced" {
		t.Fatalf("after an Edit of the end only the rule = %+v; want a new version with no end", cur)
	}
	rules, err := db.EnforcedNarrowings(ctx, m.ID, friday.Add(time.Hour))
	if err != nil || len(rules) != 1 || rules[0].ID != cur.ID {
		t.Fatalf("enforced after the old end = %+v, %v; want the edited rule", rules, err)
	}

	reason := extend
	reason.Reason, reason.ReasonBy, reason.Supersedes, reason.BaseChangedAt = "we are mid-freeze", "person", cur.ID, cur.ChangedAt
	next, err := db.AddMemberRule(ctx, reason)
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == cur.ID || next.Reason != "we are mid-freeze" {
		t.Fatalf("after an Edit of the reason only the rule = %+v", next)
	}
}

// Rules whose words share their first characters, or carry no letter or
// digit a slug keeps, each get their own entry.
func TestRuleEntriesTakeFreeSlugs(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	for _, words := range []string{
		"Ask me before you merge any pull request in the api repo",
		"Ask me before you merge any pull request in the web repo",
		"Ask me before you merge any pull request in the docs repo",
		"マージの前に聞いて", "削除の前に聞いて", "公開の前に聞いて",
	} {
		if _, err := db.AddMemberRule(ctx, judged(m.ID, words)); err != nil {
			t.Fatalf("save %q: %v", words, err)
		}
	}
}

// Keep on a lapsed rule brings it back as it was, with the new end: an
// enforced rule is enforced again, and its entry is active again.
func TestRuleKeepRestoresALapsedRule(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	soon := time.Now().UTC().Add(-time.Minute)
	w := enforced(m.ID, "ask me about database migrations first", `{"path_glob":["db/migrations/**"]}`)
	w.UntilAt = &soon
	old, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.lapse(ctx, m.ID, soon.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	lapsed, err := db.GetMemberRule(ctx, m.ID, old.ID)
	if err != nil || lapsed.State != "retired" || lapsed.EndedReason != "lapsed" {
		t.Fatalf("lapsed = %+v, %v", lapsed, err)
	}

	now := time.Now().UTC()
	if _, err = db.KeepLapsedRule(ctx, m.ID, old.ID, lapsed.ChangedAt, &soon, "", device, now); err == nil {
		t.Fatal("Keep with the end that passed was saved")
	}
	next := now.Add(7 * 24 * time.Hour)
	kept, err := db.KeepLapsedRule(ctx, m.ID, old.ID, lapsed.ChangedAt, &next, "", device, now)
	if err != nil {
		t.Fatalf("Keep of a lapsed rule = %v", err)
	}
	if kept.ID != old.ID || kept.State != "active" || kept.Enforcement != "enforced" || kept.UntilAt == nil || kept.UntilAt.Sub(next).Abs() > time.Second {
		t.Fatalf("kept = %+v; want active, enforced, ending %v", kept, next)
	}
	rules, err := db.EnforcedNarrowings(ctx, m.ID, now.Add(time.Hour))
	if err != nil || len(rules) != 1 || rules[0].ID != kept.ID {
		t.Fatalf("enforced after Keep = %+v, %v", rules, err)
	}
	e, err := db.GetMemoryEntry(ctx, m.ID, kept.EntryID, memstore.AudiencePage)
	if err != nil || e.State != memstore.StateActive || e.UntilAt.Sub(next).Abs() > time.Second {
		t.Fatalf("kept entry = %+v, %v", e, err)
	}
}

// A member merge gives each moved entry a path of its own, whatever its
// state, so Keep of a lapsed rule that came with the merge applies again.
func TestRuleKeepAfterMemberMerge(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	aID, bID := memoryMembers(t, db)
	soon := time.Now().UTC().Add(-time.Minute)
	w := judged(bID, "ask before merges")
	w.UntilAt = &soon
	theirs, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.lapse(ctx, bID, soon.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	mine, err := db.AddMemberRule(ctx, judged(aID, "ask before merges"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := db.GetMember(ctx, aID)
	b, _ := db.GetMember(ctx, bID)
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = mergeRows(ctx, tx, *a, *b, a.Role, false, time.Now()); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	lapsed, err := db.GetMemberRule(ctx, aID, theirs.ID)
	if err != nil || lapsed.EndedReason != "lapsed" {
		t.Fatalf("the merged rule = %+v, %v", lapsed, err)
	}
	now := time.Now().UTC()
	next := now.Add(7 * 24 * time.Hour)
	if _, err = db.KeepLapsedRule(ctx, aID, theirs.ID, lapsed.ChangedAt, &next, "", device, now); err != nil {
		t.Fatalf("Keep of the merged rule = %v", err)
	}
	for _, r := range []*MemberRule{mine, theirs} {
		if e, gerr := db.GetMemoryEntry(ctx, aID, r.EntryID, memstore.AudiencePage); gerr != nil || e.State != memstore.StateActive {
			t.Fatalf("entry of %s = %+v, %v; want active", r.ID, e, gerr)
		}
	}
}
